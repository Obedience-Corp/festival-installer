package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/Obedience-Corp/festival-installer/internal/app"
)

func runSetup(t *testing.T, args ...string) string {
	t.Helper()
	cmd := NewSetupCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("setup %v: %v\n%s", args, err, out.String())
	}
	return out.String()
}

func TestCodexNoticeSetupIntegrationsPrintsNothingNewAndNeverAcks(t *testing.T) {
	savedReconcile, savedCodex, savedWrap := reconcileIntegrationsFn, ackCodexNoticeFn, ackWrapNoticeFn
	t.Cleanup(func() {
		reconcileIntegrationsFn, ackCodexNoticeFn, ackWrapNoticeFn = savedReconcile, savedCodex, savedWrap
	})
	flags := true
	reconcileIntegrationsFn = func(context.Context, app.IntegrationOptions) (app.IntegrationReport, error) {
		return app.IntegrationReport{Schema: app.IntegrationSchema, Ready: true, CodexHooksChanged: flags, CodexHooksPending: flags, Checks: []app.IntegrationCheck{}}, nil
	}
	calls := 0
	ackCodexNoticeFn = func(context.Context) (app.CodexNoticeAck, error) {
		calls++
		return app.CodexNoticeAck{Acknowledged: true}, nil
	}
	ackWrapNoticeFn = func(context.Context, app.WrapNoticeRequest) (app.WrapNoticeAck, error) {
		return app.WrapNoticeAck{}, nil
	}
	with := runSetup(t, "integrations")
	flags = false
	without := runSetup(t, "integrations")
	if with != without {
		t.Fatalf("the Codex flags changed the human output:\n%q\nvs\n%q", with, without)
	}
	flags = true
	var envelope map[string]any
	if err := json.Unmarshal([]byte(runSetup(t, "integrations", "--json")), &envelope); err != nil {
		t.Fatal(err)
	}
	data, _ := envelope["data"].(map[string]any)
	if data["codex_hooks_changed"] != true || data["codex_hooks_pending"] != true {
		t.Fatalf("JSON data = %v", data)
	}
	if calls != 0 {
		t.Fatalf("setup integrations acknowledged the Codex notice %d times", calls)
	}
}

func TestCodexNoticeAckCommand(t *testing.T) {
	saved := ackCodexNoticeFn
	t.Cleanup(func() { ackCodexNoticeFn = saved })
	ackCodexNoticeFn = func(context.Context) (app.CodexNoticeAck, error) { return app.CodexNoticeAck{Acknowledged: true}, nil }
	var envelope map[string]any
	if err := json.Unmarshal([]byte(runSetup(t, "codex-notice", "ack", "--json")), &envelope); err != nil {
		t.Fatal(err)
	}
	if data, _ := envelope["data"].(map[string]any); data["acknowledged"] != true {
		t.Fatalf("envelope = %v", envelope)
	}
	if out := runSetup(t, "codex-notice", "ack"); out != "" {
		t.Fatalf("stdout without --json = %q", out)
	}
	for _, c := range NewSetupCommand().Commands() {
		if c.Name() == "codex-notice" && !c.Hidden {
			t.Fatal("codex-notice must be hidden")
		}
	}
	boom := errors.New("boom")
	ackCodexNoticeFn = func(context.Context) (app.CodexNoticeAck, error) { return app.CodexNoticeAck{}, boom }
	cmd := NewSetupCommand()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"codex-notice", "ack"})
	if err := cmd.Execute(); !errors.Is(err, boom) {
		t.Fatalf("error = %v", err)
	}
}
