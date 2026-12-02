//go:build container_fs

package app

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/festival-installer/internal/shellsetup"
)

func (f *shimFixture) appendRC(text string) {
	f.t.Helper()
	file, err := os.OpenFile(f.profile, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	if _, err := file.WriteString(text); err != nil {
		f.t.Fatal(err)
	}
}

func (f *shimFixture) resolveLogin(name string) string {
	f.t.Helper()
	cmd := map[string]string{"zsh": "whence -p " + name, "bash": "type -P " + name, "fish": "command -s " + name}[f.shell]
	path, err := exec.LookPath(f.shell)
	if err != nil {
		f.t.Fatal(err)
	}
	out, _ := shellsetup.RunProbe(context.Background(), path, "-lic", cmd)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

func (f *shimFixture) lateBin(names ...string) string {
	dir := filepath.Join(f.home, "late-bin")
	for _, name := range names {
		f.provider(dir, name)
	}
	return dir
}

func (f *shimFixture) profiles() []string {
	f.t.Helper()
	files, err := integrationProfiles(f.shell)
	if err != nil {
		f.t.Fatal(err)
	}
	return files
}

func (f *shimFixture) shimPath(name string) string { return filepath.Join(f.shims, name) }

func providerChecks(t *testing.T, r IntegrationReport) []IntegrationCheck {
	t.Helper()
	var out []IntegrationCheck
	for _, c := range r.Checks {
		if c.ID == "provider_wrapper" {
			out = append(out, c)
		}
		if c.Status == "conflict" {
			t.Fatalf("conflict emitted: %+v", c)
		}
	}
	return out
}

func providerCheck(t *testing.T, r IntegrationReport, name string) IntegrationCheck {
	t.Helper()
	for _, c := range providerChecks(t, r) {
		if c.Provider == name {
			return c
		}
	}
	t.Fatalf("no provider_wrapper check for %s: %+v", name, r.Checks)
	return IntegrationCheck{}
}

func ownDefinition(shell, kind, name, target string) string {
	switch {
	case shell == "fish" && kind == "bare":
		return "function " + name + "\n command " + name + " $argv\nend\n"
	case shell == "fish" && kind == "flag":
		return "function " + name + "\n command " + name + " $argv --x\nend\n"
	case shell == "fish":
		return "function " + name + "\n " + shellsetup.Quote("fish", target) + " $argv\nend\n"
	case kind == "bare":
		return name + "() { command " + name + " \"$@\"; }\n"
	case kind == "flag":
		return "alias " + name + "='" + name + " --x'\n"
	case kind == "absfunc":
		return name + "() { " + shellsetup.Quote(shell, target) + " \"$@\"; }\n"
	}
	return "alias " + name + "=" + shellsetup.Quote(shell, target) + "\n"
}

func TestIntegrationShimsProviderStatuses(t *testing.T) {
	type tc struct {
		label  string
		setup  func(f *shimFixture) string
		status map[string]string
		own    map[string]bool
	}
	cases := []tc{
		{"a_nothing", func(*shimFixture) string { return "" }, map[string]string{"claude": providerReady, "codex": providerReady, "grok": providerReady}, nil},
		{"b_function", func(f *shimFixture) string { return ownDefinition(f.shell, "bare", "claude", "") }, map[string]string{"claude": providerWrapped, "codex": providerReady, "grok": providerReady}, map[string]bool{"claude": true}},
		{"c_alias_bare", func(f *shimFixture) string { return ownDefinition(f.shell, "flag", "codex", "") }, map[string]string{"claude": providerReady, "codex": providerWrapped, "grok": providerReady}, map[string]bool{"codex": true}},
		{"d_function_absolute", func(f *shimFixture) string {
			return ownDefinition(f.shell, "absfunc", "claude", filepath.Join(f.real, "claude"))
		}, map[string]string{"claude": providerAbsolute, "codex": providerReady, "grok": providerReady}, map[string]bool{"claude": true}},
		{"e_alias_absolute", func(f *shimFixture) string {
			return ownDefinition(f.shell, "absalias", "grok", filepath.Join(f.real, "grok"))
		}, map[string]string{"claude": providerReady, "codex": providerReady, "grok": providerAbsolute}, map[string]bool{"grok": true}},
		{"f_codex_missing", func(f *shimFixture) string {
			if err := os.Remove(filepath.Join(f.real, "codex")); err != nil {
				f.t.Fatal(err)
			}
			return ""
		}, map[string]string{"claude": providerReady, "codex": providerNotInstalled, "grok": providerReady}, nil},
	}
	for _, shell := range []string{"bash", "zsh", "fish"} {
		for _, c := range cases {
			t.Run(shell+"/"+c.label, func(t *testing.T) {
				f := newShimFixture(t, shell, shimObeySupported)
				f.writeRC(f.pathLine(f.real) + c.setup(f))
				r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: shell})
				if err != nil || !r.Ready {
					t.Fatalf("apply: %+v %v", r, err)
				}
				checks := providerChecks(t, r)
				if len(checks) != 3 {
					t.Fatalf("provider checks %+v", r.Checks)
				}
				for i, name := range providerNames {
					got := checks[i]
					if got.Provider != name || got.Status != c.status[name] || got.OwnDefinition != c.own[name] {
						t.Fatalf("%s: %+v, want status %s own %v", name, got, c.status[name], c.own[name])
					}
					if got.Status == providerAbsolute && (!strings.Contains(got.Message, filepath.Join(f.real, name)) || got.Resolved != f.shimPath(name)) {
						t.Fatalf("absolute_path check %+v", got)
					}
				}
				at := -1
				for i, check := range r.Checks {
					if check.ID == "fresh_shell" && check.Status == "ready" {
						at = i
					}
				}
				if at < 0 || r.Checks[at-1].Provider != "grok" {
					t.Fatalf("fresh_shell/ready does not follow the provider checks: %+v", r.Checks)
				}
			})
		}
	}
}

