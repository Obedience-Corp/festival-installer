//go:build container_fs

package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Obedience-Corp/festival-installer/internal/app"
	"github.com/Obedience-Corp/festival-installer/internal/shellsetup"
)

const shimObeyStub = `#!/bin/sh
case "$*" in
'wrap shims ensure '*)
	mkdir -p "$5"
	for n in claude codex grok; do printf '#!/bin/sh\n# obey-wrap-shim v1\n# obey=%s\nexit 0\n' "$7" > "$5/$n"; chmod 755 "$5/$n"; done
	touch "$5/.obey-wrap-stamp"; if [ "$7" -nt "$5/.obey-wrap-stamp" ]; then touch -r "$7" "$5/.obey-wrap-stamp"; fi
	echo '{"schema_version":1,"ok":true}'
	;;
'wrap shims check '*)
	if [ -f "$5/.obey-wrap-stamp" ] && ! [ "$7" -nt "$5/.obey-wrap-stamp" ]; then sc=true; else sc=false; fi
	if [ $sc = true ]; then echo '{"schema_version":1,"ok":true,"stamp_current":true}'; else echo '{"schema_version":1,"ok":false,"stamp_current":false}'; exit 1; fi
	;;
'wrap shims remove '*)
	rm -f "$5/claude" "$5/codex" "$5/grok"
	if [ -f "$5/.obey-wrap-stamp" ] && [ "$(ls -A "$5")" = ".obey-wrap-stamp" ]; then rm -f "$5/.obey-wrap-stamp"; rmdir "$5"; fi
	echo '{"schema_version":1,"ok":true}'
	;;
'wrap shell-init '*)
	cat <<'HELPERS'
__SHELLINIT__
HELPERS
	;;
'bridge uninstall all --scope user'|'service uninstall') exit 0 ;;
esac
`

const oldObeyStub = `#!/bin/sh
case "$*" in
'wrap shims '*) exit 1 ;;
'wrap shell-init '*)
	cat <<'HELPERS'
__SHELLINIT__
HELPERS
	;;
esac
`

func shimStubScript(template string) string {
	var fns []string
	for _, p := range []string{"grok", "claude", "codex"} {
		fns = append(fns, "if ! typeset -f "+p+" >/dev/null 2>&1 && ! alias "+p+" >/dev/null 2>&1; then\nfunction "+p+" { command obey wrap "+p+" \"$@\"; }\nfi")
	}
	return strings.Replace(template, "__SHELLINIT__", strings.Join(fns, "\n"), 1)
}

func writeExecutable(t *testing.T, path, body string) {
	t.Helper()
	writeFile(t, path, body)
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func startupFilesWith(t *testing.T, home, marker string) []string {
	t.Helper()
	var hits []string
	for _, name := range []string{".bashrc", ".bash_profile", ".bash_login", ".profile", ".zshrc", ".config/fish/config.fish"} {
		if data, err := os.ReadFile(filepath.Join(home, name)); err == nil && strings.Contains(string(data), marker) {
			hits = append(hits, name)
		}
	}
	return hits
}

func TestUninstallObeyRemovesProviderShims(t *testing.T) {
	for _, mode := range []string{"obey removed", "another obey remains on PATH", "that obey cannot write shims"} {
		t.Run(mode, func(t *testing.T) {
			f := obeyServiceFixture(t, "0.2.0")
			t.Setenv("SHELL", "bash")
			if _, stderr, err := runInstaller(t, "install", "obey", "--allow-unverified", "--json"); err != nil {
				t.Fatalf("install: %v %s", err, stderr)
			}
			home := os.Getenv("HOME")
			bin := filepath.Join(f.home, "bin")
			shims := filepath.Join(f.home, "shims")
			writeExecutable(t, filepath.Join(bin, "obey"), shimStubScript(shimObeyStub))
			writeExecutable(t, filepath.Join(bin, "camp"), "#!/bin/sh\ncase \"$*\" in\n'shell-init bash') echo 'cgo() { :; }' ;;\n*) echo 'camp version 9.0.0' ;;\nesac\n")
			late := filepath.Join(t.TempDir(), "late")
			writeExecutable(t, filepath.Join(late, "grok"), "#!/bin/sh\nexit 0\n")
			ctx := context.Background()
			if _, err := app.ReconcileIntegrations(ctx, app.IntegrationOptions{Shell: "bash"}); err != nil {
				t.Fatal(err)
			}
			rc := filepath.Join(home, ".bashrc")
			file, err := os.OpenFile(rc, os.O_APPEND|os.O_WRONLY, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := file.WriteString("export PATH=" + shellsetup.Quote("bash", late) + ":$PATH\n"); err != nil {
				t.Fatal(err)
			}
			_ = file.Close()
			login := filepath.Join(home, ".bash_profile")
			rcBefore, _ := os.ReadFile(rc)
			loginBefore, _ := os.ReadFile(login)
			if _, err := app.ReconcileIntegrations(ctx, app.IntegrationOptions{Shell: "bash"}); err != nil {
				t.Fatal(err)
			}
			if data, _ := os.ReadFile(rc); !strings.Contains(string(data), shellsetup.ShimBegin) {
				t.Fatalf("control: no shim block was written:\n%s", data)
			}
			if _, err := os.Stat(filepath.Join(shims, "claude")); err != nil {
				t.Fatalf("control: no shims were written: %v", err)
			}
			second := filepath.Join(t.TempDir(), "other obey")
			if mode != "obey removed" {
				body := shimObeyStub
				if mode == "that obey cannot write shims" {
					body = oldObeyStub
				}
				writeExecutable(t, filepath.Join(second, "obey"), shimStubScript(body))
				t.Setenv("PATH", second+string(os.PathListSeparator)+os.Getenv("PATH"))
			}
			if _, stderr, err := runInstaller(t, "uninstall", "obey", "--json"); err != nil {
				t.Fatalf("uninstall: %v %s", err, stderr)
			}
			if _, err := os.Stat(filepath.Join(bin, "obey")); !os.IsNotExist(err) {
				t.Fatalf("obey remains: %v", err)
			}
			if data, _ := os.ReadFile(rc); !strings.Contains(string(data), shellsetup.Begin) {
				t.Fatal("main block removed while camp remains")
			}
			if mode == "another obey remains on PATH" {
				data, err := os.ReadFile(filepath.Join(shims, "claude"))
				if err != nil || !strings.Contains(string(data), "# obey="+filepath.Join(second, "obey")+"\n") {
					t.Fatalf("shims were not rewritten for the remaining obey: %q %v", data, err)
				}
				return
			}
			if _, err := os.Stat(shims); !os.IsNotExist(err) {
				t.Fatalf("shim directory remains: %v", err)
			}
			if hits := startupFilesWith(t, home, shellsetup.ShimBegin); len(hits) != 0 {
				t.Fatalf("shim block remains in %v", hits)
			}
			for path, want := range map[string][]byte{rc: rcBefore, login: loginBefore} {
				if got, _ := os.ReadFile(path); string(got) != string(want) {
					t.Fatalf("%s after uninstall is not its bytes before the shim block:\n%q\nwant\n%q", path, got, want)
				}
			}
			if mode == "that obey cannot write shims" {
				helper, err := os.ReadFile(filepath.Join(f.home, "shell", "festival.bash"))
				if err != nil || !strings.Contains(string(helper), "command obey wrap claude") {
					t.Fatalf("helper lacks the function fallback: %s %v", helper, err)
				}
			}
		})
	}
}
