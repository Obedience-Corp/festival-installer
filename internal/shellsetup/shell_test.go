package shellsetup

import (
	"strings"
	"testing"
)

func TestHeaderWithShimsOrdersShimDirectoryLast(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		text := HeaderWithShims(shell, []string{"/t/camp", "/t/obey"}, "/home/u/shims dir")
		last := strings.LastIndex(text, "/home/u/shims dir")
		if last < strings.LastIndex(text, "FESTIVAL_APP_TOOL_BIN") || last < strings.LastIndex(text, "/t") {
			t.Fatalf("%s: shim directory is not the last PATH prepend:\n%s", shell, text)
		}
		if strings.Contains(text, "obey wrap") {
			t.Fatalf("%s: header carries provider functions", shell)
		}
	}
	if text := HeaderWithShims("pwsh", nil, "/x"); strings.Contains(text, "/x") {
		t.Fatalf("powershell header must not carry a shim directory:\n%s", text)
	}
	if HeaderWithShims("zsh", []string{"/t/camp"}, "") != Header("zsh", []string{"/t/camp"}) {
		t.Fatal("Header and HeaderWithShims(..., \"\") differ")
	}
}
