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
)

// TestIntegrationRealObeyEnsuresAndRemovesShims runs the repair against a real
// Linux obey that has `wrap shims`. The recipe sets FESTIVAL_PROOF_OBEY and
// fails on a skip; a plain test run skips. No shim and no provider is run.
func TestIntegrationRealObeyEnsuresAndRemovesShims(t *testing.T) {
	src := os.Getenv("FESTIVAL_PROOF_OBEY")
	if src == "" {
		t.Skip("set FESTIVAL_PROOF_OBEY to a Linux obey binary with wrap shims")
	}
	binary, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			obey := filepath.Join(f.bin, "obey")
			if err := os.WriteFile(obey, binary, 0o755); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if err != nil || !r.Ready {
				t.Fatalf("repair with the real obey: %+v %v", r, err)
			}
			for _, name := range providerNames {
				info, err := os.Stat(f.shimPath(name))
				if err != nil || info.Mode().Perm()&0o111 == 0 || !hasShimMarker(f.shimPath(name)) {
					t.Fatalf("shim %s: %v", name, err)
				}
			}
			if strings.Contains(string(f.helperBytes()), "obey wrap") {
				t.Fatal("helper holds provider functions")
			}
			if got := f.resolve("claude"); got != f.shimPath("claude") {
				t.Fatalf("claude resolves to %q", got)
			}
			out, err := exec.CommandContext(ctx, obey, "wrap", "shims", "check", "--dir", f.shims, "--obey", obey, "--json").Output()
			var res struct {
				SchemaVersion int  `json:"schema_version"`
				OK            bool `json:"ok"`
			}
			if err != nil || json.Unmarshal(out, &res) != nil || res.SchemaVersion != shimsSchemaVersion || !res.OK {
				t.Fatalf("real obey check: %q %v", out, err)
			}
			d, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell, Disable: true})
			if err != nil || !d.Disabled {
				t.Fatalf("disable: %+v %v", d, err)
			}
			f.assertNoShims()
		})
	}
}
