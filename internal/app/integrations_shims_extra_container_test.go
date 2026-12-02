//go:build container_fs

package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Obedience-Corp/festival-installer/internal/shellsetup"
)

func TestIntegrationShimsReorderMovesBlockPastLaterLines(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newReordered(t, shell)
			late2 := filepath.Join(f.home, "late-bin2")
			f.provider(late2, "claude")
			f.appendRC(f.pathLine(late2))
			if got := f.resolve("claude"); got != filepath.Join(late2, "claude") {
				t.Fatalf("control: claude resolves to %q", got)
			}
			prev := f.readRC()
			mainAt := strings.Index(prev, shellsetup.Begin)
			r := repairOK(t, shell)
			cut, err := shellsetup.MergeMarked(prev, shellsetup.ShimBegin, shellsetup.ShimEnd, "")
			if err != nil || f.readRC() != cut+shellsetup.ShimBlock(shell, f.shims) {
				t.Fatalf("block was not moved past the later line:\n%s", f.readRC())
			}
			if strings.Index(f.readRC(), shellsetup.Begin) != mainAt {
				t.Fatal("main block moved")
			}
			if c := providerCheck(t, r, "claude"); c.Status != providerReordered || !strings.Contains(c.Shadow, "late-bin2") {
				t.Fatalf("claude %+v", c)
			}
			if c := providerCheck(t, r, "grok"); c.Status != providerReady {
				t.Fatalf("grok %+v", c)
			}
			if got := f.resolve("claude"); got != f.shimPath("claude") {
				t.Fatalf("claude resolves to %q after the move", got)
			}
			if again := repairOK(t, shell); again.Changed {
				t.Fatalf("third repair changed something: %+v", again)
			}
		})
	}
}

func TestIntegrationShimsDisableUsesRecordedProfiles(t *testing.T) {
	t.Run("bash", func(t *testing.T) {
		f := newShimFixture(t, "bash", shimObeySupported)
		repairOK(t, "bash")
		other := filepath.Join(f.home, "other-rc")
		f.write(other, "# mine\n"+shellsetup.ShimBlock("bash", f.shims))
		state, err := json.Marshal(map[string]any{"schema_version": shimStateSchemaVersion, "written": []string{other}})
		if err != nil {
			t.Fatal(err)
		}
		f.write(f.statePath(), string(state))
		r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: "bash", Disable: true})
		if err != nil || !r.Disabled {
			t.Fatalf("disable: %+v %v", r, err)
		}
		if f.read(other) != "# mine\n" || len(f.state().Written) != 0 {
			t.Fatalf("recorded profile kept its block: %q %+v", f.read(other), f.state())
		}
	})
}

func TestIntegrationShimsNeverTouchDaemonOrHooks(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			if err := os.WriteFile(f.hooks, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			steps := []IntegrationOptions{{}, {}, {Check: true}, {KeepPathOrder: true}, {}, {Enable: true}, {}, {Disable: true}, {}, {Enable: true}, {}}
			applies, disabled := 0, false
			for _, opts := range steps {
				opts.Shell = shell
				if _, err := ReconcileIntegrations(context.Background(), opts); err != nil {
					t.Fatalf("%+v: %v", opts, err)
				}
				disabled = opts.Disable || disabled && !opts.Enable
				if !opts.Check && !disabled {
					applies++
				}
			}
			ensures := 0
			for _, call := range f.obeyCalls() {
				for _, banned := range []string{"service", "daemon", "stop", "restart", "bridge install", "bridge uninstall", "wrap shell-init"} {
					if strings.HasPrefix(call, banned) {
						t.Fatalf("obey was asked to %q", call)
					}
				}
				if strings.HasPrefix(call, "wrap shims") && !strings.Contains(call, "--dir "+f.shims) {
					t.Fatalf("shim call without the shim directory: %q", call)
				}
				if strings.HasPrefix(call, "wrap shims ensure") {
					ensures++
				}
			}
			if ensures != applies || applies != 8 {
				t.Fatalf("ensure calls %d, apply runs %d: %q", ensures, applies, f.obeyCalls())
			}
		})
	}
}

type releasedCheck struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	Message    string `json:"message"`
	Path       string `json:"path"`
	Repairable bool   `json:"repairable"`
}

