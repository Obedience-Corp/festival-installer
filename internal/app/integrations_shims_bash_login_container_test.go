//go:build container_fs

package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Obedience-Corp/festival-installer/internal/shellsetup"
)

func appendTo(t *testing.T, path, text string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	if _, err := file.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

// TestIntegrationShimsBashLoginAndNonLogin covers where a later PATH line can
// sit for bash: a login start reads .bash_profile (or .profile), a non-login
// terminal reads only .bashrc. The repair probes both.
func TestIntegrationShimsBashLoginAndNonLogin(t *testing.T) {
	type setup struct {
		label    string
		login    func(f *shimFixture) string
		shadowIn []string
	}
	cases := []setup{
		{"neither", nil, nil},
		{"login_only", nil, []string{"login"}},
		{"non_login_only", nil, []string{"rc"}},
		{"both", nil, []string{"login", "rc"}},
		{"bash_profile_does_not_source_bashrc", func(f *shimFixture) string {
			path := filepath.Join(f.home, ".bash_profile")
			f.write(path, "# my login file\n")
			return path
		}, []string{"rc"}},
		{"dot_profile_only", func(f *shimFixture) string {
			if err := os.Remove(filepath.Join(f.home, ".bash_profile")); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(f.home, ".profile")
			f.write(path, "if [ -n \"$BASH_VERSION\" ]; then . \"$HOME/.bashrc\"; fi\n")
			return path
		}, []string{"rc"}},
	}
	for _, c := range cases {
		t.Run(c.label, func(t *testing.T) {
			f := newShimFixture(t, "bash", shimObeySupported)
			login := filepath.Join(f.home, ".bash_profile")
			if c.login != nil {
				login = c.login(f)
			}
			repairOK(t, "bash")
			late := f.lateBin("grok")
			for _, where := range c.shadowIn {
				path := f.profile
				if where == "login" {
					path = login
				}
				appendTo(t, path, f.pathLine(late))
			}
			wantShadow := len(c.shadowIn) > 0
			if got := f.resolve("grok") != f.shimPath("grok") || f.resolveLogin("grok") != f.shimPath("grok"); got != wantShadow {
				t.Fatalf("control: shadowed=%v, want %v (non-login %q, login %q)", got, wantShadow, f.resolve("grok"), f.resolveLogin("grok"))
			}
			r := repairOK(t, "bash")
			want := providerReady
			if wantShadow {
				want = providerReordered
			}
			if c := providerCheck(t, r, "grok"); c.Status != want || wantShadow && c.Shadow != late {
				t.Fatalf("grok %+v, want %s", c, want)
			}
			for _, resolved := range []string{f.resolve("grok"), f.resolveLogin("grok")} {
				if resolved != f.shimPath("grok") {
					t.Fatalf("after the repair grok resolves to %q", resolved)
				}
			}
			for _, path := range []string{f.profile, login} {
				text := f.read(path)
				if wantShadow != strings.HasSuffix(text, shellsetup.ShimBlock("bash", f.shims)) {
					t.Fatalf("%s: shim block last = %v, want %v", path, !wantShadow, wantShadow)
				}
			}
			if c.label == "dot_profile_only" {
				sh, err := exec.LookPath("sh")
				if err != nil {
					t.Fatal(err)
				}
				out, err := shellsetup.Run(context.Background(), sh, "-l", "-c", "echo sh-ok")
				if err != nil || strings.TrimSpace(out) != "sh-ok" {
					t.Fatalf("a POSIX sh login reading .profile failed: %q %v", out, err)
				}
			}
		})
	}
}
