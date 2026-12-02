//go:build container_fs

package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestUpdateObeyRefreshesShimStamp: an obey update runs the repair in the same
// command, so ensure runs and the stamp is current for the new obey; a failed
// update leaves the old shims and stamp as they were.
func TestUpdateObeyRefreshesShimStamp(t *testing.T) {
	_, releaseRepo, host := obeyFixture(t, "0.2.0")
	t.Setenv("SHELL", "bash")
	body := func(version string) string {
		return strings.Replace(shimStubScript(shimObeyStub), "esac\n", "*version*) echo obey "+version+" ;;\nesac\n", 1)
	}
	host.publish("0.2.0", obeyTarballWith(t, "0.2.0", body("0.2.0")))
	if _, stderr, err := runInstaller(t, "install", "obey", "--allow-unverified", "--json"); err != nil {
		t.Fatalf("install: %v %s", err, stderr)
	}
	home := os.Getenv("OBEY_INSTALLER_HOME")
	obey := filepath.Join(home, "bin", "obey")
	shims := filepath.Join(home, "shims")
	stamp := filepath.Join(shims, ".obey-wrap-stamp")
	if _, err := os.Stat(stamp); err != nil {
		t.Fatalf("control: install did not ensure the shims: %v", err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stamp, old, old); err != nil {
		t.Fatal(err)
	}
	host.publish("0.2.1", obeyTarballWith(t, "0.2.1", body("0.2.1")))
	git(t, releaseRepo, "tag", "v0.2.1")
	if _, stderr, err := runInstaller(t, "update", "obey", "--allow-unverified", "--json"); err != nil {
		t.Fatalf("update: %v %s", err, stderr)
	}
	out, err := exec.Command(obey, "wrap", "shims", "check", "--dir", shims, "--obey", obey, "--json").Output()
	if err != nil || !strings.Contains(string(out), `"stamp_current":true`) {
		t.Fatalf("after the update the stamp is not current: %s %v", out, err)
	}
	before := map[string]string{}
	for _, name := range []string{"claude", ".obey-wrap-stamp"} {
		info, err := os.Stat(filepath.Join(shims, name))
		if err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(filepath.Join(shims, name))
		before[name] = info.ModTime().String() + string(data)
	}
	host.publish("0.2.2", []byte("not an archive"))
	git(t, releaseRepo, "tag", "v0.2.2")
	if _, _, err := runInstaller(t, "update", "obey", "--allow-unverified", "--json"); err == nil {
		t.Fatal("control: the broken update succeeded")
	}
	for name, want := range before {
		info, err := os.Stat(filepath.Join(shims, name))
		if err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(filepath.Join(shims, name))
		if info.ModTime().String()+string(data) != want {
			t.Fatalf("a failed update changed %s", name)
		}
	}
}
