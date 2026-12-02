//go:build container_fs

package app

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Obedience-Corp/festival-installer/internal/shellsetup"
)

const obeyFallthrough = `*) exec "$(dirname "$0")/obey.base" "$@" ;;`

// slowWhen makes the fixture's obey sleep on a call once <home>/slow exists.
func (f *shimFixture) slowWhen(call string, seconds string) {
	f.t.Helper()
	path := filepath.Join(f.bin, "obey")
	script := f.read(path)
	line := "'" + call + "') [ -f " + shellsetup.Quote("sh", f.slow()) + " ] && sleep " + seconds + "; exec \"$(dirname \"$0\")/obey.base\" \"$@\" ;;\n"
	if !strings.Contains(script, obeyFallthrough) {
		f.t.Fatal("fixture obey has no fall-through line")
	}
	f.write(path, strings.Replace(script, obeyFallthrough, line+obeyFallthrough, 1))
	if err := os.Chmod(path, 0o700); err != nil {
		f.t.Fatal(err)
	}
}

func (f *shimFixture) slow() string { return filepath.Join(f.home, "slow") }

func (f *shimFixture) goSlow() {
	f.t.Helper()
	f.write(f.slow(), "")
}

// assertTimeoutsTruthful: after a budget expiry no check may claim a real
// fault, every failed check carries timed_out, and the steps that could not
// start are present as not run.
func assertTimeoutsTruthful(t *testing.T, r IntegrationReport, shellPath string) {
	t.Helper()
	if r.Ready {
		t.Fatalf("a timed-out check reported ready: %+v", r.Checks)
	}
	for _, c := range r.Checks {
		if c.Status == "upgrade_required" && c.Cause != causeShimsUnsupported || c.Status == "stale" || strings.Contains(c.Message, "did not load") {
			t.Fatalf("a time-out was reported as a fault: %+v", c)
		}
		if c.Status == "failed" && !c.TimedOut {
			t.Fatalf("a failed check without timed_out after a budget expiry: %+v", c)
		}
		if c.TimedOut && (c.Cause != "" || c.Status != "failed") {
			t.Fatalf("timed-out check with a cause or status: %+v", c)
		}
	}
	need := []string{"fresh_shell", "bridge"}
	if runtime.GOOS == "linux" {
		need = append(need, "terminal_input")
	}
	for _, id := range need {
		found := false
		for _, c := range r.Checks {
			if c.ID == id && (id != "fresh_shell" || c.Path == shellPath) {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s is missing from a timed-out report: %+v", id, r.Checks)
		}
	}
}

func applyThenSlowCheck(t *testing.T, f *shimFixture) IntegrationReport {
	t.Helper()
	if _, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: f.shell}); err != nil {
		t.Fatal(err)
	}
	f.goSlow()
	r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: f.shell, Check: true})
	if err != nil || r.Schema != IntegrationSchema {
		t.Fatalf("check: %+v %v", r, err)
	}
	return r
}

func timedOut(r IntegrationReport, id string) bool {
	for _, c := range r.Checks {
		if c.ID == id && c.TimedOut {
			return true
		}
	}
	return false
}