func TestIntegrationShimsReorderedReportsOwnDefinition(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			f.writeRC(f.pathLine(f.real) + ownDefinition(shell, "bare", "claude", ""))
			ctx := context.Background()
			if r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell}); err != nil || providerCheck(t, r, "claude").Status != providerWrapped {
				t.Fatalf("first repair: %+v %v", r, err)
			}
			f.appendRC(f.pathLine(f.lateBin("claude")))
			r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if err != nil || !r.Ready {
				t.Fatalf("reorder repair: %+v %v", r, err)
			}
			if c := providerCheck(t, r, "claude"); c.Status != providerReordered || !c.OwnDefinition {
				t.Fatalf("claude %+v", c)
			}
			for _, name := range []string{"codex", "grok"} {
				if c := providerCheck(t, r, name); c.Status != providerReady || c.OwnDefinition {
					t.Fatalf("%s %+v", name, c)
				}
			}
			again, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if c := providerCheck(t, again, "claude"); err != nil || c.Status != providerWrapped || !c.OwnDefinition {
				t.Fatalf("second repair claude %+v %v", c, err)
			}
		})
	}
}

func TestIntegrationShimsReorderWritesBlockAtEnd(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			ctx := context.Background()
			if r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell}); err != nil || !r.Ready {
				t.Fatalf("first repair: %+v %v", r, err)
			}
			late := f.lateBin("grok")
			personLine := f.pathLine(late)
			f.appendRC(personLine)
			p0 := f.readRC()
			mainAt := strings.Index(p0, shellsetup.Begin)
			if got := f.resolve("grok"); got != filepath.Join(late, "grok") {
				t.Fatalf("control: grok resolves to %q before the repair", got)
			}
			if got := f.resolve("claude"); got != f.shimPath("claude") {
				t.Fatalf("control: claude resolves to %q", got)
			}
			r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if err != nil || !r.Ready || !r.Changed {
				t.Fatalf("reorder repair: %+v %v", r, err)
			}
			p1 := f.readRC()
			if !strings.HasPrefix(p1, p0) || p1[len(p0):] != shellsetup.ShimBlock(shell, f.shims) {
				t.Fatalf("profile is not P0 plus one shim block:\n%s", p1)
			}
			if strings.Index(p1, shellsetup.Begin) != mainAt {
				t.Fatal("main block moved")
			}
			g := providerCheck(t, r, "grok")
			if g.Status != providerReordered || g.Path != f.profile || g.Undo != undoKeepPathOrder || g.Shadow != late {
				t.Fatalf("grok %+v", g)
			}
			if !strings.Contains(g.Message, f.profile) || !strings.Contains(g.Message, "Line ") || strings.Contains(g.Message, strings.TrimSpace(personLine)) {
				t.Fatalf("grok message %q", g.Message)
			}
			for _, name := range []string{"claude", "codex"} {
				if c := providerCheck(t, r, name); c.Status != providerReady {
					t.Fatalf("%s %+v", name, c)
				}
			}
			if got := f.resolve("grok"); got != f.shimPath("grok") {
				t.Fatalf("after the repair grok resolves to %q", got)
			}
			third, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if err != nil || third.Changed || providerCheck(t, third, "grok").Status != providerReady {
				t.Fatalf("third repair: %+v %v", third, err)
			}
			if f.readRC() != p1 {
				t.Fatal("third repair changed the profile")
			}
			check, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell, Check: true})
			if err != nil || !check.Ready {
				t.Fatalf("check: %+v %v", check, err)
			}
		})
	}
}

