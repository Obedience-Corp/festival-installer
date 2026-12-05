//go:build !windows && container_fs

package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	errpkg "github.com/Obedience-Corp/festival-installer/internal/errors"
	"github.com/Obedience-Corp/festival-installer/internal/shellsetup"
	"github.com/Obedience-Corp/festival-installer/internal/state/lock"
)

func requireWrappedCustom(t *testing.T, r IntegrationReport, provider string) {
	t.Helper()
	for _, c := range r.Checks {
		if c.ID == "provider_wrapper" && c.Status == "wrapped_custom" && c.Provider == provider {
			return
		}
	}
	t.Fatalf("premise missing: no wrapped_custom check for %s in %+v", provider, r.Checks)
}

func stateBytes(t *testing.T, managed string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(managed, "shim-state.json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestIntegrationWrapNoticeOncePerNameAcrossRepairs(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			_, managed := wrappedCustomFixture(t, shell)
			ctx := context.Background()
			first, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if err != nil {
				t.Fatal(err)
			}
			requireWrappedCustom(t, first, "claude")
			if !slices.Equal(first.NewlyWrapped, []string{"claude"}) {
				t.Fatalf("first repair: %v", first.NewlyWrapped)
			}
			body, _ := json.Marshal(first)
			t.Logf("report: %s", body)
			if !strings.Contains(string(body), `"newly_wrapped":["claude"]`) {
				t.Fatalf("json key: %s", body)
			}
			for _, opts := range []IntegrationOptions{{Shell: shell}, {Shell: shell, Check: true}} {
				again, err := ReconcileIntegrations(ctx, opts)
				if err != nil || !slices.Equal(again.NewlyWrapped, []string{"claude"}) {
					t.Fatalf("pending until acknowledged, opts %+v: %v %v", opts, again.NewlyWrapped, err)
				}
			}
			if _, err := os.Stat(filepath.Join(managed, "shim-state.json")); err == nil {
				if strings.Contains(string(stateBytes(t, managed)), "notified_wrapped") {
					t.Fatal("a repair recorded a notice")
				}
			}
			ack, err := AcknowledgeWrapNotice(ctx, WrapNoticeRequest{Providers: first.NewlyWrapped})
			if err != nil || !slices.Equal(ack.Acknowledged, []string{"claude"}) || ack.Notice != WrapNoticeText([]string{"claude"}, nil) {
				t.Fatalf("ack: %+v %v", ack, err)
			}
			if strings.Count(ack.Notice, "festival setup integrations --disable") != 1 || strings.Contains(ack.Notice, "--keep-path-order") {
				t.Fatalf("notice commands: %q", ack.Notice)
			}
			second, err := AcknowledgeWrapNotice(ctx, WrapNoticeRequest{Providers: []string{"claude"}})
			if err != nil || len(second.Acknowledged) != 0 || second.Notice != "" {
				t.Fatalf("told twice: %+v %v", second, err)
			}
			third, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if err != nil || len(third.NewlyWrapped) != 0 {
				t.Fatalf("still pending after ack: %v %v", third.NewlyWrapped, err)
			}
			var doc map[string]any
			if err := json.Unmarshal(stateBytes(t, managed), &doc); err != nil {
				t.Fatal(err)
			}
			if doc["schema_version"] != float64(1) || !slices.Equal(anyStrings(doc["notified_wrapped"]), []string{"claude"}) {
				t.Fatalf("state: %v", doc)
			}
		})
	}
}

func anyStrings(v any) []string {
	var out []string
	items, _ := v.([]any)
	for _, item := range items {
		s, _ := item.(string)
		out = append(out, s)
	}
	return out
}

func wrappedCustomFixture(t *testing.T, shell string) (*shimFixture, string) {
	t.Helper()
	f := newShimFixture(t, shell, shimObeySupported)
	custom := "claude() { command claude \"$@\"; }\n"
	if shell == "fish" {
		custom = "function claude\n command claude $argv\nend\n"
	}
	f.writeRC(f.pathLine(f.real) + custom)
	return f, f.managed
}