func TestIntegrationShimsBudgetExpiryIsTaggedEverywhere(t *testing.T) {
	type scenario struct {
		label, shell string
		setup        func(f *shimFixture)
		mode         shimObeyMode
		inside       string
	}
	slowProfile := func(f *shimFixture) { f.appendRC("[ -f " + shellsetup.Quote(f.shell, f.slow()) + " ] && sleep 60\n") }
	cases := []scenario{
		{"legacy_probe_unowned", "bash", slowProfile, shimObeyOldExit1, "fresh_shell"},
		{"legacy_probe_unowned", "zsh", slowProfile, shimObeyOldExit1, "fresh_shell"},
		{"legacy_probe_owned", "zsh", func(f *shimFixture) { slowProfile(f); f.ownObey() }, shimObeyOldExit1, "fresh_shell"},
		{"shell_init", "bash", func(f *shimFixture) {
			f.write(filepath.Join(f.bin, "camp"), "#!/bin/sh\ncase \"$*\" in\n*shell-init*) [ -f "+shellsetup.Quote("sh", f.slow())+" ] && sleep 60; echo 'cgo() { :; }' ;;\n*) echo 'camp version 9.0.0' ;;\nesac\n")
			if err := os.Chmod(filepath.Join(f.bin, "camp"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, shimObeySupported, "camp"},
		{"shims_check", "bash", func(*shimFixture) {}, shimObeyCheckHangs, "shims"},
		{"bridge", "bash", func(f *shimFixture) { f.slowWhen("bridge status --json", "60") }, shimObeySupported, "bridge"},
		{"terminal_input", "bash", func(f *shimFixture) {
			f.slowWhen("bridge status --json", "3")
			f.slowWhen("terminal-input setup --json --check", "60")
		}, shimObeySupported, "terminal_input"},
	}
	for _, c := range cases {
		t.Run(c.shell+"/"+c.label, func(t *testing.T) {
			f := newShimFixture(t, c.shell, c.mode)
			c.setup(f)
			r := applyThenSlowCheck(t, f)
			if report, err := json.Marshal(r); err == nil {
				t.Logf("budget-expiry report (%s/%s): %s", c.shell, c.label, report)
			}
			assertTimeoutsTruthful(t, r, f.shellPath())
			if !timedOut(r, c.inside) {
				t.Fatalf("the step the budget ended in (%s) is not tagged: %+v", c.inside, r.Checks)
			}
			if c.label == "legacy_probe_owned" && len(shimChecks(r, "obey", "upgrade_required")) != 1 {
				t.Fatalf("the real shims_unsupported finding was lost: %+v", r.Checks)
			}
		})
	}
}

// TestIntegrationShimsLegacyPathShellStarts counts shell starts through the
// shell path (a wrapper that logs each start): with an obey that cannot write
// shims, or no obey, a run starts as many shells as origin/main does.
func TestIntegrationShimsLegacyPathShellStarts(t *testing.T) {
	want := map[string]int{"bash": 1, "zsh": 2, "fish": 1}
	modes := []string{"old_unowned", "old_owned", "obey_absent"}
	for _, shell := range []string{"bash", "zsh", "fish"} {
		for _, mode := range modes {
			t.Run(shell+"/"+mode, func(t *testing.T) {
				f := newShimFixture(t, shell, shimObeyOldExit1)
				switch mode {
				case "old_owned":
					f.ownObey()
				case "obey_absent":
					for _, name := range []string{"obey", "obey.base"} {
						if err := os.Remove(filepath.Join(f.bin, name)); err != nil {
							t.Fatal(err)
						}
					}
				}
				wrapper, log := f.countingShell()
				for _, check := range []bool{false, true, false} {
					before := f.lines(log)
					if _, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: wrapper, Check: check}); err != nil {
						t.Fatal(err)
					}
					if got := f.lines(log) - before; got != want[shell] {
						t.Fatalf("check=%v started %d shells, origin/main starts %d", check, got, want[shell])
					}
				}
				t.Logf("%s %s: %d shell starts per run", shell, mode, want[shell])
			})
		}
	}
}

func (f *shimFixture) countingShell() (string, string) {
	f.t.Helper()
	real, err := exec.LookPath(f.shell)
	if err != nil {
		f.t.Fatal(err)
	}
	dir := filepath.Join(f.home, "counted")
	log := filepath.Join(f.home, "shell-starts")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		f.t.Fatal(err)
	}
	wrapper := filepath.Join(dir, f.shell)
	f.write(wrapper, "#!/bin/sh\nprintf 'start\\n' >> "+shellsetup.Quote("sh", log)+"\nexec "+shellsetup.Quote("sh", real)+" \"$@\"\n")
	if err := os.Chmod(wrapper, 0o700); err != nil {
		f.t.Fatal(err)
	}
	return wrapper, log
}

func (f *shimFixture) lines(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	return strings.Count(string(data), "\n")
}

