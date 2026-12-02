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

func shimChecks(r IntegrationReport, id, status string) []IntegrationCheck {
	var out []IntegrationCheck
	for _, c := range r.Checks {
		if c.ID == id && c.Status == status {
			out = append(out, c)
		}
	}
	return out
}

func assertShimsUnavailable(t *testing.T, r IntegrationReport) {
	t.Helper()
	got := shimChecks(r, "provider_wrapper", "shims_unavailable")
	if len(got) != len(providerNames) {
		t.Fatalf("want %d shims_unavailable checks, got %+v", len(providerNames), r.Checks)
	}
	for i, name := range providerNames {
		if got[i].Provider != name || got[i].Repairable {
			t.Fatalf("check %d = %+v, want provider %s not repairable", i, got[i], name)
		}
	}
	if len(shimChecks(r, "provider_wrapper", "conflict")) != 0 {
		t.Fatalf("conflict emitted: %+v", r.Checks)
	}
}

func (f *shimFixture) helperBytes() []byte {
	f.t.Helper()
	body, err := os.ReadFile(filepath.Join(f.managed, "shell", "festival."+f.shell))
	if err != nil {
		f.t.Fatal(err)
	}
	return body
}

func TestIntegrationShimsEnsureWritesHelperAndPrependsDirectory(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			ctx := context.Background()
			first, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if err != nil || !first.Ready || !first.Changed {
				t.Fatalf("apply: %+v %v", first, err)
			}
			ensure := f.callsMatching("wrap shims ensure")
			want := "wrap shims ensure --dir " + f.shims + " --obey " + filepath.Join(f.bin, "obey") + " --json"
			if len(ensure) != 1 || ensure[0] != want {
				t.Fatalf("ensure calls %q, want one %q", ensure, want)
			}
			if got := f.callsMatching("wrap shell-init"); len(got) != 0 {
				t.Fatalf("shell-init was run for a shim-capable obey: %q", got)
			}
			text := string(f.helperBytes())
			if strings.Contains(text, "obey wrap") {
				t.Fatalf("helper still holds provider functions:\n%s", text)
			}
			prepend := "__festival_prepend_path " + shellsetup.Quote(shell, f.shims) + "\n"
			if shell == "fish" {
				prepend = "fish_add_path --move --prepend --global " + shellsetup.Quote(shell, f.shims) + "\n"
			}
			at, tool := strings.Index(text, prepend), strings.Index(text, "FESTIVAL_APP_TOOL_BIN")
			if at < 0 || at < tool {
				t.Fatalf("shim directory prepend missing or before FESTIVAL_APP_TOOL_BIN:\n%s", text)
			}
			for _, name := range providerNames {
				if got := f.resolve(name); got != filepath.Join(f.shims, name) {
					t.Fatalf("%s resolves to %q, want the shim", name, got)
				}
			}
			second, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if err != nil || !second.Ready || second.Changed {
				t.Fatalf("repeat: %+v %v", second, err)
			}
			before := f.callsMatching("wrap shims check")
			check, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell, Check: true})
			if err != nil || !check.Ready || len(f.callsMatching("wrap shims check")) != len(before)+1 {
				t.Fatalf("check: %+v %v calls=%q", check, err, f.obeyCalls())
			}
		})
	}
}

func TestIntegrationShimsOldObeyNotOwnedKeepsFunctionHelper(t *testing.T) {
	modes := map[string]shimObeyMode{"exit1": shimObeyOldExit1, "exit0_text": shimObeyOldExit0NonJSON}
	for label, mode := range modes {
		for _, shell := range []string{"bash", "zsh", "fish"} {
			t.Run(label+"/"+shell, func(t *testing.T) {
				f := newShimFixture(t, shell, mode)
				r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: shell})
				if err != nil || !r.Ready {
					t.Fatalf("apply: %+v %v", r, err)
				}
				assertShimsUnavailable(t, r)
				if !strings.Contains(string(f.helperBytes()), "command obey wrap claude") {
					t.Fatal("function helper was not written")
				}
				if got := f.callsMatching("wrap shell-init"); len(got) != 1 {
					t.Fatalf("shell-init calls %q, want one", got)
				}
				if _, err := os.Stat(f.shims); !os.IsNotExist(err) {
					t.Fatalf("shim directory exists: %v", err)
				}
			})
		}
	}
}