func TestIntegrationWrapNoticeSurvivesAnOlderInstallerRewrite(t *testing.T) {
	_, managed := wrappedCustomFixture(t, "zsh")
	ctx := context.Background()
	first, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "zsh"})
	if err != nil {
		t.Fatal(err)
	}
	requireWrappedCustom(t, first, "claude")
	if _, err := AcknowledgeWrapNotice(ctx, WrapNoticeRequest{Providers: first.NewlyWrapped}); err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(managed, "integrations.json")
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	var withExtra map[string]any
	if err := json.Unmarshal(raw, &withExtra); err != nil {
		t.Fatal(err)
	}
	withExtra["zz_unknown"] = true
	raw, _ = json.Marshal(withExtra)
	if err := os.WriteFile(settingsPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(anyStrings(stateDoc(t, managed)["notified_wrapped"]), []string{"claude"}) {
		t.Fatal("premise: the ack did not record claude in shim-state.json")
	}
	var old struct {
		Disabled bool     `json:"disabled"`
		Files    []string `json:"files,omitempty"`
		Helpers  []string `json:"helpers,omitempty"`
	}
	if err := json.Unmarshal(raw, &old); err != nil {
		t.Fatal(err)
	}
	rewritten, _ := json.MarshalIndent(old, "", "  ")
	if err := os.WriteFile(settingsPath, append(rewritten, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rewritten), "zz_unknown") {
		t.Fatal("premise: the older rewrite should erase unknown keys")
	}
	if raw2, _ := os.ReadFile(settingsPath); strings.Contains(string(raw2), "zz_unknown") {
		t.Fatal("premise: integrations.json still holds the unknown key")
	}
	again, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "zsh"})
	if err != nil || len(again.NewlyWrapped) != 0 {
		t.Fatalf("told again after a downgrade: %v %v", again.NewlyWrapped, err)
	}
	ack, err := AcknowledgeWrapNotice(ctx, WrapNoticeRequest{Providers: []string{"claude"}})
	if err != nil || len(ack.Acknowledged) != 0 {
		t.Fatalf("recorded again: %+v %v", ack, err)
	}
	if !slices.Equal(anyStrings(stateDoc(t, managed)["notified_wrapped"]), []string{"claude"}) {
		t.Fatal("the repair after the downgrade rewrite lost notified_wrapped from shim-state.json")
	}
}

