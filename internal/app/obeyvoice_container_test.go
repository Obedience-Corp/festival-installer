//go:build container_fs && !windows

package app

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Obedience-Corp/festival-installer/internal/source"
)

type obeyVoiceFixture struct {
	t        *testing.T
	catalog  string
	server   *httptest.Server
	archives map[string][]byte
	releases []any
	bin      string
}

// The fixture program needs its library beside it, like the real one.
const obeyVoiceFixtureProgram = `#!/bin/sh
here=$(dirname "$0")
[ -f "$here/lib/libspeech.so" ] || { echo "libspeech.so not found" >&2; exit 127; }
echo "obey-voice version v%s"
`

func obeyVoiceArchive(t *testing.T, version string, extra map[string]string) []byte {
	t.Helper()
	files := map[string]string{
		"obey-voice":              fmt.Sprintf(obeyVoiceFixtureProgram, version),
		"lib/libspeech.so":        "speech " + version,
		"LICENSE":                 "license",
		"licenses/speech-LICENSE": "speech license",
		"manifest.json":           "{}",
	}
	for name, body := range extra {
		if body == "" {
			delete(files, name)
			continue
		}
		files[name] = body
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		mode := int64(0o644)
		if name == "obey-voice" {
			mode = 0o755
		}
		if err := tw.WriteHeader(&tar.Header{Name: "obey-voice-fixture/" + name, Mode: mode, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func newObeyVoiceFixture(t *testing.T) *obeyVoiceFixture {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("FESTIVAL_HOME", filepath.Join(home, "installer"))
	t.Setenv("OBEY_INSTALLER_HOME", "")
	f := &obeyVoiceFixture{t: t, catalog: t.TempDir(), archives: map[string][]byte{}, bin: filepath.Join(home, "installer", "bin")}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, ok := f.archives[strings.Trim(r.URL.Path, "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(f.server.Close)
	browseSeedGit(t, f.catalog, "init", "-b", "main")
	return f
}

func (f *obeyVoiceFixture) publish(version, goos string, archive []byte) {
	f.t.Helper()
	name := "obey-voice-" + version + ".tar.gz"
	f.archives[name] = archive
	sum := sha256.Sum256(archive)
	f.releases = append(f.releases, map[string]any{
		"version": version, "channel": "stable", "published_at": "2026-12-23T00:00:00Z",
		"compatibility": map[string]any{"os": []string{goos}, "arch": []string{runtime.GOARCH}},
		"dependencies":  []any{},
		"artifacts": []any{map[string]any{"kind": "tar.gz", "os": goos, "arch": runtime.GOARCH,
			"url": f.server.URL + "/" + name, "filename": name, "sha256": hex.EncodeToString(sum[:])}},
		"install": map[string]any{"entries": []any{map[string]any{"kind": "binary", "source": "obey-voice", "executable_name": "obey-voice"}}},
	})
	manifest := map[string]any{"schema_version": 1, "id": ObeyVoicePackageID, "class": "product", "display_name": "Obey Voice",
		"summary": "Voice and text agent.", "releases": f.releases}
	const manifestPath = "packages/obedience-corp/obey-voice/obey-package.json"
	market := map[string]any{"id": "fixture/voice", "name": "Voice fixture", "schema_version": "1", "namespace": "obedience-corp",
		"packages": []any{map[string]any{"id": ObeyVoicePackageID, "class": "product", "display_name": "Obey Voice",
			"channels": []string{"stable"}, "manifest_path": manifestPath}}}
	for path, doc := range map[string]any{manifestPath: manifest, "obey-marketplace.json": market} {
		raw, err := json.Marshal(doc)
		if err != nil {
			f.t.Fatal(err)
		}
		full := filepath.Join(f.catalog, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(full, raw, 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
	browseSeedGit(f.t, f.catalog, "add", ".")
	browseSeedGit(f.t, f.catalog, "commit", "-m", version)
}

func (f *obeyVoiceFixture) register() {
	f.t.Helper()
	if _, err := source.AddMarketplace(f.t.Context(), f.catalog, "voice-fixture", f.verify()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *obeyVoiceFixture) verify() source.VerifyOptions {
	return source.VerifyOptions{AllowUnverified: true}
}

func (f *obeyVoiceFixture) install(force bool) (InstallResult, error) {
	return InstallTarget(f.t.Context(), "obey-voice", InstallOptions{Source: "voice-fixture", Verify: f.verify(), NoIntegrations: true, Force: force})
}

func (f *obeyVoiceFixture) update() (UpdateResult, error) {
	res, _, err := UpdateInstalled(f.t.Context(), ObeyVoicePackageID, UpdateOptions{Verify: f.verify()})
	return res, err
}

// tree is every file below the managed bin directory.
func (f *obeyVoiceFixture) tree() []string {
	f.t.Helper()
	var files []string
	err := filepath.WalkDir(f.bin, func(path string, entry os.DirEntry, err error) error {
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if path != f.bin {
			rel, _ := filepath.Rel(f.bin, path)
			if !entry.IsDir() {
				files = append(files, rel)
			}
		}
		return nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
	slices.Sort(files)
	return files
}

func (f *obeyVoiceFixture) wantTree(want ...string) {
	f.t.Helper()
	if got := f.tree(); !slices.Equal(got, want) {
		f.t.Fatalf("managed files = %v\nwant %v", got, want)
	}
}

var obeyVoiceInstalled = []string{"lib/libspeech.so", "libexec/obey-voice/LICENSE", "libexec/obey-voice/licenses/speech-LICENSE",
	"libexec/obey-voice/manifest.json", "obey-voice"}

func TestObeyVoiceLifecycle(t *testing.T) {
	f := newObeyVoiceFixture(t)
	f.publish("1.0.0", runtime.GOOS, obeyVoiceArchive(t, "1.0.0", map[string]string{"lib/libretired.so": "old"}))
	f.register()

	res, err := f.install(false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Version != "1.0.0" || len(res.Files) != 6 {
		t.Fatalf("install = %+v", res)
	}
	if got, err := f.update(); err != nil || got.Action != "current" {
		t.Fatalf("update with nothing new = %+v, %v", got, err)
	}

	// The next release drops a library and does not start: nothing may change.
	before := f.tree()
	f.publish("1.1.0", runtime.GOOS, obeyVoiceArchive(t, "1.1.0", map[string]string{"lib/libspeech.so": ""}))
	_, err = f.update()
	wantCode(t, err, "E_PRODUCT_START")
	if !slices.Equal(before, f.tree()) {
		t.Fatalf("a failed update changed files: %v", f.tree())
	}

	f.publish("1.2.0", runtime.GOOS, obeyVoiceArchive(t, "1.2.0", nil))
	got, err := f.update()
	if err != nil || got.Action != "upgraded" || got.From != "1.0.0" || got.Version != "1.2.0" {
		t.Fatalf("update = %+v, %v", got, err)
	}
	f.wantTree(obeyVoiceInstalled...)

	if err := os.Remove(filepath.Join(f.bin, "lib", "libspeech.so")); err != nil {
		t.Fatal(err)
	}
	if got, err := f.update(); err != nil || got.Action != "repaired" {
		t.Fatalf("repair = %+v, %v", got, err)
	}
	f.wantTree(obeyVoiceInstalled...)

	keep := filepath.Join(f.bin, "lib", "someone-elses.so")
	if err := os.WriteFile(keep, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := UninstallTarget(t.Context(), "obey-voice"); err != nil {
		t.Fatal(err)
	}
	f.wantTree("lib/someone-elses.so")
	if _, err := os.Stat(filepath.Join(f.bin, "libexec")); !os.IsNotExist(err) {
		t.Fatalf("empty libexec left behind: %v", err)
	}
}

func TestObeyVoiceInstallRefusals(t *testing.T) {
	t.Run("another installer owns it", func(t *testing.T) {
		f := newObeyVoiceFixture(t)
		f.publish("1.0.0", runtime.GOOS, obeyVoiceArchive(t, "1.0.0", nil))
		f.register()
		other := t.TempDir()
		if err := os.WriteFile(filepath.Join(other, "obey-voice"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", other+string(os.PathListSeparator)+os.Getenv("PATH"))
		_, err := f.install(false)
		wantCode(t, err, "E_INSTALL_PACKAGE_CHANNEL")
		f.wantTree()
		if res, _, err := UpdateObeyVoice(t.Context(), UpdateOptions{Verify: f.verify()}); err != nil || res.Action != "unmanaged" {
			t.Fatalf("update = %+v, %v", res, err)
		}
		if _, err := f.install(true); err != nil {
			t.Fatal(err)
		}
		f.wantTree(obeyVoiceInstalled...)
	})
	t.Run("a file already sits at a destination", func(t *testing.T) {
		f := newObeyVoiceFixture(t)
		f.publish("1.0.0", runtime.GOOS, obeyVoiceArchive(t, "1.0.0", nil))
		f.register()
		if err := os.MkdirAll(filepath.Join(f.bin, "lib"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.bin, "lib", "libspeech.so"), []byte("mine"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := f.install(false)
		wantCode(t, err, "E_PLUGIN_FOREIGN")
		f.wantTree("lib/libspeech.so")
	})
	t.Run("no build for this system", func(t *testing.T) {
		f := newObeyVoiceFixture(t)
		f.publish("1.0.0", "windows", obeyVoiceArchive(t, "1.0.0", nil))
		f.register()
		_, err := f.install(false)
		wantCode(t, err, "E_NO_ARTIFACT_FOR_PLATFORM")
		if !strings.Contains(err.Error(), "Obey Voice is not published for") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("the archive is another version", func(t *testing.T) {
		f := newObeyVoiceFixture(t)
		f.publish("1.0.0", runtime.GOOS, obeyVoiceArchive(t, "0.9.0", nil))
		f.register()
		_, err := f.install(false)
		wantCode(t, err, "E_PRODUCT_VERSION")
		f.wantTree()
	})
}

// fakeBrew keeps Homebrew's layout: bin/obey-voice links into Cellar/obey-voice.
const fakeBrew = `#!/bin/sh
prefix=$(dirname "$(dirname "$0")")
echo "$*" >> "$prefix/calls"
place() {
	keg="$prefix/Cellar/obey-voice/$1"
	mkdir -p "$keg"
	printf '#!/bin/sh\necho "obey-voice version v%s"\n' "$1" > "$keg/obey-voice"
	chmod +x "$keg/obey-voice"
	ln -sf "$keg/obey-voice" "$prefix/bin/obey-voice"
}
[ -f "$prefix/broken" ] && { echo "Error: no network" >&2; exit 1; }
case "$1" in
install) place 1.0.0 ;;
upgrade) [ -f "$prefix/newer" ] && place 1.1.0 ;;
uninstall) rm -r "$prefix/bin/obey-voice" "$prefix/Cellar/obey-voice" ;;
esac
exit 0
`

func TestObeyVoiceThroughHomebrew(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("FESTIVAL_HOME", filepath.Join(home, "installer"))
	t.Setenv("OBEY_INSTALLER_HOME", "")
	prefix := t.TempDir()
	bin := filepath.Join(prefix, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "brew"), []byte(fakeBrew), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOMEBREW_PREFIX", prefix)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	touch := func(name string) {
		if err := os.WriteFile(filepath.Join(prefix, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	install := func(opts InstallOptions) (InstallResult, error) {
		return InstallTarget(t.Context(), "obey-voice", opts)
	}
	update := func() (UpdateResult, error) {
		res, _, err := UpdateObeyVoice(t.Context(), UpdateOptions{})
		return res, err
	}

	_, err := install(InstallOptions{With: "apt"})
	wantCode(t, err, "E_INSTALL_WITH")
	_, err = install(InstallOptions{With: "scoop"})
	wantCode(t, err, "E_PACKAGE_MANAGER_MISSING")

	var output bytes.Buffer
	res, err := install(InstallOptions{With: "homebrew", PackageOutput: &output})
	if err != nil || res.Version != "1.0.0" || res.Source != "homebrew" {
		t.Fatalf("install = %+v, %v", res, err)
	}
	if !strings.Contains(output.String(), "running brew install obedience-corp/tap/obey-voice") {
		t.Fatalf("output = %q", output.String())
	}
	_, err = install(InstallOptions{})
	wantCode(t, err, "E_INSTALL_PACKAGE_CHANNEL")
	if !strings.Contains(err.Error(), "through Homebrew") || !strings.Contains(err.Error(), "festival update obey-voice") {
		t.Fatalf("error = %v", err)
	}
	list, err := ListInstalled(t.Context())
	if err != nil || len(list.Packages) != 1 || list.Packages[0].Source != "homebrew" || list.Packages[0].Version != "1.0.0" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if got, err := update(); err != nil || got.Action != "current" || got.Version != "1.0.0" {
		t.Fatalf("update = %+v, %v", got, err)
	}
	touch("newer")
	if got, err := update(); err != nil || got.Action != "upgraded" || got.From != "1.0.0" || got.Version != "1.1.0" {
		t.Fatalf("update = %+v, %v", got, err)
	}
	touch("broken")
	_, err = update()
	wantCode(t, err, "E_PACKAGE_MANAGER_FAILED")
	if !strings.Contains(err.Error(), "no network") {
		t.Fatalf("error hides Homebrew's reason: %v", err)
	}
	if err := os.Remove(filepath.Join(prefix, "broken")); err != nil {
		t.Fatal(err)
	}
	if got, err := UninstallObeyVoice(t.Context(), nil); err != nil || len(got.Removed) != 1 {
		t.Fatalf("uninstall = %+v, %v", got, err)
	}
	calls, err := os.ReadFile(filepath.Join(prefix, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(calls), "uninstall obedience-corp/tap/obey-voice\n") {
		t.Fatalf("calls = %s", calls)
	}
	if got, err := update(); err != nil || got.Action != "absent" {
		t.Fatalf("update after uninstall = %+v, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(home, "installer", "bin")); !os.IsNotExist(err) {
		t.Fatalf("a Homebrew install left Festival files: %v", err)
	}
}