func TestIntegrationShimsOldObeyOwnedAsksForUpdate(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeyOldExit1)
			ctx := context.Background()
			first, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if err != nil || !first.Ready {
				t.Fatalf("unowned apply: %+v %v", first, err)
			}
			h0 := f.helperBytes()
			f.ownObey()
			r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if err != nil || r.Ready || r.Changed {
				t.Fatalf("owned apply: %+v %v", r, err)
			}
			upgrade := shimChecks(r, "obey", "upgrade_required")
			if len(upgrade) != 1 || upgrade[0].Cause != causeShimsUnsupported || !upgrade[0].Repairable || upgrade[0].Path != filepath.Join(f.bin, "obey") {
				t.Fatalf("upgrade check %+v", upgrade)
			}
			assertShimsUnavailable(t, r)
			if string(f.helperBytes()) != string(h0) {
				t.Fatal("helper changed for an owned obey without shims")
			}
			if _, err := os.Stat(f.shims); !os.IsNotExist(err) {
				t.Fatalf("shim directory exists: %v", err)
			}
		})
	}
}

func TestIntegrationShimsShellInitFailureHasCause(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeyShellInitFails)
			r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: shell})
			if err != nil || r.Ready {
				t.Fatalf("apply: %+v %v", r, err)
			}
			upgrade := shimChecks(r, "obey", "upgrade_required")
			if len(upgrade) != 1 || upgrade[0].Cause != causeShellInit {
				t.Fatalf("upgrade check %+v", r.Checks)
			}
			for _, c := range r.Checks {
				if c.Cause == causeShimsUnsupported {
					t.Fatalf("shims_unsupported reported for a shell-init failure: %+v", c)
				}
			}
			if len(f.callsMatching("wrap shell-init")) != 1 {
				t.Fatalf("shell-init was not called: %q", f.obeyCalls())
			}
			if _, err := os.Stat(filepath.Join(f.managed, "shell", "festival."+shell)); !os.IsNotExist(err) {
				t.Fatalf("helper written after a shell-init failure: %v", err)
			}
		})
	}
}

func TestIntegrationShimsEnsureFailureLeavesHelperUntouched(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			ctx := context.Background()
			if r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell}); err != nil || !r.Ready {
				t.Fatalf("apply: %+v %v", r, err)
			}
			h0 := f.helperBytes()
			f.setObey(shimObeyEnsureFails)
			r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if err != nil || r.Ready {
				t.Fatalf("failing apply: %+v %v", r, err)
			}
			failed := shimChecks(r, "shims", "failed")
			if len(failed) != 1 || !failed[0].Repairable {
				t.Fatalf("shims check %+v", r.Checks)
			}
			if string(f.helperBytes()) != string(h0) {
				t.Fatal("helper changed after a failed ensure")
			}
			if len(f.callsMatching("wrap shims ensure")) != 2 {
				t.Fatalf("second ensure did not run: %q", f.obeyCalls())
			}
		})
	}
}

func TestIntegrationShimsFutureSchemaIsUnavailableEvenWhenOwned(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeyFutureSchema)
			f.ownObey()
			r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: shell})
			if err != nil || !r.Ready {
				t.Fatalf("apply: %+v %v", r, err)
			}
			if len(shimChecks(r, "obey", "upgrade_required")) != 0 {
				t.Fatalf("upgrade_required for a newer shim schema: %+v", r.Checks)
			}
			for _, c := range r.Checks {
				if c.Cause != "" {
					t.Fatalf("cause set: %+v", c)
				}
			}
			assertShimsUnavailable(t, r)
			first := shimChecks(r, "provider_wrapper", "shims_unavailable")[0]
			if !strings.Contains(first.Message, "schema 2") || !strings.Contains(first.Message, "reads 1") {
				t.Fatalf("message lacks schema numbers: %q", first.Message)
			}
		})
	}
}