func stateDoc(t *testing.T, managed string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(stateBytes(t, managed), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestIntegrationWrapNoticeUnusableStateReportsNothing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FESTIVAL_HOME", home)
	ctx := context.Background()
	wrapped := func() IntegrationReport {
		return IntegrationReport{Checks: []IntegrationCheck{{ID: "provider_wrapper", Status: "wrapped_custom", Provider: "claude"}}}
	}
	statePath := filepath.Join(home, "shim-state.json")
	for _, usable := range []string{"", `{"schema_version":1}`} {
		if usable == "" {
			_ = os.Remove(statePath)
		} else if err := os.WriteFile(statePath, []byte(usable), 0o600); err != nil {
			t.Fatal(err)
		}
		r := wrapped()
		r.attachWrapNotice(home, false)
		if !slices.Equal(r.NewlyWrapped, []string{"claude"}) {
			t.Fatalf("premise, state %q: %v", usable, r.NewlyWrapped)
		}
	}
	for _, bad := range []string{`{not json`, `null`, `[]`, `{"schema_version":99}`, `{"schema_version":1,"notified_wrapped":"claude"}`, `{"schema_version":1,"written":"x"}`, `{"schema_version":1,"declined":"x"}`, `{"schema_version":1,"pending_reordered":"/home/a/.zshrc"}`} {
		if err := os.WriteFile(statePath, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		r := wrapped()
		r.attachWrapNotice(home, false)
		if len(r.NewlyWrapped) != 0 {
			t.Fatalf("state %q still reported %v", bad, r.NewlyWrapped)
		}
		_, err := AcknowledgeWrapNotice(ctx, WrapNoticeRequest{Providers: []string{"claude"}})
		if errpkg.Code(err) != "E_WRAP_NOTICE_STATE" {
			t.Fatalf("state %q: code %q err %v", bad, errpkg.Code(err), err)
		}
		after, _ := os.ReadFile(statePath)
		if string(after) != bad {
			t.Fatalf("state %q was rewritten to %q", bad, after)
		}
	}
}

func TestIntegrationWrapNoticeOptOutAndReenable(t *testing.T) {
	_, managed := wrappedCustomFixture(t, "bash")
	ctx := context.Background()
	first, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "bash"})
	if err != nil {
		t.Fatal(err)
	}
	requireWrappedCustom(t, first, "claude")
	off, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "bash", Disable: true})
	if err != nil || !off.Disabled || len(off.NewlyWrapped) != 0 {
		t.Fatalf("disable: %+v %v", off, err)
	}
	ack, err := AcknowledgeWrapNotice(ctx, WrapNoticeRequest{Providers: []string{"claude"}})
	if err != nil || !ack.Disabled || len(ack.Acknowledged) != 0 || ack.Notice != "" {
		t.Fatalf("ack while disabled: %+v %v", ack, err)
	}
	requireNoShimState(t, filepath.Join(managed, "shim-state.json"), "an opted-out acknowledgement wrote state")
	// A disabled repair emits no provider_wrapper check, so the report above
	// cannot show the guard in attachWrapNotice; a report that still carries a
	// wrapped_custom check must list nothing while integration is disabled.
	carried := IntegrationReport{Checks: []IntegrationCheck{{ID: "provider_wrapper", Status: "wrapped_custom", Provider: "claude", OwnDefinition: true}}}
	carried.attachWrapNotice(managed, true)
	if len(carried.NewlyWrapped) != 0 {
		t.Fatalf("attachWrapNotice listed %v while disabled", carried.NewlyWrapped)
	}
	carried.attachWrapNotice(managed, false)
	if !slices.Equal(carried.NewlyWrapped, []string{"claude"}) {
		t.Fatalf("premise: the same report lists claude when enabled: %v", carried.NewlyWrapped)
	}
	if _, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "bash", Enable: true}); err != nil {
		t.Fatal(err)
	}
	on, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "bash"})
	if err != nil || !slices.Equal(on.NewlyWrapped, []string{"claude"}) {
		t.Fatalf("pending again after enable: %v %v", on.NewlyWrapped, err)
	}
	if _, err := AcknowledgeWrapNotice(ctx, WrapNoticeRequest{Providers: on.NewlyWrapped}); err != nil {
		t.Fatal(err)
	}
	for _, opts := range []IntegrationOptions{{Shell: "bash", Disable: true}, {Shell: "bash", Enable: true}, {Shell: "bash"}} {
		r, err := ReconcileIntegrations(ctx, opts)
		if err != nil || len(r.NewlyWrapped) != 0 {
			t.Fatalf("told again, opts %+v: %v %v", opts, r.NewlyWrapped, err)
		}
	}
}

