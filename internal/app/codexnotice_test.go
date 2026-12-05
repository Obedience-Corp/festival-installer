package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	errpkg "github.com/Obedience-Corp/festival-installer/internal/errors"
	"github.com/Obedience-Corp/festival-installer/internal/shellsetup"
)

// writeCodexBridgeObey replaces the fixture obey with one whose bridge status
// reads before and after an install differ per provider. A provider missing
// from a map is absent. failFirst makes the status read before the install fail.
func writeCodexBridgeObey(t *testing.T, home, managed string, before, after map[string]string, present map[string]bool, failFirst bool) string {
	t.Helper()
	marker := filepath.Join(home, "installs")
	rows := func(states map[string]string) string {
		var out []map[string]any
		for _, p := range []string{"claude-code", "codex", "grok"} {
			st, ok := states[p]
			if !ok {
				st = "absent"
			}
			out = append(out, map[string]any{"provider": p, "tool_present": present[p], "installed": st != "absent", "install_status": st})
		}
		data, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	q := shellsetup.Quote("sh", marker)
	fail := ""
	if failFirst {
		fail = "exit 1; "
	}
	script := "#!/bin/sh\ncase \"$*\" in\n'bridge install all --scope user') echo x >> " + q + ";;\n'bridge status --json')\nif [ -f " + q + " ]; then echo '" + rows(after) + "'; else " + fail + "echo '" + rows(before) + "'; fi\n;;\nesac\n"
	if err := os.WriteFile(filepath.Join(managed, "bin", "obey"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return marker
}

func allProviders(status string) map[string]string {
	return map[string]string{"claude-code": status, "codex": status, "grok": status}
}

func presentAll() map[string]bool {
	return map[string]bool{"claude-code": true, "codex": true, "grok": true}
}

func TestCodexNoticeFlagRule(t *testing.T) {
	mixed := func(codex, other string) map[string]string {
		return map[string]string{"claude-code": other, "codex": codex, "grok": other}
	}
	for _, tc := range []struct {
		name        string
		before      map[string]string
		after       map[string]string
		present     map[string]bool
		failFirst   bool
		check       bool
		wantChanged bool
		wantCodex   bool
	}{
		{"codex stale to current", mixed("stale", "current"), allProviders("current"), presentAll(), false, false, true, true},
		{"new hooks", allProviders("absent"), allProviders("current"), presentAll(), false, false, true, true},
		{"codex partial to current", mixed("partial", "current"), allProviders("current"), presentAll(), false, false, true, true},
		{"only grok changed", map[string]string{"claude-code": "current", "codex": "current"}, allProviders("current"), presentAll(), false, false, true, false},
		{"codex tool absent", map[string]string{"claude-code": "stale"}, map[string]string{"claude-code": "current"}, map[string]bool{"claude-code": true}, false, false, true, false},
		{"check only", mixed("stale", "current"), allProviders("current"), presentAll(), false, true, false, false},
		{"first read failed", allProviders("absent"), allProviders("current"), presentAll(), true, false, true, false},
		{"codex still stale after install", mixed("stale", "current"), mixed("stale", "current"), presentAll(), false, false, true, false},
	} {
		t.Run(strings.ReplaceAll(tc.name, " ", "_"), func(t *testing.T) {
			home, managed := integrationFixture(t, "bash")
			marker := writeCodexBridgeObey(t, home, managed, tc.before, tc.after, tc.present, tc.failFirst)
			r := IntegrationReport{Ready: true}
			reconcileBridge(context.Background(), &r, tc.check)
			if r.Changed != tc.wantChanged || r.CodexHooksChanged != tc.wantCodex {
				t.Fatalf("Changed=%v CodexHooksChanged=%v, want %v and %v: %+v", r.Changed, r.CodexHooksChanged, tc.wantChanged, tc.wantCodex, r.Checks)
			}
			if tc.check {
				if _, err := os.Stat(marker); !os.IsNotExist(err) {
					t.Fatal("a check ran the install")
				}
			}
			if tc.name == "codex still stale after install" && bridgeCheck(t, &r).Status != "stale" {
				t.Fatalf("bridge check = %+v, want stale", bridgeCheck(t, &r))
			}
		})
	}
}

func TestCodexNoticePendingAcrossReports(t *testing.T) {
	_, managed := integrationFixture(t, "bash")
	ctx := context.Background()
	first, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "bash"})
	if err != nil || !first.CodexHooksChanged || !first.CodexHooksPending {
		t.Fatalf("first report: %+v %v", first, err)
	}
	raw, err := json.Marshal(first)
	if err != nil || !strings.Contains(string(raw), `"codex_hooks_changed":true`) || !strings.Contains(string(raw), `"codex_hooks_pending":true`) {
		t.Fatalf("first report JSON: %s %v", raw, err)
	}
	stateFile := filepath.Join(managed, "shim-state.json")
	readState := func() map[string]json.RawMessage {
		t.Helper()
		data, err := os.ReadFile(stateFile)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	if string(readState()["codex_hooks_pending"]) != "true" {
		t.Fatalf("state file lacks the flag: %v", readState())
	}
	second, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "bash"})
	if err != nil || second.CodexHooksChanged || !second.CodexHooksPending {
		t.Fatalf("second report must keep the flag pending: %+v %v", second, err)
	}
	raw, _ = json.Marshal(second)
	if strings.Contains(string(raw), "codex_hooks_changed") || !strings.Contains(string(raw), `"codex_hooks_pending":true`) {
		t.Fatalf("second report JSON: %s", raw)
	}
	check, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "bash", Check: true})
	if err != nil || !check.CodexHooksPending {
		t.Fatalf("check report: %+v %v", check, err)
	}
	ack, err := AcknowledgeCodexNotice(ctx)
	if err != nil || !ack.Acknowledged {
		t.Fatalf("first ack: %+v %v", ack, err)
	}
	ack, err = AcknowledgeCodexNotice(ctx)
	if err != nil || ack.Acknowledged {
		t.Fatalf("second ack: %+v %v", ack, err)
	}
	check, err = ReconcileIntegrations(ctx, IntegrationOptions{Shell: "bash", Check: true})
	if err != nil || check.CodexHooksPending {
		t.Fatalf("pending after ack: %+v %v", check, err)
	}
	if _, err := os.Stat(stateFile); !os.IsNotExist(err) {
		t.Fatalf("state file remains after the flag cleared with nothing else pending: %v", err)
	}
}

