//go:build container_fs

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Obedience-Corp/festival-installer/internal/shellsetup"
)

// TestIntegrationShimsArithmeticAboveMainBlock: shell arithmetic shifts and a
// closed here-document above Festival's block leave the repair as on main.
func TestIntegrationShimsArithmeticAboveMainBlock(t *testing.T) {
	for _, shell := range []string{"bash", "zsh"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			lines := "x=$((1 << 16))\nx=$((1<<16))\n(( y = 1 << 20 ))\nz=$[1 << 2]\necho \"a << b\" >/dev/null\n# cat <<EOF\ncat <<< here >/dev/null\ncat <<'EOF' >/dev/null\nhello\nEOF\n"
			f.writeRC(f.pathLine(f.real) + lines)
			for i := 0; i < 2; i++ {
				r := repairOK(t, shell)
				if len(shimChecks(r, "profile", "failed")) != 0 || i == 1 && r.Changed {
					t.Fatalf("repair %d: %+v", i, r.Checks)
				}
			}
			if !strings.HasPrefix(f.readRC(), f.pathLine(f.real)+lines) || !strings.Contains(f.readRC(), shellsetup.Begin) {
				t.Fatalf("profile:\n%s", f.readRC())
			}
		})
	}
}

func longDefinition(shell, end string, size int) string {
	var b strings.Builder
	if shell == "fish" {
		b.WriteString("function claude\n")
		for b.Len() < size {
			fmt.Fprintf(&b, "  set -l filler_%d aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n", b.Len())
		}
		b.WriteString("  " + end + " $argv\nend\n")
		return b.String()
	}
	b.WriteString("claude() {\n")
	for b.Len() < size {
		fmt.Fprintf(&b, "  local filler_%d=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n", b.Len())
	}
	b.WriteString("  " + end + " \"$@\"\n}\n")
	return b.String()
}

func TestIntegrationShimsLongFunction(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		for _, c := range []struct {
			label, status string
			size          int
			absolute      bool
		}{
			{"wrapped_4k", providerWrapped, 4 << 10, false},
			{"absolute_4k", providerAbsolute, 4 << 10, true},
			{"over_limit", providerUnclassified, 70 << 10, false},
		} {
			t.Run(shell+"/"+c.label, func(t *testing.T) {
				f := newShimFixture(t, shell, shimObeySupported)
				end := "command claude"
				if c.absolute {
					end = filepath.Join(f.real, "claude")
				}
				f.writeRC(f.pathLine(f.real) + longDefinition(shell, end, c.size))
				r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: shell})
				if err != nil || !r.Ready {
					t.Fatalf("repair: %+v %v", r.Checks, err)
				}
				if got := providerCheck(t, r, "claude"); got.Status != c.status || !got.OwnDefinition {
					t.Fatalf("claude %+v, want %s with own_definition", got, c.status)
				}
			})
		}
	}
}

func TestIntegrationShimsUncheckedStartRunsFirstNextTime(t *testing.T) {
	t.Run("bash", func(t *testing.T) {
		f := newShimFixture(t, "bash", shimObeySupported)
		repairOK(t, "bash")
		var cancelPhase context.CancelFunc
		var modes []string
		cancelAt := 2
		savedPhase, savedHook := newShimPhase, beforeProbeStart
		t.Cleanup(func() { newShimPhase, beforeProbeStart = savedPhase, savedHook })
		newShimPhase = func(ctx context.Context, _ bool) (context.Context, context.CancelFunc) {
			phase, cancel := context.WithCancel(ctx)
			cancelPhase = cancel
			return phase, cancel
		}
		beforeProbeStart = func(mode string) {
			modes = append(modes, mode)
			if len(modes) == cancelAt {
				cancelPhase()
			}
		}
		first := repairOK(t, "bash")
		if c := providerCheck(t, first, "claude"); !c.TimedOut || !strings.Contains(c.Message, "(checked in non-login terminals only)") {
			t.Fatalf("partial result not qualified: %+v", c)
		}
		if f.state().UncheckedStart != "-lic" {
			t.Fatalf("unchecked start not recorded: %+v", f.state())
		}
		modes, cancelAt = nil, 0
		second := repairOK(t, "bash")
		if len(modes) != 2 || modes[0] != "-lic" {
			t.Fatalf("starts %q: the start left unchecked last time must run first", modes)
		}
		if c := providerCheck(t, second, "claude"); c.TimedOut {
			t.Fatalf("a full run is still tagged: %+v", c)
		}
		if _, err := os.Stat(f.statePath()); err == nil && f.state().UncheckedStart != "" {
			t.Fatalf("unchecked start kept after a full run: %+v", f.state())
		}
	})
}

func TestIntegrationShimsStateFollowsDisk(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			repairOK(t, shell)
			f.appendRC(f.pathLine(f.lateBin("grok")) + shellsetup.ShimBlock(shell, f.shims))
			if _, err := os.Stat(f.statePath()); !os.IsNotExist(err) {
				t.Fatalf("control: the state already exists: %v", err)
			}
			repairOK(t, shell)
			if !slices.Contains(f.state().Written, f.profile) {
				t.Fatalf("a block found on disk was not recorded: %+v", f.state())
			}
			cut, err := shellsetup.MergeMarked(f.readRC(), shellsetup.ShimBegin, shellsetup.ShimEnd, "")
			if err != nil {
				t.Fatal(err)
			}
			f.writeRCOnly(cut)
			repairOK(t, shell)
			if f.readRC() != cut || !slices.Contains(f.state().Declined, f.profile) {
				t.Fatalf("the person's deletion was not honoured: %+v", f.state())
			}
		})
	}
}

func TestIntegrationShimsOldObeyHangingCheckIsTagged(t *testing.T) {
	t.Run("bash", func(t *testing.T) {
		f := newShimFixture(t, "bash", shimObeyOldCheckHangs)
		if _, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: "bash"}); err != nil {
			t.Fatal(err)
		}
		r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: "bash", Check: true})
		if err != nil {
			t.Fatal(err)
		}
		if report, err := json.Marshal(r); err == nil {
			t.Logf("budget-expiry report (bash/old_obey_hangs_on_shims_check): %s", report)
		}
		assertTimeoutsTruthful(t, r, f.shellPath())
		if !timedOut(r, "helper") {
			t.Fatalf("helper compared against a guessed text: %+v", r.Checks)
		}
	})
}