func TestHelperProcessWrapNoticeHolder(t *testing.T) {
	if os.Getenv("WRAP_NOTICE_HOLDER") != "1" {
		t.Skip("helper process for TestIntegrationWrapNoticeSecondCallerSeesFirstCallersRecord")
	}
	home := os.Getenv("FESTIVAL_HOME")
	ctx := context.Background()
	l, err := lock.NewFileLock(home)
	if err != nil {
		t.Fatal(err)
	}
	release, err := l.Acquire(ctx, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("LOCKED")
	if _, err := bufio.NewReader(os.Stdin).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	st, err := readWrapNoticeFile(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.write(ctx, []string{"claude"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	fmt.Println("DONE")
}

func TestIntegrationWrapNoticeSecondCallerSeesFirstCallersRecord(t *testing.T) {
	integrationFixture(t, "bash")
	ctx := context.Background()
	holder := exec.Command(os.Args[0], "-test.run=^TestHelperProcessWrapNoticeHolder$")
	holder.Env = append(os.Environ(), "WRAP_NOTICE_HOLDER=1")
	stdin, err := holder.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := holder.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(stdout)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("holder never locked: %v", err)
		}
		if strings.TrimSpace(line) == "LOCKED" {
			break
		}
	}
	reached := make(chan struct{})
	wrapNoticeBeforeLock = func() { close(reached) }
	t.Cleanup(func() { wrapNoticeBeforeLock = func() {} })
	type result struct {
		ack WrapNoticeAck
		err error
	}
	done := make(chan result, 1)
	go func() {
		ack, err := AcknowledgeWrapNotice(ctx, WrapNoticeRequest{Providers: []string{"claude"}})
		done <- result{ack, err}
	}()
	<-reached
	if _, err := stdin.Write([]byte("go\n")); err != nil {
		t.Fatal(err)
	}
	if err := holder.Wait(); err != nil {
		t.Fatalf("holder: %v", err)
	}
	got := <-done
	if got.err != nil || len(got.ack.Acknowledged) != 0 || got.ack.Notice != "" {
		t.Fatalf("second caller told again: %+v %v", got.ack, got.err)
	}
	st, err := readWrapNoticeFile(os.Getenv("FESTIVAL_HOME"))
	if err != nil || !slices.Equal(st.wrapped, []string{"claude"}) {
		t.Fatalf("state after both callers: %v %v", st.wrapped, err)
	}
}

func TestHelperProcessWrapNoticeAck(t *testing.T) {
	if os.Getenv("WRAP_NOTICE_CHILD") != "1" {
		t.Skip("helper process for TestIntegrationWrapNoticeTwoProcessesRecordOnce")
	}
	ack, err := AcknowledgeWrapNotice(context.Background(), WrapNoticeRequest{Providers: []string{"claude"}})
	if err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(ack)
	_, _ = fmt.Fprintf(os.Stdout, "CHILD %s\n", out)
}

func TestIntegrationWrapNoticeTwoProcessesRecordOnce(t *testing.T) {
	integrationFixture(t, "bash")
	var cmds [2]*exec.Cmd
	var outs [2]strings.Builder
	for i := range cmds {
		cmds[i] = exec.Command(os.Args[0], "-test.run=^TestHelperProcessWrapNoticeAck$", "-test.v")
		cmds[i].Env = append(os.Environ(), "WRAP_NOTICE_CHILD=1")
		cmds[i].Stdout = &outs[i]
		if err := cmds[i].Start(); err != nil {
			t.Fatal(err)
		}
	}
	told := 0
	for i := range cmds {
		if err := cmds[i].Wait(); err != nil {
			t.Fatalf("child %d: %v\n%s", i, err, outs[i].String())
		}
		var ack WrapNoticeAck
		found := false
		for _, line := range strings.Split(outs[i].String(), "\n") {
			if rest, ok := strings.CutPrefix(line, "CHILD "); ok {
				found = json.Unmarshal([]byte(rest), &ack) == nil
			}
		}
		if !found {
			t.Fatalf("child %d printed no result:\n%s", i, outs[i].String())
		}
		if len(ack.Acknowledged) == 1 {
			told++
		}
	}
	if told != 1 {
		t.Fatalf("%d processes were told", told)
	}
}

func seedPendingState(t *testing.T, home string, files ...string) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"schema_version": 1, "pending_reordered": files})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "shim-state.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func verifiedFor(files ...string) []shellProfiles {
	return []shellProfiles{{Profiles: files, Verified: true}}
}