type releasedReport struct {
	Schema      string          `json:"schema"`
	Shell       string          `json:"shell"`
	Ready       bool            `json:"ready"`
	Changed     bool            `json:"changed"`
	NewTerminal bool            `json:"new_terminal"`
	Disabled    bool            `json:"disabled"`
	Checks      []releasedCheck `json:"checks"`
}

func TestIntegrationShimsReportJSONShape(t *testing.T) {
	t.Run("bash", func(t *testing.T) {
		f := newShimFixture(t, "bash", shimObeySupported)
		repairOK(t, "bash")
		f.appendRC(f.pathLine(f.lateBin("grok")))
		r := repairOK(t, "bash")
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		var old releasedReport
		if err := json.Unmarshal(data, &old); err != nil || old.Schema != IntegrationSchema || old.Ready != r.Ready {
			t.Fatalf("released decode: %+v %v", old, err)
		}
		allowed := map[string]bool{providerReady: true, providerWrapped: true, providerReordered: true, providerAbsolute: true, providerNotInstalled: true, providerUnavailable: true, providerShadowed: true}
		var statuses []string
		for _, c := range old.Checks {
			if c.ID == "provider_wrapper" {
				statuses = append(statuses, c.Status)
				if !allowed[c.Status] {
					t.Fatalf("status %q", c.Status)
				}
			}
		}
		var want []string
		for _, c := range providerChecks(t, r) {
			want = append(want, c.Status)
		}
		if strings.Join(statuses, ",") != strings.Join(want, ",") || len(statuses) != 3 || !strings.Contains(strings.Join(statuses, ","), providerReordered) {
			t.Fatalf("statuses %v, want %v", statuses, want)
		}
		future := `{"schema":"festival-integrations/v1","shell":"bash","ready":true,"changed":false,"new_terminal":false,"disabled":false,"future_key":{"x":1},"checks":[{"id":"provider_wrapper","status":"future_status_x","message":"m","repairable":false,"future_key":"y"}]}`
		var decoded releasedReport
		if err := json.Unmarshal([]byte(future), &decoded); err != nil || !decoded.Ready || decoded.Checks[0].Status != "future_status_x" {
			t.Fatalf("unknown status or field broke a released decode: %+v %v", decoded, err)
		}
		var raw struct {
			Checks []map[string]any `json:"checks"`
		}
		if err := json.Unmarshal(data, &raw); err != nil {
			t.Fatal(err)
		}
		for _, c := range raw.Checks {
			if c["provider"] == "claude" {
				if _, ok := c["undo"]; ok || c["status"] != providerReady {
					t.Fatalf("base status check carries undo: %v", c)
				}
			}
		}
	})
}

// TestIntegrationShimsDisableRestoresExactBytes compares with the bytes the
// person had before any repair, not with output of the code under test.
func TestIntegrationShimsDisableRestoresExactBytes(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		for _, finalNewline := range []bool{true, false} {
			name := shell + "/final_newline"
			if !finalNewline {
				name = shell + "/no_final_newline"
			}
			t.Run(name, func(t *testing.T) {
				f := newShimFixture(t, shell, shimObeySupported)
				p0 := "# my settings\n" + strings.TrimSuffix(f.pathLine(f.real), "\n")
				if finalNewline {
					p0 += "\n"
				}
				f.writeRC(p0)
				login := filepath.Join(f.home, ".bash_profile")
				var b0 string
				if shell == "bash" {
					b0 = f.read(login)
				}
				repairOK(t, shell)
				late := f.pathLine(f.lateBin("grok"))
				f.appendRC(late)
				if c := providerCheck(t, repairOK(t, shell), "grok"); c.Status != providerReordered {
					t.Fatalf("control: grok %+v", c)
				}
				r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: shell, Disable: true})
				if err != nil || !r.Disabled {
					t.Fatalf("disable: %+v %v", r, err)
				}
				want := p0 + late
				if !finalNewline {
					want = p0 + "\n" + late
				}
				if got := f.readRC(); got != want {
					t.Fatalf("profile after disable:\n%q\nwant the person's bytes plus their later line:\n%q", got, want)
				}
				if shell == "bash" && f.read(login) != b0 {
					t.Fatalf(".bash_profile after disable %q, want %q", f.read(login), b0)
				}
			})
		}
	}
}
