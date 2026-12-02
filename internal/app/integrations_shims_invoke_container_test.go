//go:build container_fs

package app

import (
	"context"
	"strings"
	"testing"
)

// TestIntegrationShimsOwnDefinitionCommandPosition runs each definition in the
// real shell and reads it back through the probe: only a command that runs the
// bare name with the terminal on all three streams is wrapped_custom. A name
// that is only mentioned is unclassified, which keeps the report ready.
func TestIntegrationShimsOwnDefinitionCommandPosition(t *testing.T) {
	cases := []struct {
		label  string
		posix  string
		fish   string
		status string
	}{
		{"mention_alias", "alias claude='echo claude is disabled'\n", "alias claude='echo claude is disabled'\n", providerUnclassified},
		{"mention_function", "claude() { echo \"claude not installed\"; }\n", "function claude\n    echo \"claude not installed\"\nend\n", providerUnclassified},
		{"argument", "alias claude='open -a claude'\n", "function claude\n    open -a claude $argv\nend\n", providerUnclassified},
		{"pipeline", "claude() { command claude \"$@\" | tee /dev/null; }\n", "function claude\n    command claude $argv | tee /dev/null\nend\n", providerUnclassified},
		{"two_lines", "claude() {\n  # start it\n  echo \"starting claude\"\n  command claude \"$@\"\n}\n", "function claude\n    # start it\n    echo \"starting claude\"\n    command claude $argv\nend\n", providerWrapped},
		{"assignment", "alias claude='FOO=1 claude'\n", "function claude\n    FOO=1 claude $argv\nend\n", providerWrapped},
	}
	for _, shell := range []string{"bash", "zsh", "fish"} {
		for _, c := range cases {
			t.Run(shell+"/"+c.label, func(t *testing.T) {
				f := newShimFixture(t, shell, shimObeySupported)
				def := c.posix
				if shell == "fish" {
					def = c.fish
				}
				f.writeRC(f.pathLine(f.real) + def)
				r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: shell})
				if err != nil || !r.Ready {
					t.Fatalf("apply: %+v %v", r, err)
				}
				got := providerCheck(t, r, "claude")
				if got.Status != c.status || !got.OwnDefinition {
					t.Fatalf("claude %+v, want %s with own_definition", got, c.status)
				}
				if c.status == providerUnclassified && !strings.Contains(got.Message, "names claude, but not as a command Festival recognises") {
					t.Fatalf("message %q", got.Message)
				}
				for _, other := range []string{"codex", "grok"} {
					if o := providerCheck(t, r, other); o.Status != providerReady {
						t.Fatalf("%s %+v", other, o)
					}
				}
			})
		}
	}
}