func TestCodexNoticeConcurrentAcksTellOnce(t *testing.T) {
	integrationFixture(t, "bash")
	ctx := context.Background()
	if r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "bash"}); err != nil || !r.CodexHooksPending {
		t.Fatalf("repair: %+v %v", r, err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	told, failed := 0, 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ack, err := AcknowledgeCodexNotice(ctx)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed++
			}
			if ack.Acknowledged {
				told++
			}
		}()
	}
	wg.Wait()
	if failed != 0 || told != 1 {
		t.Fatalf("told %d times with %d errors, want exactly once", told, failed)
	}
}

func TestCodexNoticeAckKeepsOtherKeys(t *testing.T) {
	_, managed := integrationFixture(t, "bash")
	ctx := context.Background()
	stateFile := filepath.Join(managed, "shim-state.json")
	body := `{"schema_version":1,"notified_wrapped":["claude"],"future_key":{"a":1},"codex_hooks_pending":true}`
	if err := os.WriteFile(stateFile, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	ack, err := AcknowledgeCodexNotice(ctx)
	if err != nil || !ack.Acknowledged {
		t.Fatalf("ack: %+v %v", ack, err)
	}
	data, _ := os.ReadFile(stateFile)
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stateFile, []byte(`{"schema_version":1,"declined":["/x"],"codex_hooks_pending":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if ack, err := AcknowledgeCodexNotice(ctx); err != nil || !ack.Acknowledged {
		t.Fatalf("ack with another key: %+v %v", ack, err)
	}
	if kept, err := os.ReadFile(stateFile); err != nil || !strings.Contains(string(kept), "declined") || strings.Contains(string(kept), "codex_hooks_pending") {
		t.Fatalf("file with another key after ack: %s %v", kept, err)
	}
	if err := os.WriteFile(stateFile, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := AcknowledgeCodexNotice(ctx); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(stateFile)
	doc = nil
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var wrapped []string
	if err := json.Unmarshal(doc["notified_wrapped"], &wrapped); err != nil || len(wrapped) != 1 || wrapped[0] != "claude" {
		t.Fatalf("notified_wrapped changed: %s", data)
	}
	if _, ok := doc["codex_hooks_pending"]; ok || doc["future_key"] == nil {
		t.Fatalf("ack changed other keys: %s", data)
	}
	if err := os.WriteFile(stateFile, []byte(`{"schema_version":1,"codex_hooks_pending":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	wf, err := readWrapNoticeFile(managed)
	if err != nil {
		t.Fatal(err)
	}
	if err := wf.write(ctx, []string{"claude"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(stateFile)
	doc = nil
	if err := json.Unmarshal(data, &doc); err != nil || string(doc["codex_hooks_pending"]) != "true" {
		t.Fatalf("a wrap notice write dropped the Codex flag: %s %v", data, err)
	}
}

func TestCodexNoticeUnreadableStateHoldsNothing(t *testing.T) {
	_, managed := integrationFixture(t, "bash")
	ctx := context.Background()
	stateFile := filepath.Join(managed, "shim-state.json")
	body := []byte(`{"schema_version":2,"codex_hooks_pending":true}`)
	if err := os.WriteFile(stateFile, body, 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "bash"})
	if err != nil {
		t.Fatal(err)
	}
	if !r.CodexHooksChanged || r.CodexHooksPending {
		t.Fatalf("CodexHooksChanged=%v CodexHooksPending=%v, want true and false", r.CodexHooksChanged, r.CodexHooksPending)
	}
	unreadable := false
	for _, c := range r.Checks {
		if c.ID == "shim_state" && c.Status == "unreadable" {
			unreadable = true
		}
	}
	if !unreadable {
		t.Fatalf("no unreadable shim_state check: %+v", r.Checks)
	}
	if got, _ := os.ReadFile(stateFile); string(got) != string(body) {
		t.Fatalf("state file changed: %s", got)
	}
	if _, err := AcknowledgeCodexNotice(ctx); err == nil || errpkg.Code(err) != "E_CODEX_NOTICE_STATE" {
		t.Fatalf("ack error = %v, want E_CODEX_NOTICE_STATE", err)
	}
	if got, _ := os.ReadFile(stateFile); string(got) != string(body) {
		t.Fatalf("ack changed the unreadable file: %s", got)
	}
}

func TestCodexNoticeSetWhenIntegrationDisabled(t *testing.T) {
	_, managed := integrationFixture(t, "bash")
	ctx := context.Background()
	r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "bash", Disable: true})
	if err != nil || !r.Disabled || !r.CodexHooksPending {
		t.Fatalf("disabled run: %+v %v", r, err)
	}
	data, err := os.ReadFile(filepath.Join(managed, "shim-state.json"))
	if err != nil || !strings.Contains(string(data), "codex_hooks_pending") {
		t.Fatalf("state file: %s %v", data, err)
	}
	if ack, err := AcknowledgeCodexNotice(ctx); err != nil || !ack.Acknowledged {
		t.Fatalf("ack: %+v %v", ack, err)
	}
}

func TestCodexNoticeSetThroughInstallPaths(t *testing.T) {
	integrationFixture(t, "bash")
	r := integrationAfterInstall(context.Background(), false)
	if r == nil || !r.CodexHooksPending {
		t.Fatalf("report after install: %+v", r)
	}
}