func TestIntegrationShimsCancelledContextNeverRemoves(t *testing.T) {
	t.Run("bash", func(t *testing.T) {
		f := newReordered(t, "bash")
		before := f.readRC()
		targets, err := integrationShells(context.Background(), "bash")
		if err != nil || len(targets) != 1 {
			t.Fatalf("shell: %v %v", targets, err)
		}
		_, st, err := readShimState(f.statePath())
		if err != nil {
			t.Fatal(err)
		}
		settings := integrationSettings{shim: st}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r := IntegrationReport{Ready: true, Checks: []IntegrationCheck{}, runCtx: ctx}
		reconcileShell(ctx, &r, &settings, f.managed, false, targets[0])
		for _, name := range providerNames {
			if !hasShimMarker(f.shimPath(name)) {
				t.Fatalf("a cancelled run removed the %s shim: %+v", name, r.Checks)
			}
		}
		if f.readRC() != before || len(shimChecks(r, "shims", "removed")) != 0 {
			t.Fatalf("a cancelled run changed the profile or reported a removal: %+v", r.Checks)
		}
		for _, c := range r.Checks {
			if c.Status != "ready" && c.Status != "not_required" && !c.TimedOut {
				t.Fatalf("a cancelled step was reported as a finding: %+v", c)
			}
		}
	})
}

func TestIntegrationShimsDefinitionsThatBypassTheShim(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell+"/legacy_local_alias_only", func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			if err := os.Remove(filepath.Join(f.real, "claude")); err != nil {
				t.Fatal(err)
			}
			local := filepath.Join(f.home, ".claude", "local")
			f.provider(local, "claude")
			f.writeRC(f.pathLine(f.real) + aliasLine(shell, "claude", filepath.Join(local, "claude")))
			r := repairOK(t, shell)
			if c := providerCheck(t, r, "claude"); c.Status != providerAbsolute || !strings.Contains(c.Message, filepath.Join(local, "claude")) || !c.OwnDefinition {
				t.Fatalf("claude %+v", c)
			}
		})
		t.Run(shell+"/alias_runs_npx", func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			f.writeRC(f.pathLine(f.real) + aliasLine(shell, "claude", "npx @anthropic-ai/claude-code"))
			r := repairOK(t, shell)
			if c := providerCheck(t, r, "claude"); c.Status != providerAbsolute || !strings.Contains(c.Message, "npx") || !c.OwnDefinition {
				t.Fatalf("claude %+v", c)
			}
		})
	}
}

func aliasLine(shell, name, value string) string {
	if shell == "fish" {
		return "alias " + name + " " + shellsetup.Quote("fish", value) + "\n"
	}
	return "alias " + name + "=" + shellsetup.Quote(shell, value) + "\n"
}

func TestIntegrationShimsBashNonLoginOnlyDefinitions(t *testing.T) {
	cases := map[string]struct {
		line   string
		status string
	}{
		"absolute_alias": {"alias claude=\"$HOME/.local/bin/claude\"\n", providerAbsolute},
		"own_function":   {"claude() { command claude \"$@\"; }\n", providerWrapped},
	}
	for label, c := range cases {
		t.Run(label, func(t *testing.T) {
			f := newShimFixture(t, "bash", shimObeySupported)
			f.provider(filepath.Join(f.home, ".local", "bin"), "claude")
			f.write(filepath.Join(f.home, ".bash_profile"), "# my login file\n")
			repairOK(t, "bash")
			f.appendRC(c.line)
			r := repairOK(t, "bash")
			if got := providerCheck(t, r, "claude"); got.Status != c.status || !got.OwnDefinition {
				t.Fatalf("claude %+v, want %s with own_definition", got, c.status)
			}
		})
	}
}

func TestIntegrationShimsHeredocMarkersAreLeftAlone(t *testing.T) {
	for _, shell := range []string{"bash", "zsh"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			repairOK(t, shell)
			f.appendRC("cat <<'EOF' >/dev/null\n" + shellsetup.ShimBlock(shell, f.shims) + "EOF\n" + f.pathLine(f.lateBin("grok")))
			before := f.readRC()
			r := repairOK(t, shell)
			if f.readRC() != before {
				t.Fatalf("a here-document holding the markers was edited:\n%s", f.readRC())
			}
			if !slices.Contains(f.state().Declined, f.profile) {
				t.Fatalf("not declined: %+v", f.state())
			}
			if c := providerCheck(t, r, "grok"); c.Status != providerShadowed || c.Message != declinedSentence(f.profile) {
				t.Fatalf("grok %+v", c)
			}
		})
	}
}