func TestIntegrationWrapNoticeReorderIsKeyedByFile(t *testing.T) {
	assumeShimLines(t)
	home := t.TempDir()
	t.Setenv("FESTIVAL_HOME", home)
	ctx := context.Background()
	seedPendingState(t, home, "/home/a/.zshrc", "relative")
	report := func() IntegrationReport {
		return IntegrationReport{verifiedProfiles: verifiedFor("/home/a/.zshrc", "relative")}
	}
	r := report()
	r.attachWrapNotice(home, false)
	if !slices.Equal(r.NewlyReordered, []string{"/home/a/.zshrc"}) || len(r.NewlyWrapped) != 0 {
		t.Fatalf("pending: %+v", r)
	}
	ack, err := AcknowledgeWrapNotice(ctx, WrapNoticeRequest{Files: r.NewlyReordered})
	if err != nil || !slices.Equal(ack.Reordered, []string{"/home/a/.zshrc"}) {
		t.Fatalf("ack: %+v %v", ack, err)
	}
	if strings.Count(ack.Notice, "--keep-path-order") != 1 || strings.Count(ack.Notice, "--disable") != 1 || !strings.Contains(ack.Notice, "`/home/a/.zshrc`") {
		t.Fatalf("notice: %q", ack.Notice)
	}
	if got := string(stateBytes(t, home)); !strings.Contains(got, "notified_reordered") || !slices.Equal(pendingInState(t, home), []string{"relative"}) {
		t.Fatalf("the ack must move the file from pending to notified: %s", got)
	}
	again := report()
	again.attachWrapNotice(home, false)
	second, err := AcknowledgeWrapNotice(ctx, WrapNoticeRequest{Files: []string{"/home/a/.zshrc"}})
	if len(again.NewlyReordered) != 0 || err != nil || len(second.Reordered) != 0 {
		t.Fatalf("told twice: %v %+v %v", again.NewlyReordered, second, err)
	}
}

func TestIntegrationWrapNoticeGrokRerunSequence(t *testing.T) {
	for _, shell := range []string{"bash", "zsh"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			ctx := context.Background()
			if r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell}); err != nil || !r.Ready {
				t.Fatalf("first repair: %+v %v", r, err)
			}
			late := f.lateBin("grok")
			for move := 1; move <= 3; move++ {
				f.appendRC(f.pathLine(late))
				r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
				if err != nil || !r.Ready || !r.Changed {
					t.Fatalf("move %d: %+v %v", move, r, err)
				}
				if g := providerCheck(t, r, "grok"); g.Status != providerReordered || g.Path != f.profile {
					t.Fatalf("premise, move %d: grok %+v", move, g)
				}
				if !r.ReorderOnly {
					t.Fatalf("move %d: the only change was the provider line, but reorder_only is false", move)
				}
				if move == 1 {
					if !slices.Equal(r.NewlyReordered, f.movedFiles()) {
						t.Fatalf("the first move is not pending: %v", r.NewlyReordered)
					}
					ack, err := AcknowledgeWrapNotice(ctx, WrapNoticeRequest{Files: r.NewlyReordered})
					if err != nil || !slices.Equal(ack.Reordered, f.movedFiles()) || ack.Notice == "" {
						t.Fatalf("first ack: %+v %v", ack, err)
					}
					continue
				}
				if len(r.NewlyReordered) != 0 || len(r.NewlyWrapped) != 0 {
					t.Fatalf("move %d is pending again: %v %v", move, r.NewlyReordered, r.NewlyWrapped)
				}
			}
			helper := filepath.Join(os.Getenv("FESTIVAL_HOME"), "shell", "festival."+shell)
			if err := os.Remove(helper); err != nil {
				t.Fatalf("premise: remove the helper: %v", err)
			}
			f.appendRC(f.pathLine(late))
			r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if err != nil || !r.Changed || r.ReorderOnly {
				t.Fatalf("a repair that also rewrote the helper must keep today's toast (reorder_only false): %+v %v", r, err)
			}
		})
	}
}

