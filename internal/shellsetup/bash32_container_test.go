//go:build container_fs

package shellsetup

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestBashVersionIs32 shows the bash subtests of the bash32 lane ran under
// bash 3.2.57: the shell on PATH and /usr/bin/bash, which the app fixture uses.
func TestBashVersionIs32(t *testing.T) {
	want := os.Getenv("FESTIVAL_EXPECT_BASH")
	if want == "" {
		t.Skip("set FESTIVAL_EXPECT_BASH in the bash32 lane")
	}
	path, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	for _, bash := range []string{path, "/usr/bin/bash", "/bin/bash"} {
		out, err := exec.Command(bash, "--version").Output()
		first, _, _ := strings.Cut(string(out), "\n")
		if err != nil || !strings.Contains(first, "version "+want) {
			t.Fatalf("%s --version: %q %v", bash, first, err)
		}
	}
}