// TestIntegrationShimsPhaseEndsMidProbe ends the shim phase through the seam
// at the second probe start: the completed first start still decides the
// block, which is written, and every provider check is tagged partial.
func TestIntegrationShimsPhaseEndsMidProbe(t *testing.T) {
	t.Run("bash", func(t *testing.T) {
		f := newShimFixture(t, "bash", shimObeySupported)
		repairOK(t, "bash")
		f.appendRC(f.pathLine(f.lateBin("grok")))
		var cancelPhase context.CancelFunc
		starts := 0
		savedPhase, savedHook := newShimPhase, beforeProbeStart
		t.Cleanup(func() { newShimPhase, beforeProbeStart = savedPhase, savedHook })
		newShimPhase = func(ctx context.Context, _ bool) (context.Context, context.CancelFunc) {
			phase, cancel := context.WithCancel(ctx)
			cancelPhase = cancel
			return phase, cancel
		}
		beforeProbeStart = func(string) {
			starts++
			if starts == 2 {
				cancelPhase()
			}
		}
		r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: "bash"})
		if err != nil || !r.Ready {
			t.Fatalf("apply: %+v %v", r, err)
		}
		if starts != 2 {
			t.Fatalf("%d probe starts were attempted, want 2 (the phase ended at the second)", starts)
		}
		for _, c := range providerChecks(t, r) {
			if !c.TimedOut {
				t.Fatalf("partial result not tagged: %+v", c)
			}
		}
		if c := providerCheck(t, r, "grok"); c.Status != providerReordered {
			t.Fatalf("grok %+v", c)
		}
		for _, path := range f.profiles() {
			if !strings.HasSuffix(f.read(path), shellsetup.ShimBlock("bash", f.shims)) {
				t.Fatalf("%s: the block decided from the completed start was not written", path)
			}
			if out, err := exec.Command("bash", "-n", path).CombinedOutput(); err != nil {
				t.Fatalf("%s is not valid bash: %s %v", path, out, err)
			}
		}
	})
}

// TestIntegrationShimsApplyHangingProbeIsBounded: every probe start hangs; the
// apply starts one shell, writes nothing it could not decide, and tags the
// unfinished checks.
func TestIntegrationShimsApplyHangingProbeIsBounded(t *testing.T) {
	t.Run("bash", func(t *testing.T) {
		f := newShimFixture(t, "bash", shimObeySupported)
		repairOK(t, "bash")
		wrapper, log := f.countingShell()
		f.appendRC("[ -f " + shellsetup.Quote("bash", f.slow()) + " ] && sleep 60\n")
		before := f.readRC()
		f.goSlow()
		r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: wrapper})
		if err != nil {
			t.Fatal(err)
		}
		if got := f.lines(log); got != 1 {
			t.Fatalf("%d shell starts, want 1: the phase budget is shared by every start", got)
		}
		if f.readRC() != before {
			t.Fatal("the profile changed although no probe completed")
		}
		if out, err := exec.Command("bash", "-n", f.profile).CombinedOutput(); err != nil {
			t.Fatalf("profile is not valid bash: %s %v", out, err)
		}
		if !timedOut(r, "fresh_shell") || len(providerChecks(t, r)) != 3 {
			t.Fatalf("unfinished checks not reported: %+v", r.Checks)
		}
		for _, c := range providerChecks(t, r) {
			if !c.TimedOut {
				t.Fatalf("untagged provider check: %+v", c)
			}
		}
	})
}

// TestIntegrationShimsSlowLoginStartGivesPartialCheck: a login start slower
// than the --check budget no longer leaves the check timed out at every
// launch: the completed non-login start gives a usable, tagged result.
func TestIntegrationShimsSlowLoginStartGivesPartialCheck(t *testing.T) {
	t.Run("bash", func(t *testing.T) {
		f := newShimFixture(t, "bash", shimObeySupported)
		repairOK(t, "bash")
		appendTo(t, filepath.Join(f.home, ".bash_profile"), "[ -f "+shellsetup.Quote("bash", f.slow())+" ] && sleep 60\n")
		f.goSlow()
		r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: "bash", Check: true})
		if err != nil || !r.Ready {
			t.Fatalf("check with a slow login start is not usable: %+v %v", r.Checks, err)
		}
		for _, name := range providerNames {
			if c := providerCheck(t, r, name); c.Status != providerReady || !c.TimedOut {
				t.Fatalf("%s %+v, want ready tagged as partial", name, c)
			}
		}
	})
}