func TestIntegrationWrapNoticeGrokRerunIsNotToldAgain(t *testing.T) {
	assumeShimLines(t)
	home := t.TempDir()
	t.Setenv("FESTIVAL_HOME", home)
	ctx := context.Background()
	seedPendingState(t, home, "/home/a/.zshrc")
	first := IntegrationReport{verifiedProfiles: verifiedFor("/home/a/.zshrc", "/home/a/.bashrc")}
	first.attachWrapNotice(home, false)
	if !slices.Equal(first.NewlyReordered, []string{"/home/a/.zshrc"}) || len(first.NewlyWrapped) != 0 {
		t.Fatalf("premise: the first move is not pending: %+v", first)
	}
	ack, err := AcknowledgeWrapNotice(ctx, WrapNoticeRequest{Files: first.NewlyReordered})
	if err != nil || !slices.Equal(ack.Reordered, []string{"/home/a/.zshrc"}) {
		t.Fatalf("ack: %+v %v", ack, err)
	}
	st := shimState{extra: map[string]json.RawMessage{notifiedReorderedKey: json.RawMessage(`["/home/a/.zshrc"]`)}}
	rerun := IntegrationReport{}
	rerun.recordPendingReorder(&st, "/home/a/.zshrc")
	if len(st.PendingReordered) != 0 || rerun.reorderUnrecorded {
		t.Fatalf("a Grok re-run made the told file pending again: %+v %+v", st, rerun)
	}
	rerun.recordPendingReorder(&st, "/home/a/.bashrc")
	if !slices.Equal(st.PendingReordered, []string{"/home/a/.bashrc"}) {
		t.Fatalf("a different file is a new notice and must be pending: %+v", st)
	}
	after := IntegrationReport{verifiedProfiles: verifiedFor("/home/a/.zshrc")}
	after.attachWrapNotice(home, false)
	if len(after.NewlyReordered) != 0 {
		t.Fatalf("told file listed again: %+v", after)
	}
}

func TestIntegrationWrapNoticeChangedSurvivesALateWriteError(t *testing.T) {
	boom := errors.New("forced late write failure")
	cases := []struct {
		name  string
		force func(calls *int)
	}{
		{"settings write", func(calls *int) {
			writeIntegrationSettings = func(context.Context, shellsetup.File, []byte, string) (bool, error) {
				*calls++
				return false, boom
			}
		}},
		{"shim state write", func(calls *int) {
			writeProviderShimState = func(context.Context, shellsetup.File, shimState, string) error {
				*calls++
				return boom
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newShimFixture(t, "zsh", shimObeySupported)
			ctx := context.Background()
			if r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "zsh"}); err != nil || !r.Ready {
				t.Fatalf("first repair: %+v %v", r, err)
			}
			savedSettings, savedShim := writeIntegrationSettings, writeProviderShimState
			t.Cleanup(func() { writeIntegrationSettings, writeProviderShimState = savedSettings, savedShim })
			calls := 0
			tc.force(&calls)
			f.appendRC(f.pathLine(f.lateBin("grok")))
			r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "zsh"})
			if !errors.Is(err, boom) || calls != 1 {
				t.Fatalf("premise: the forced write did not end the run: calls=%d err=%v", calls, err)
			}
			if g := providerCheck(t, r, "grok"); g.Status != providerReordered || g.Path != f.profile {
				t.Fatalf("premise: the line was not moved before the failure: grok %+v", g)
			}
			if !r.Changed {
				t.Fatalf("the line was moved before the %s failed, but the partial report says changed false: %+v", tc.name, r)
			}
			if r.ReorderOnly {
				t.Fatalf("a run that failed after the move must not say reorder_only: %+v", r)
			}
		})
	}
}