func TestIntegrationShimsPersonsLaterPathLineKeepsWinning(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			ctx := context.Background()
			if r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell}); err != nil || !r.Ready {
				t.Fatalf("first repair: %+v %v", r, err)
			}
			goBin := filepath.Join(f.home, "go", "bin")
			if err := os.MkdirAll(goBin, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(goBin, "camp"), []byte("#!/bin/sh\necho dev camp\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			f.appendRC(f.pathLine(goBin) + f.pathLine(f.lateBin("grok")))
			r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if err != nil || !r.Ready || providerCheck(t, r, "grok").Status != providerReordered {
				t.Fatalf("repair: %+v %v", r, err)
			}
			if got := f.resolve("camp"); got != filepath.Join(goBin, "camp") {
				t.Fatalf("camp resolves to %q, want the person's dev camp", got)
			}
			if got := f.resolve("grok"); got != f.shimPath("grok") {
				t.Fatalf("grok resolves to %q", got)
			}
		})
	}
}

func lateStartupLine(f *shimFixture) {
	f.t.Helper()
	real := shellsetup.Quote(f.shell, f.real)
	switch f.shell {
	case "zsh":
		if err := os.WriteFile(filepath.Join(f.home, ".zlogin"), []byte("export PATH="+real+":$PATH\n"), 0o600); err != nil {
			f.t.Fatal(err)
		}
		f.writeRC("")
	case "bash":
		f.writeRC("trap 'PATH=" + f.real + ":$PATH' DEBUG\n")
	case "fish":
		f.writeRC("function __f --on-variable PATH\n  if test (string split : -- \"$PATH\")[1] != " + real + "\n    set -gx PATH " + real + " $PATH\n  end\nend\nset -gx PATH " + real + " $PATH\n")
	}
}

func TestIntegrationShimsLateStartupLineStaysShadowed(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			lateStartupLine(f)
			ctx := context.Background()
			r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if err != nil || !r.Ready {
				t.Fatalf("repair: %+v %v", r, err)
			}
			body := f.readRC()
			if !strings.Contains(body, shellsetup.ShimBegin) {
				t.Fatalf("no shim block was tried:\n%s", body)
			}
			if got := f.resolveLogin("claude"); got != filepath.Join(f.real, "claude") {
				t.Fatalf("control: with the block in place a login shell resolves claude to %q, so the late line did not win", got)
			}
			for _, name := range providerNames {
				c := providerCheck(t, r, name)
				if c.Status != providerShadowed || c.Undo != "" || c.Repairable || !strings.Contains(c.Message, f.real) || !strings.Contains(c.Message, "obey wrap "+name) {
					t.Fatalf("%s %+v", name, c)
				}
			}
			again, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if err != nil || !again.Ready || f.readRC() != body {
				t.Fatalf("second repair changed the profile or failed: %+v %v", again, err)
			}
		})
	}
}

func TestIntegrationShimsProbeFailureIsReportedNotFatal(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell+"/timeout", func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			f.appendRC("sleep 60\n")
			start := time.Now()
			r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: shell})
			t.Logf("apply with a hanging profile took %s", time.Since(start))
			if err != nil {
				t.Fatal(err)
			}
			failed := shimChecks(r, "fresh_shell", "failed")
			if len(failed) != 1 || !failed[0].TimedOut || !strings.Contains(failed[0].Message, "15 seconds") {
				t.Fatalf("fresh_shell %+v", r.Checks)
			}
			for _, c := range providerChecks(t, r) {
				if !c.TimedOut || c.Status != "failed" {
					t.Fatalf("an unchecked provider was given a status: %+v", c)
				}
			}
			if len(providerChecks(t, r)) != 3 || strings.Contains(f.readRC(), shellsetup.ShimBegin) {
				t.Fatalf("provider checks missing or a shim block after a failed probe: %+v", r.Checks)
			}
		})
		t.Run(shell+"/missing_shell", func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			before := f.readRC()
			r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: filepath.Join(f.home, "no-such-dir", shell)})
			if err != nil || len(shimChecks(r, "shell", "unavailable")) != 1 || len(providerChecks(t, r)) != 0 {
				t.Fatalf("missing shell: %+v %v", r, err)
			}
			if f.readRC() != before {
				t.Fatal("profile written for a missing shell")
			}
		})
	}
}

