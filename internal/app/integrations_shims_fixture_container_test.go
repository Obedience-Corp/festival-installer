//go:build container_fs

package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/festival-installer/internal/shellsetup"
	"github.com/Obedience-Corp/festival-installer/internal/state"
	"github.com/Obedience-Corp/festival-installer/internal/state/receipts"
)

type shimObeyMode int

const (
	shimObeySupported shimObeyMode = iota
	shimObeyOldExit1
	shimObeyOldExit0NonJSON
	shimObeyEnsureFails
	shimObeyFutureSchema
	shimObeyShellInitFails
	shimObeyCheckHangs
	shimObeyOldCheckHangs
	shimObeyRefuses
)

type shimFixture struct {
	t       *testing.T
	shell   string
	home    string
	managed string
	bin     string
	real    string
	shims   string
	log     string
	ran     string
	hooks   string
	profile string
	// ensureError, when set, makes the fake's ensure fail every shim with it.
	ensureError string
}

func newShimFixture(t *testing.T, shell string, mode shimObeyMode) *shimFixture {
	t.Helper()
	// A double quote and a space: obey's shims carry both (an apostrophe is
	// refused, see TestIntegrationShimsUnsupportedPath).
	return newShimFixtureAt(t, shell, mode, "installer with \" quotes")
}

func newShimFixtureAt(t *testing.T, shell string, mode shimObeyMode, managedName string) *shimFixture {
	t.Helper()
	home, managed := integrationFixtureAt(t, shell, managedName)
	profile, err := ShellRCFile(shell)
	if err != nil {
		t.Fatal(err)
	}
	f := &shimFixture{
		t: t, shell: shell, home: home, managed: managed,
		bin: filepath.Join(managed, "bin"), real: filepath.Join(home, "real-bin"),
		shims: filepath.Join(managed, "shims"), log: filepath.Join(home, "obey.log"),
		ran: filepath.Join(home, "provider-ran"), hooks: filepath.Join(home, "hooks-current"),
		profile: profile,
	}
	if err := os.Rename(filepath.Join(f.bin, "obey"), filepath.Join(f.bin, "obey.base")); err != nil {
		t.Fatal(err)
	}
	f.setObey(mode)
	if err := os.MkdirAll(f.real, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range providerNames {
		f.provider(f.real, name)
	}
	t.Cleanup(func() {
		if _, err := os.Stat(f.ran); err == nil {
			t.Errorf("a provider executable ran during setup: %s", f.ran)
		}
	})
	f.writeRC(f.pathLine(f.real))
	return f
}

func (f *shimFixture) provider(dir, name string) {
	f.t.Helper()
	body := "#!/bin/sh\nprintf '%s\\n' \"$0\" >> " + shellsetup.Quote("sh", f.ran) + "\n"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o700); err != nil {
		f.t.Fatal(err)
	}
}

func (f *shimFixture) pathLine(dir string) string {
	if f.shell == "fish" {
		return "set -gx PATH " + shellsetup.Quote("fish", dir) + " $PATH\n"
	}
	return "export PATH=" + shellsetup.Quote(f.shell, dir) + ":$PATH\n"
}

func (f *shimFixture) writeRC(text string) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(f.profile), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(f.profile, []byte(text), 0o600); err != nil {
		f.t.Fatal(err)
	}
	if f.shell == "bash" {
		login := filepath.Join(filepath.Dir(f.profile), ".bash_profile")
		if err := os.WriteFile(login, []byte(". \"$HOME/.bashrc\"\n"), 0o600); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *shimFixture) readRC() string {
	f.t.Helper()
	data, err := os.ReadFile(f.profile)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func (f *shimFixture) obeyCalls() []string {
	data, _ := os.ReadFile(f.log)
	var calls []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line != "" {
			calls = append(calls, line)
		}
	}
	return calls
}