func TestIntegrationWrapNoticeNothingWithoutWrapChecks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FESTIVAL_HOME", home)
	for name, checks := range map[string][]IntegrationCheck{
		"no provider_wrapper check (Windows and PowerShell: wrap is false)": {{ID: "fresh_shell", Status: "ready"}},
		"a name outside claude, codex, grok":                                {{ID: "provider_wrapper", Status: "wrapped_custom", Provider: "../x"}},
		"a status that is not wrapped_custom":                               {{ID: "provider_wrapper", Status: "ready", Provider: "claude"}},
	} {
		r := IntegrationReport{Checks: checks}
		r.attachWrapNotice(home, false)
		if len(r.NewlyWrapped) != 0 || len(r.NewlyReordered) != 0 {
			t.Fatalf("%s: %+v", name, r)
		}
	}
}

func TestIntegrationWrapNoticeSurvivesTheSiblingsTypedRewrite(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FESTIVAL_HOME", home)
	ctx := context.Background()
	if _, err := AcknowledgeWrapNotice(ctx, WrapNoticeRequest{Providers: []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
	file, st, err := readShimState(filepath.Join(home, shimStateName))
	if err != nil {
		t.Fatalf("004/03's reader rejected the file this task wrote: %v", err)
	}
	st.Declined = []string{"/home/a/.zshrc"}
	if err := writeShimState(ctx, file, st, home); err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(stateBytes(t, home), &doc); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(anyStrings(doc["notified_wrapped"]), []string{"claude"}) || !slices.Equal(anyStrings(doc["declined"]), []string{"/home/a/.zshrc"}) {
		t.Fatalf("typed rewrite dropped a key: %v", doc)
	}
	again, err := AcknowledgeWrapNotice(ctx, WrapNoticeRequest{Providers: []string{"claude"}})
	if err != nil || len(again.Acknowledged) != 0 {
		t.Fatalf("told again: %+v %v", again, err)
	}
}

func TestIntegrationWrapNoticeReorderedOverOwnDefinitionIsOneNotice(t *testing.T) {
	assumeShimLines(t)
	home := t.TempDir()
	t.Setenv("FESTIVAL_HOME", home)
	ctx := context.Background()
	seedPendingState(t, home, "/home/a/.zshrc")
	reordered := func(own bool) IntegrationReport {
		return IntegrationReport{
			Checks:           []IntegrationCheck{{ID: "provider_wrapper", Status: "reordered", Provider: "claude", OwnDefinition: own, Path: "/home/a/.zshrc"}},
			verifiedProfiles: verifiedFor("/home/a/.zshrc"),
		}
	}
	plain := reordered(false)
	plain.attachWrapNotice(home, false)
	if len(plain.NewlyWrapped) != 0 || !slices.Equal(plain.NewlyReordered, []string{"/home/a/.zshrc"}) {
		t.Fatalf("no own definition: %+v", plain)
	}
	r := reordered(true)
	r.attachWrapNotice(home, false)
	if !slices.Equal(r.NewlyWrapped, []string{"claude"}) || !slices.Equal(r.NewlyReordered, []string{"/home/a/.zshrc"}) {
		t.Fatalf("own definition: %+v", r)
	}
	ack, err := AcknowledgeWrapNotice(ctx, WrapNoticeRequest{Providers: r.NewlyWrapped, Files: r.NewlyReordered})
	want := WrapNoticeText([]string{"claude"}, []string{"/home/a/.zshrc"})
	if err != nil || ack.Notice != want || strings.Index(ack.Notice, "moved its line") > strings.Index(ack.Notice, "now starts through obey") {
		t.Fatalf("one notice, moved line first: %q %v", ack.Notice, err)
	}
	later := reordered(false)
	later.Checks[0].Status = "wrapped_custom"
	later.attachWrapNotice(home, false)
	if len(later.NewlyWrapped) != 0 || len(later.NewlyReordered) != 0 {
		t.Fatalf("second launch told again: %+v", later)
	}
}

// requireNoShimState fails when the shim state file holds anything beyond the
// pending Codex flag, which a first repair writes whether or not a shim block
// exists. These tests are about shim-block state.
func requireNoShimState(t *testing.T, path, msg string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	for key := range doc {
		if key != "schema_version" && key != codexHooksPendingKey {
			t.Fatalf("%s: %s", msg, data)
		}
	}
}