func fileStamp(t *testing.T, path string) string {
	t.Helper()
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return "absent"
	}
	if err != nil {
		t.Fatal(err)
	}
	if info.IsDir() {
		return "directory|" + info.ModTime().String()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.ModTime().String() + "|" + string(data)
}

func TestIntegrationShimsCheckModeWritesNothing(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			ctx := context.Background()
			if r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell}); err != nil || !r.Ready {
				t.Fatalf("first repair: %+v %v", r, err)
			}
			f.appendRC(f.pathLine(f.lateBin("grok")))
			watched := append(f.profiles(), filepath.Join(f.managed, shimStateName), filepath.Join(f.managed, "integrations.json"), filepath.Join(f.managed, "shell", "festival."+shell))
			before := map[string]string{}
			for _, path := range watched {
				before[path] = fileStamp(t, path)
			}
			r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell, Check: true})
			if err != nil || r.Ready {
				t.Fatalf("check: %+v %v", r, err)
			}
			if c := providerCheck(t, r, "grok"); c.Status != providerShadowed || !c.Repairable {
				t.Fatalf("grok %+v", c)
			}
			for _, path := range watched {
				if fileStamp(t, path) != before[path] {
					t.Fatalf("--check changed %s", path)
				}
			}
			if r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell}); err != nil || !r.Ready {
				t.Fatalf("apply: %+v %v", r, err)
			}
			if r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell, Check: true}); err != nil || !r.Ready {
				t.Fatalf("check after apply: %+v %v", r, err)
			}
		})
	}
}

func TestIntegrationShimsNoStateFileWithoutBlock(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			ctx := context.Background()
			statePath := filepath.Join(f.managed, shimStateName)
			for i := 0; i < 2; i++ {
				if r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell}); err != nil || !r.Ready {
					t.Fatalf("repair %d: %+v %v", i, r, err)
				}
			}
			if _, err := os.Stat(statePath); !os.IsNotExist(err) {
				t.Fatalf("state file exists without a block: %v", err)
			}
			f.appendRC(f.pathLine(f.lateBin("grok")))
			if r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell}); err != nil || !r.Ready {
				t.Fatalf("reorder repair: %+v %v", r, err)
			}
			_, st, err := readShimState(statePath)
			if err != nil {
				t.Fatal(err)
			}
			want := f.profiles()
			if strings.Join(st.Written, "|") != strings.Join(want, "|") {
				t.Fatalf("written %q, want %q", st.Written, want)
			}
		})
	}
}

func TestIntegrationShimsCheckHasTotalDeadline(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			started := filepath.Join(f.home, "probe-started")
			f.appendRC("touch " + shellsetup.Quote(shell, started) + "\nsleep 60\n")
			ctx := context.Background()
			apply, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if err != nil {
				t.Fatal(err)
			}
			if failed := shimChecks(apply, "fresh_shell", "failed"); len(failed) != 1 || !failed[0].TimedOut {
				t.Fatalf("apply: %+v", apply.Checks)
			}
			f.setObey(shimObeyCheckHangs)
			if err := os.Remove(started); err != nil {
				t.Fatalf("the apply probe never started the shell: %v", err)
			}
			start := time.Now()
			r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell, Check: true})
			t.Logf("--check with a hanging obey and profile took %s", time.Since(start))
			if report, err := json.Marshal(r); err == nil {
				t.Logf("budget-expiry report (%s): %s", shell, report)
			}
			if err != nil || r.Schema != IntegrationSchema || r.Ready {
				t.Fatalf("check: %+v %v", r, err)
			}
			shims := shimChecks(r, "shims", "failed")
			if len(shims) != 1 || !shims[0].TimedOut {
				t.Fatalf("shims check: %+v", r.Checks)
			}
			assertTimeoutsTruthful(t, r, f.shellPath())
			if !timedOut(r, "fresh_shell") {
				t.Fatalf("the probe that could not start is not reported: %+v", r.Checks)
			}
			for _, c := range providerChecks(t, r) {
				if !c.TimedOut {
					t.Fatalf("a provider check after a timeout without timed_out: %+v", c)
				}
			}
			if _, err := os.Stat(started); !os.IsNotExist(err) {
				t.Fatal("the probe shell started after the shims check used the whole budget")
			}
		})
	}
}

func (f *shimFixture) shellPath() string {
	f.t.Helper()
	path, err := exec.LookPath(f.shell)
	if err != nil {
		f.t.Fatal(err)
	}
	return path
}
