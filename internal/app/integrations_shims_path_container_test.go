//go:build container_fs

package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Obedience-Corp/festival-installer/internal/shellsetup"
)

func assertFunctionHelperFinding(t *testing.T, f *shimFixture, r IntegrationReport, cause, mention string) {
	t.Helper()
	if !r.Ready {
		t.Fatalf("an unusable shim path lowered ready: %+v", r.Checks)
	}
	checks := shimChecks(r, "provider_wrapper", "shims_unavailable")
	if len(checks) != 3 {
		t.Fatalf("provider checks %+v", r.Checks)
	}
	for _, c := range checks {
		if c.Cause != cause || c.TimedOut || !strings.Contains(c.Message, mention) {
			t.Fatalf("finding %+v, want cause %s naming %q", c, cause, mention)
		}
	}
	for _, c := range r.Checks {
		if c.Status == "upgrade_required" || c.ID == "shims" {
			t.Fatalf("an update or a shims failure for a path finding: %+v", c)
		}
	}
	if !strings.Contains(string(f.helperBytes()), "command obey wrap claude") {
		t.Fatal("the function helper was not kept")
	}
	if _, err := os.Stat(f.shims); !os.IsNotExist(err) {
		t.Fatalf("shim directory exists: %v", err)
	}
}

// TestIntegrationShimsUnsupportedPath: an install path holding a character
// obey refuses never reaches obey wrap shims and never fails the repair.
func TestIntegrationShimsUnsupportedPath(t *testing.T) {
	cases := []struct {
		label, managed, mention string
		shells                  []string
	}{
		{"apostrophe", "o'brien", "an apostrophe (')", []string{"bash", "zsh", "fish"}},
		{"colon", "in:stall", "a colon (:)", []string{"bash"}},
	}
	for _, c := range cases {
		for _, shell := range c.shells {
			t.Run(c.label+"/"+shell, func(t *testing.T) {
				f := newShimFixtureAt(t, shell, shimObeySupported, c.managed)
				p0 := f.readRC()
				ctx := context.Background()
				first, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
				if err != nil {
					t.Fatal(err)
				}
				if calls := f.callsMatching("wrap shims"); len(calls) != 0 {
					t.Fatalf("obey wrap shims was called for an unusable path: %q", calls)
				}
				assertFunctionHelperFinding(t, f, first, causeUnsupportedPath, c.mention)
				helper := filepath.Join(f.managed, "shell", "festival."+shell)
				if want := p0 + shellsetup.Block(shellsetup.Source(shell, helper)); f.readRC() != want {
					t.Fatalf("profile is not main's result:\n%q\nwant\n%q", f.readRC(), want)
				}
				p1, h1 := f.readRC(), string(f.helperBytes())
				again, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
				if err != nil || again.Changed || f.readRC() != p1 || string(f.helperBytes()) != h1 {
					t.Fatalf("second run not idempotent: %+v %v", again, err)
				}
				assertFunctionHelperFinding(t, f, again, causeUnsupportedPath, c.mention)
				check, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell, Check: true})
				if err != nil || len(f.callsMatching("wrap shims")) != 0 {
					t.Fatalf("check: %v %q", err, f.obeyCalls())
				}
				assertFunctionHelperFinding(t, f, check, causeUnsupportedPath, c.mention)
			})
		}
	}
	t.Run("double_quote/bash", func(t *testing.T) {
		f := newShimFixtureAt(t, "bash", shimObeySupported, `say "hi"`)
		r := repairOK(t, "bash")
		if len(f.callsMatching("wrap shims ensure")) != 1 || len(shimChecks(r, "shims", "ready")) != 1 {
			t.Fatalf("a double quote, which obey carries, did not get shims: %+v", r.Checks)
		}
		if got := f.resolve("claude"); got != f.shimPath("claude") {
			t.Fatalf("claude resolves to %q", got)
		}
	})
}

// TestIntegrationShimsObeyRefusalIsAFinding: obey refuses every shim for a
// reason the installer did not predict; the result is the same non-blocking
// finding, at every run, not shims/failed.
func TestIntegrationShimsObeyRefusalIsAFinding(t *testing.T) {
	t.Run("bash", func(t *testing.T) {
		f := newShimFixture(t, "bash", shimObeyRefuses)
		for i := 0; i < 2; i++ {
			r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: "bash"})
			if err != nil {
				t.Fatal(err)
			}
			assertFunctionHelperFinding(t, f, r, causeShimsRefused, "without quotes, newlines")
		}
	})
}

// TestIntegrationShimsEnsureErrorsAreFailures: obey failing every shim for a
// reason other than a path it cannot carry is shims/failed; the working shims
// and the stamp from the run before, and the startup files, stay as they were.
func TestIntegrationShimsEnsureErrorsAreFailures(t *testing.T) {
	for label, message := range map[string]string{
		"eacces":    "open shims/.claude.tmp: permission denied",
		"enospc":    "write shims/.claude.tmp: no space left on device",
		"read_only": "open shims/.claude.tmp: read-only file system",
	} {
		t.Run(label+"/bash", func(t *testing.T) {
			f := newShimFixture(t, "bash", shimObeySupported)
			f.appendRC(f.pathLine(f.lateBin("grok")))
			repairOK(t, "bash")
			before := map[string]string{}
			watched := append(f.profiles(), f.shimPath("claude"), f.shimPath("grok"), filepath.Join(f.shims, ".obey-wrap-stamp"), filepath.Join(f.managed, "shell", "festival.bash"))
			for _, path := range watched {
				before[path] = fileStamp(t, path)
			}
			if label == "read_only" {
				if err := os.Chmod(f.shims, 0o555); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(f.shims, 0o755) })
			}
			f.ensureError = message
			f.setObey(shimObeySupported)
			r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: "bash"})
			if err != nil || r.Ready {
				t.Fatalf("repair: %+v %v", r, err)
			}
			failed := shimChecks(r, "shims", "failed")
			if len(failed) != 1 || failed[0].TimedOut || !failed[0].Repairable || !strings.Contains(failed[0].Message, message) || len(shimChecks(r, "provider_wrapper", "shims_unavailable")) != 0 {
				t.Fatalf("checks %+v", r.Checks)
			}
			for _, path := range watched {
				if fileStamp(t, path) != before[path] {
					t.Fatalf("a failed ensure changed %s", path)
				}
			}
		})
	}
}