func (f *shimFixture) callsMatching(prefix string) []string {
	var out []string
	for _, c := range f.obeyCalls() {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

func (f *shimFixture) resolve(name string) string {
	f.t.Helper()
	cmd := map[string]string{
		"zsh":  "whence -p " + name,
		"bash": "type -P " + name,
		"fish": "command -s " + name,
	}[f.shell]
	path, err := exec.LookPath(f.shell)
	if err != nil {
		f.t.Fatal(err)
	}
	out, _ := shellsetup.RunProbe(context.Background(), path, "-ic", cmd)
	return strings.TrimSpace(out)
}

func (f *shimFixture) ownObey() {
	f.t.Helper()
	ctx := context.Background()
	db, err := state.OpenDB(ctx, f.managed)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = db.Close(ctx) }()
	rec := receipts.Receipt{PackageID: ObeyPackageID, Version: "9.0.0", Channel: "stable", Source: state.OfficialSeedKey, InstalledAt: time.Now()}
	if err := receipts.Write(ctx, db.Raw(), rec); err != nil {
		f.t.Fatal(err)
	}
}

const shimObeyScript = `#!/bin/sh
printf '%s\n' "$*" >> __LOG__
shims=__SHIMS__
case "$*" in
'wrap shims ensure '*)
__ENSURE__
;;
'wrap shims check '*)
__CHECK__
;;
'wrap shims remove '*)
	rm -f "$5/claude" "$5/codex" "$5/grok"
	if [ -f "$5/.obey-wrap-stamp" ] && [ "$(ls -A "$5")" = ".obey-wrap-stamp" ]; then rm -f "$5/.obey-wrap-stamp"; rmdir "$5"; fi
	echo '{"schema_version":__SCHEMA__,"ok":true}'
;;
__EXTRA__
*) exec "$(dirname "$0")/obey.base" "$@" ;;
esac
`

func (f *shimFixture) setObey(mode shimObeyMode) {
	f.t.Helper()
	ensure := "\tmkdir -p \"$5\"\n\tfor n in claude codex grok; do printf '#!/bin/sh\\n# obey-wrap-shim v1\\n# obey=%s\\nexit 0\\n' \"$7\" > \"$5/$n\"; chmod 755 \"$5/$n\"; done\n\ttouch \"$5/.obey-wrap-stamp\"; if [ \"$7\" -nt \"$5/.obey-wrap-stamp\" ]; then touch -r \"$7\" \"$5/.obey-wrap-stamp\"; fi\n\techo '{\"schema_version\":__SCHEMA__,\"ok\":true}'"
	check := "\tif [ -f \"$5/.obey-wrap-stamp\" ] && ! [ \"$7\" -nt \"$5/.obey-wrap-stamp\" ]; then sc=true; else sc=false; fi\n\tif [ -x \"$5/claude\" ] && [ $sc = true ]; then echo '{\"schema_version\":__SCHEMA__,\"ok\":true,\"stamp_current\":true}'; else echo \"{\\\"schema_version\\\":__SCHEMA__,\\\"ok\\\":false,\\\"stamp_current\\\":$sc}\"; exit 1; fi"
	schema := fmt.Sprint(shimsSchemaVersion)
	extra := ""
	switch mode {
	case shimObeyOldExit1:
		ensure, check = "\texit 1", "\texit 1"
	case shimObeyOldExit0NonJSON:
		ensure, check = "\techo 'obey version 9.0.0'", "\techo 'obey version 9.0.0'"
	case shimObeyEnsureFails:
		ensure = "\techo '{\"schema_version\":__SCHEMA__,\"ok\":false}'\n\texit 1"
	case shimObeyFutureSchema:
		schema = fmt.Sprint(shimsSchemaVersion + 1)
	case shimObeyShellInitFails:
		ensure, check = "\texit 1", "\texit 1"
		extra = "'wrap shell-init '*) exit 1 ;;"
	case shimObeyCheckHangs:
		check = "\tsleep 60"
	case shimObeyRefuses:
		f.ensureError = "obey path must be an absolute path without quotes, newlines, or (for a directory) colons"
	}
	if f.ensureError != "" {
		ensure = "\techo '{\"schema_version\":__SCHEMA__,\"command\":\"ensure\",\"ok\":false,\"shims\":[{\"name\":\"claude\",\"status\":\"error\",\"message\":\"" + f.ensureError + "\"},{\"name\":\"codex\",\"status\":\"error\",\"message\":\"" + f.ensureError + "\"},{\"name\":\"grok\",\"status\":\"error\",\"message\":\"" + f.ensureError + "\"}]}'\n\texit 1"
	}
	switch mode {
	case shimObeyOldCheckHangs:
		ensure, check = "\texit 1", "\tsleep 60"
	}
	script := strings.NewReplacer("__ENSURE__", ensure, "__CHECK__", check, "__EXTRA__", extra).Replace(shimObeyScript)
	script = strings.NewReplacer(
		"__SCHEMA__", schema,
		"__LOG__", shellsetup.Quote("sh", f.log),
		"__SHIMS__", shellsetup.Quote("sh", f.shims),
	).Replace(script)
	if err := os.WriteFile(filepath.Join(f.bin, "obey"), []byte(script), 0o700); err != nil {
		f.t.Fatal(err)
	}
}
