//go:build container_fs

package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/festival-installer/internal/shellsetup"
)

// TestIntegrationShimsBridgeOwnDeadlineIsTagged: in an apply, obey bridge
// status hangs past its own 15 s limit; the hook check is a time-out, not
// "stale" or "failed".
func TestIntegrationShimsBridgeOwnDeadlineIsTagged(t *testing.T) {
	t.Run("bash", func(t *testing.T) {
		f := newShimFixture(t, "bash", shimObeySupported)
		repairOK(t, "bash")
		f.slowWhen("bridge status --json", "60")
		f.goSlow()
		r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: "bash"})
		if err != nil {
			t.Fatal(err)
		}
		c := shimChecks(r, "bridge", "failed")
		if len(c) != 1 || !c[0].TimedOut || len(shimChecks(r, "bridge", "stale")) != 0 {
			t.Fatalf("bridge after its own deadline: %+v", r.Checks)
		}
	})
}

// TestIntegrationShimsTerminalInputOwnDeadlineIsTagged: in a fast --check,
// terminal-input setup runs past its own 5 s limit; it is a time-out, never
// upgrade_required (which the app maps to an obey update).
func TestIntegrationShimsTerminalInputOwnDeadlineIsTagged(t *testing.T) {
	t.Run("bash", func(t *testing.T) {
		f := newShimFixture(t, "bash", shimObeySupported)
		repairOK(t, "bash")
		f.execSlowWhen("terminal-input setup --json --check")
		f.goSlow()
		r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: "bash", Check: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(shimChecks(r, "terminal_input", "upgrade_required")) != 0 || !timedOut(r, "terminal_input") {
			t.Fatalf("terminal_input after its own deadline: %+v", r.Checks)
		}
	})
}

// TestIntegrationShimsReprobeTimeoutSaysWhatWasChecked: both starts were
// checked, the block was moved, and the re-probe ran out of time.
func TestIntegrationShimsReprobeTimeoutSaysWhatWasChecked(t *testing.T) {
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
			if starts == 3 {
				cancelPhase()
			}
		}
		r := repairOK(t, "bash")
		c := providerCheck(t, r, "grok")
		if c.Status != providerReordered || !c.TimedOut || !strings.Contains(c.Message, "ran out of time before checking the result") || strings.Contains(c.Message, "terminals only") {
			t.Fatalf("grok %+v", c)
		}
	})
}

// TestIntegrationShimsLongFunctionShadowedGetsBlock: a function longer than
// the probe reads does not stop the shim block when the provider is shadowed.
func TestIntegrationShimsLongFunctionShadowedGetsBlock(t *testing.T) {
	for _, shell := range []string{"bash", "zsh"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			f.writeRC(f.pathLine(f.real) + longDefinition(shell, "command claude", 70<<10))
			repairOK(t, shell)
			late := filepath.Join(f.home, "late-bin")
			f.provider(late, "claude")
			f.appendRC(f.pathLine(late))
			r := repairOK(t, shell)
			// The block is moved for the shadow; whether the long function then
			// reaches the shim is still not known, so it is not claimed.
			if c := providerCheck(t, r, "claude"); c.Status != providerUnclassified || !c.OwnDefinition {
				t.Fatalf("claude %+v", c)
			}
			if !strings.HasSuffix(f.readRC(), shellsetup.ShimBlock(shell, f.shims)) {
				t.Fatal("no shim block for a shadowed provider with a long definition")
			}
		})
	}
}

// execSlowWhen replaces the obey process with a long sleep, so killing it at
// its own deadline leaves no child holding the output pipe open.
func (f *shimFixture) execSlowWhen(call string) {
	f.t.Helper()
	path := filepath.Join(f.bin, "obey")
	script := f.read(path)
	line := "'" + call + "') [ -f " + shellsetup.Quote("sh", f.slow()) + " ] && exec sleep 60; exec \"$(dirname \"$0\")/obey.base\" \"$@\" ;;\n"
	f.write(path, strings.Replace(script, obeyFallthrough, line+obeyFallthrough, 1))
	if err := os.Chmod(path, 0o700); err != nil {
		f.t.Fatal(err)
	}
}

// TestIntegrationShimsStampStaleIsNotReady: obey replaced after the last
// ensure leaves the shims in place but not wrapping; --check says so and is
// not ready, and the next repair runs ensure and makes the stamp current.
func TestIntegrationShimsStampStaleIsNotReady(t *testing.T) {
	t.Run("bash", func(t *testing.T) {
		f := newShimFixture(t, "bash", shimObeySupported)
		repairOK(t, "bash")
		obey := filepath.Join(f.bin, "obey")
		later := time.Now().Add(time.Hour)
		if err := os.Chtimes(obey, later, later); err != nil {
			t.Fatal(err)
		}
		r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: "bash", Check: true})
		if err != nil || r.Ready {
			t.Fatalf("check with a stale stamp: %+v %v", r, err)
		}
		stale := shimChecks(r, "shims", "stale")
		if len(stale) != 1 || !stale[0].Repairable || !strings.Contains(stale[0].Message, "obey changed after its provider shims were written") || len(providerChecks(t, r)) != 0 {
			t.Fatalf("stale stamp report: %+v", r.Checks)
		}
		repairOK(t, "bash")
		out, err := exec.Command(obey, "wrap", "shims", "check", "--dir", f.shims, "--obey", obey, "--json").Output()
		if err != nil || !strings.Contains(string(out), `"stamp_current":true`) {
			t.Fatalf("stamp after the repair: %s %v", out, err)
		}
		if r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: "bash", Check: true}); err != nil || !r.Ready {
			t.Fatalf("check after the repair: %+v %v", r, err)
		}
	})
}

// TestIntegrationShimsShadowedNpxAliasIsNotReordered: moving the block does
// not wrap an alias that never runs the bare name, so it is not reported as
// running under obey.
func TestIntegrationShimsShadowedNpxAliasIsNotReordered(t *testing.T) {
	// zsh, probed once: the PATH shadow is seen first, the block is written,
	// and the re-probe finds the alias never runs the bare name. (In bash the
	// login start already reports absolute_path, which outranks shadowed.)
	t.Run("zsh", func(t *testing.T) {
		f := newShimFixture(t, "zsh", shimObeySupported)
		f.writeRC(f.pathLine(f.real) + aliasLine("zsh", "claude", "npx @anthropic-ai/claude-code"))
		repairOK(t, "zsh")
		f.provider(filepath.Join(f.home, "late-bin"), "claude")
		f.appendRC(f.pathLine(filepath.Join(f.home, "late-bin")))
		r := repairOK(t, "zsh")
		if !strings.HasSuffix(f.readRC(), shellsetup.ShimBlock("zsh", f.shims)) {
			t.Fatal("control: the block was not written for the shadow")
		}
		if c := providerCheck(t, r, "claude"); c.Status != providerAbsolute || !strings.Contains(c.Message, "npx") {
			t.Fatalf("claude %+v", c)
		}
	})
}
