//go:build !windows && container_fs

package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Obedience-Corp/festival-installer/internal/cli"
	errpkg "github.com/Obedience-Corp/festival-installer/internal/errors"
)

func runAck(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := cli.NewSetupCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(append([]string{"wrap-notice", "ack", "--json"}, args...))
	err := root.Execute()
	return out.String(), err
}

func TestWrapNoticeCLIContainerAckRecordsOnce(t *testing.T) {
	t.Setenv("FESTIVAL_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	first, err := runAck(t, "--provider", "claude")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("first: %s", first)
	var env struct {
		OK   bool           `json:"ok"`
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(first), &env); err != nil || !env.OK {
		t.Fatalf("envelope: %v %s", err, first)
	}
	for _, key := range []string{"acknowledged", "reordered", "disabled", "notice"} {
		if _, ok := env.Data[key]; !ok {
			t.Fatalf("missing key %s in %s", key, first)
		}
	}
	if !strings.Contains(env.Data["notice"].(string), "festival setup integrations --disable") {
		t.Fatalf("notice: %v", env.Data["notice"])
	}
	second, err := runAck(t, "--provider", "claude")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("second: %s", second)
	if strings.Contains(second, `"notice"`) || !strings.Contains(second, `"acknowledged": []`) {
		t.Fatalf("told twice: %s", second)
	}
}

func TestWrapNoticeCLIContainerAckFileEnvelope(t *testing.T) {
	managed := t.TempDir()
	t.Setenv("FESTIVAL_HOME", managed)
	t.Setenv("HOME", t.TempDir())
	if err := os.WriteFile(filepath.Join(managed, "shim-state.json"), []byte(`{"schema_version":1,"pending_reordered":["/home/u/.zshrc"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	first, err := runAck(t, "--file", "/home/u/.zshrc", "--provider", "grok")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("file envelope: %s", first)
	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			Acknowledged []string `json:"acknowledged"`
			Reordered    []string `json:"reordered"`
			Disabled     bool     `json:"disabled"`
			Notice       string   `json:"notice"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(first), &env); err != nil || !env.OK {
		t.Fatalf("envelope: %v %s", err, first)
	}
	if len(env.Data.Reordered) != 1 || env.Data.Reordered[0] != "/home/u/.zshrc" || len(env.Data.Acknowledged) != 1 || !strings.Contains(env.Data.Notice, "Festival moved its line in `/home/u/.zshrc`") {
		t.Fatalf("data: %+v", env.Data)
	}
}

func TestWrapNoticeCLIContainerRefusesUnknownNames(t *testing.T) {
	t.Setenv("FESTIVAL_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	for _, args := range [][]string{{"--provider", "claude; rm -rf /"}, {"--file", "relative"}, {}} {
		if _, err := runAck(t, args...); err == nil || !strings.HasPrefix(errpkg.Code(err), "E_WRAP_NOTICE_") {
			t.Fatalf("args %v: %v", args, err)
		}
	}
}
