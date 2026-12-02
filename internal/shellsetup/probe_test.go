package shellsetup

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestParseProbeIgnoresLookAlikes(t *testing.T) {
	nonce := "abc123"
	p := probeTokenPrefix + nonce + "_"
	out := strings.Join([]string{
		"startup noise",
		probeTokenPrefix + "forged_FIRST:claude:/evil/claude",
		probeTokenPrefix + "forged_SEARCH:/evil",
		p + "KIND:claude:claude: function\r",
		p + "FIRST:claude:/home/u/shims/claude\r",
		p + "FIRST:claude:/second/claude",
		p + "DEF:claude:claude () { command claude \"$@\" }",
		p + "KIND:codex:file",
		p + "FIRST:codex:relative/codex",
		p + "FIRST:grok:/home/u/with\ttab/grok",
		p + "FIRST:unknownname:/x/unknownname",
		p + "SEARCH:/home/u/shims:relative:/usr/bin::/bin",
		p + "SEARCH:/second",
		"FESTIVAL_INTEGRATION_READY\r",
	}, "\n")
	got := ParseProbe(out, nonce)
	if !got.Ready {
		t.Fatal("ready line not seen")
	}
	if c := got.Providers["claude"]; c.Kind != "function" || c.First != "/home/u/shims/claude" || c.Definition != "claude () { command claude \"$@\" }" {
		t.Fatalf("claude %+v", c)
	}
	if c := got.Providers["codex"]; c.Kind != "" || c.First != "" {
		t.Fatalf("codex %+v", c)
	}
	if c := got.Providers["grok"]; c.First != "" {
		t.Fatalf("grok with a tab: %+v", c)
	}
	if !reflect.DeepEqual(got.SearchDirs, []string{"/home/u/shims", "/usr/bin", "/bin"}) {
		t.Fatalf("search dirs %q", got.SearchDirs)
	}
	for name, v := range got.Providers {
		if strings.Contains(v.First, "evil") {
			t.Fatalf("forged line read for %s", name)
		}
	}
	if ParseProbe("FESTIVAL_INTEGRATION_READYx\n", nonce).Ready {
		t.Fatal("ready accepted as a prefix")
	}
}

func TestPrintProbeShimsScript(t *testing.T) {
	shell := os.Getenv("FESTIVAL_PROBE_PRINT_SHELL")
	if shell == "" {
		t.Skip("set FESTIVAL_PROBE_PRINT_SHELL to print the probe script")
	}
	fmt.Print(ProbeShims(shell, []string{"cgo", "fgo"}, ProviderNames, os.Getenv("FESTIVAL_PROBE_PRINT_NONCE")))
}

func TestPrintShimBlock(t *testing.T) {
	shell := os.Getenv("FESTIVAL_BLOCK_PRINT_SHELL")
	if shell == "" {
		t.Skip("set FESTIVAL_BLOCK_PRINT_SHELL to print the shim block")
	}
	fmt.Print(ShimBlock(shell, os.Getenv("FESTIVAL_BLOCK_PRINT_DIR")))
}

func TestParseProbeMarksTruncatedDefinition(t *testing.T) {
	p := probeTokenPrefix + "n_"
	long := strings.Repeat("x", DefinitionLimit+1)
	got := ParseProbe(p+"DEF:claude:"+long+"\n"+p+"DEF:codex:"+strings.Repeat("y", DefinitionLimit)+"\nFESTIVAL_INTEGRATION_READY\n", "n")
	if c := got.Providers["claude"]; !c.Truncated || len(c.Definition) != DefinitionLimit {
		t.Fatalf("claude truncated=%v len=%d", c.Truncated, len(c.Definition))
	}
	if c := got.Providers["codex"]; c.Truncated || len(c.Definition) != DefinitionLimit {
		t.Fatalf("codex truncated=%v len=%d", c.Truncated, len(c.Definition))
	}
}

func TestParseProbeRestoresDefinitionLineBreaks(t *testing.T) {
	p := probeTokenPrefix + "n_"
	got := ParseProbe(p+"DEF:claude:claude () {"+DefinitionLineBreak+"\techo hi"+DefinitionLineBreak+"\tcommand claude \"$@\""+DefinitionLineBreak+"}\nFESTIVAL_INTEGRATION_READY\n", "n")
	if c := got.Providers["claude"]; c.Definition != "claude () {\n\techo hi\n\tcommand claude \"$@\"\n}" {
		t.Fatalf("definition %q", c.Definition)
	}
}
