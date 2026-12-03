//go:build !windows && container_fs

package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Obedience-Corp/festival-installer/internal/shellsetup"
)

func pendingInState(t *testing.T, managed string) []string {
	t.Helper()
	var doc struct {
		Pending []string `json:"pending_reordered"`
	}
	if err := json.Unmarshal(stateBytes(t, managed), &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Pending
}

// movedFiles is every file a repair writes for the fixture's shell, sorted:
// bash has a login file and an rc file.
func (f *shimFixture) movedFiles() []string {
	files := []string{f.profile}
	if f.shell == "bash" {
		files = append(files, filepath.Join(f.home, ".bash_profile"))
	}
	slices.Sort(files)
	return files
}

func sorted(values []string) []string {
	out := slices.Clone(values)
	slices.Sort(out)
	return out
}

func movedFixture(t *testing.T, shell string) *shimFixture {
	t.Helper()
	f := newShimFixture(t, shell, shimObeySupported)
	repairOK(t, shell)
	f.appendRC(f.pathLine(f.lateBin("grok")))
	return f
}

func TestIntegrationWrapNoticePendingSurvivesRepairsWithoutAck(t *testing.T) {
	for _, shell := range []string{"bash", "zsh"} {
		t.Run(shell, func(t *testing.T) {
			f := movedFixture(t, shell)
			ctx := context.Background()
			moved := repairOK(t, shell)
			if g := providerCheck(t, moved, "grok"); g.Status != providerReordered {
				t.Fatalf("premise: grok %+v", g)
			}
			if !slices.Equal(moved.NewlyReordered, f.movedFiles()) || !moved.ReorderOnly {
				t.Fatalf("the move: %v reorder_only=%v", moved.NewlyReordered, moved.ReorderOnly)
			}
			if got := pendingInState(t, f.managed); !slices.Equal(sorted(got), f.movedFiles()) {
				t.Fatalf("pending_reordered in shim-state.json: %v", got)
			}
			second := repairOK(t, shell)
			if g := providerCheck(t, second, "grok"); g.Status == providerReordered {
				t.Fatalf("premise: the second repair reordered again: %+v", g)
			}
			if !slices.Equal(second.NewlyReordered, f.movedFiles()) {
				t.Fatalf("a second repair with no ack lost the file: %v", second.NewlyReordered)
			}
			check, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell, Check: true})
			if err != nil || !slices.Equal(check.NewlyReordered, f.movedFiles()) {
				t.Fatalf("--check: %v %v", check.NewlyReordered, err)
			}
			ack, err := AcknowledgeWrapNotice(ctx, WrapNoticeRequest{Files: second.NewlyReordered})
			if err != nil || !slices.Equal(ack.Reordered, f.movedFiles()) {
				t.Fatalf("ack: %+v %v", ack, err)
			}
			if got := pendingInState(t, f.managed); len(got) != 0 {
				t.Fatalf("the ack left the file pending: %v", got)
			}
			if r := repairOK(t, shell); len(r.NewlyReordered) != 0 {
				t.Fatalf("told file listed again: %v", r.NewlyReordered)
			}
		})
	}
}

func TestIntegrationWrapNoticeMoveInsideUpdateIsTold(t *testing.T) {
	f := movedFixture(t, "zsh")
	ctx := context.Background()
	update := integrationAfterInstall(ctx, false)
	if g := providerCheck(t, *update, "grok"); g.Status != providerReordered || !update.ReorderOnly {
		t.Fatalf("premise: the update's repair did not make the move: %+v", update)
	}
	r := repairOK(t, "zsh")
	if !slices.Equal(r.NewlyReordered, f.movedFiles()) {
		t.Fatalf("setup integrations --json after a move inside update lost the file: %v", r.NewlyReordered)
	}
}

func TestIntegrationWrapNoticeLateErrorKeepsTheFilePending(t *testing.T) {
	boom := errors.New("forced late write failure")
	f := movedFixture(t, "zsh")
	ctx := context.Background()
	saved := writeIntegrationSettings
	t.Cleanup(func() { writeIntegrationSettings = saved })
	writeIntegrationSettings = func(context.Context, shellsetup.File, []byte, string) (bool, error) { return false, boom }
	r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "zsh"})
	if !errors.Is(err, boom) || r.ReorderOnly {
		t.Fatalf("premise: %+v %v", r, err)
	}
	if got := pendingInState(t, f.managed); !slices.Equal(sorted(got), f.movedFiles()) {
		t.Fatalf("a repair that moved the line and then failed left pending_reordered = %v", got)
	}
	writeIntegrationSettings = saved
	if next := repairOK(t, "zsh"); !slices.Equal(next.NewlyReordered, f.movedFiles()) {
		t.Fatalf("the next repair did not list the file: %v", next.NewlyReordered)
	}
}

func TestIntegrationWrapNoticeStateWriteFailureIsNotSilenced(t *testing.T) {
	boom := errors.New("forced state write failure")
	movedFixture(t, "zsh")
	saved := writeProviderShimState
	t.Cleanup(func() { writeProviderShimState = saved })
	writeProviderShimState = func(context.Context, shellsetup.File, shimState, string) error { return boom }
	r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: "zsh"})
	if !errors.Is(err, boom) || r.ReorderOnly || !r.Changed {
		t.Fatalf("a move that could not be recorded must not be silent: %+v %v", r, err)
	}
}

func TestIntegrationWrapNoticeTimedOutMoveStaysPendingUntilVerified(t *testing.T) {
	f := newShimFixture(t, "bash", shimObeySupported)
	repairOK(t, "bash")
	f.appendRC(f.pathLine(f.lateBin("grok")))
	var cancelPhase context.CancelFunc
	starts := 0
	savedPhase, savedHook := newShimPhase, beforeProbeStart
	t.Cleanup(func() { newShimPhase, beforeProbeStart = savedPhase, savedHook })
	newShimPhase = func(ctx context.Context, _ bool) (context.Context, context.CancelFunc) {
		phase, cancel := context.WithCancel(ctx)
		cancelPhase = cancel
		return phase, cancel
	}
	beforeProbeStart = func(string) {
		starts++
		if starts == 3 {
			cancelPhase()
		}
	}
	timed := repairOK(t, "bash")
	if c := providerCheck(t, timed, "grok"); !c.TimedOut {
		t.Fatalf("premise: the re-probe did not time out: %+v", c)
	}
	if len(timed.NewlyReordered) != 0 {
		t.Fatalf("an unverified move was listed: %v", timed.NewlyReordered)
	}
	if timed.ReorderOnly {
		t.Fatal("a move that is pending but not listable must not be silent: reorder_only must be false so today's toast shows")
	}
	if got := pendingInState(t, f.managed); !slices.Equal(sorted(got), f.movedFiles()) {
		t.Fatalf("the unverified move was not kept pending: %v", got)
	}
	newShimPhase, beforeProbeStart = savedPhase, savedHook
	next := repairOK(t, "bash")
	if !slices.Equal(next.NewlyReordered, f.movedFiles()) {
		t.Fatalf("the next verified report did not list the file: %v", next.NewlyReordered)
	}
}

func TestIntegrationWrapNoticeShadowedAgainIsNotListed(t *testing.T) {
	f := movedFixture(t, "zsh")
	moved := repairOK(t, "zsh")
	if !slices.Equal(moved.NewlyReordered, f.movedFiles()) {
		t.Fatalf("premise: %v", moved.NewlyReordered)
	}
	other := filepath.Join(f.home, "late-bin2")
	f.provider(other, "claude")
	f.appendRC(f.pathLine(other))
	if err := os.Chmod(f.profile, 0o400); err != nil {
		t.Fatal(err)
	}
	r := repairOK(t, "zsh")
	if c := providerCheck(t, r, "claude"); c.Status != providerShadowed {
		t.Fatalf("premise: claude %+v", c)
	}
	if len(r.NewlyReordered) != 0 {
		t.Fatalf("listed while a provider is shadowed again: %v", r.NewlyReordered)
	}
	if got := pendingInState(t, f.managed); !slices.Equal(sorted(got), f.movedFiles()) {
		t.Fatalf("pending dropped: %v", got)
	}
	if err := os.Chmod(f.profile, 0o600); err != nil {
		t.Fatal(err)
	}
	if next := repairOK(t, "zsh"); !slices.Equal(next.NewlyReordered, f.movedFiles()) {
		t.Fatalf("the first verified report did not list the file: %v", next.NewlyReordered)
	}
}

func TestIntegrationWrapNoticeKeepPathOrderAndDisableClearPending(t *testing.T) {
	for _, opt := range []string{"keep-path-order", "disable"} {
		t.Run(opt, func(t *testing.T) {
			f := movedFixture(t, "zsh")
			ctx := context.Background()
			moved := repairOK(t, "zsh")
			var doc map[string]json.RawMessage
			if err := json.Unmarshal(stateBytes(t, f.managed), &doc); err != nil {
				t.Fatal(err)
			}
			doc["notified_reordered"] = json.RawMessage(`["/home/other/.profile"]`)
			seeded, _ := json.Marshal(doc)
			if err := os.WriteFile(filepath.Join(f.managed, "shim-state.json"), seeded, 0o600); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(moved.NewlyReordered, f.movedFiles()) {
				t.Fatalf("premise: %v", moved.NewlyReordered)
			}
			opts := IntegrationOptions{Shell: "zsh", KeepPathOrder: opt == "keep-path-order", Disable: opt == "disable"}
			if _, err := ReconcileIntegrations(ctx, opts); err != nil {
				t.Fatal(err)
			}
			if got := pendingInState(t, f.managed); len(got) != 0 {
				t.Fatalf("--%s left %v pending", opt, got)
			}
			if got := string(stateBytes(t, f.managed)); !strings.Contains(got, "/home/other/.profile") {
				t.Fatalf("--%s touched notified_reordered: %s", opt, got)
			}
		})
	}
}

func TestIntegrationWrapNoticeUnusableStateRecordsNothing(t *testing.T) {
	f := movedFixture(t, "zsh")
	statePath := filepath.Join(f.managed, "shim-state.json")
	bad := `{"schema_version":1,"written":"x"}`
	if err := os.WriteFile(statePath, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	before := f.readRC()
	r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: "zsh"})
	if err != nil {
		t.Fatal(err)
	}
	if f.readRC() != before || len(r.NewlyReordered) != 0 || r.ReorderOnly {
		t.Fatalf("an unusable state file moved a line or listed a file: %+v", r)
	}
	if after, _ := os.ReadFile(statePath); string(after) != bad {
		t.Fatalf("the state file was rewritten: %s", after)
	}
}

func TestIntegrationWrapNoticeAbsolutePathProviderStillLists(t *testing.T) {
	f := newShimFixture(t, "zsh", shimObeySupported)
	f.writeRC(f.pathLine(f.real) + "alias claude=\"" + filepath.Join(f.real, "claude") + "\"\n")
	ctx := context.Background()
	if _, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "zsh"}); err != nil {
		t.Fatal(err)
	}
	f.appendRC(f.pathLine(f.lateBin("grok")))
	r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "zsh"})
	if err != nil {
		t.Fatal(err)
	}
	if c := providerCheck(t, r, "claude"); c.Status != providerAbsolute {
		t.Fatalf("premise: claude %+v", c)
	}
	if g := providerCheck(t, r, "grok"); g.Status != providerReordered {
		t.Fatalf("premise: grok %+v", g)
	}
	if !r.ReorderOnly || !slices.Equal(r.NewlyReordered, f.movedFiles()) {
		t.Fatalf("a steady absolute_path provider hides the move: reorder_only=%v listed=%v", r.ReorderOnly, r.NewlyReordered)
	}
	again, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "zsh"})
	if err != nil || !slices.Equal(again.NewlyReordered, f.movedFiles()) {
		t.Fatalf("the file must stay listed until told: %v %v", again.NewlyReordered, err)
	}
}

func TestIntegrationWrapNoticeCancelledRunStillRecordsTheMove(t *testing.T) {
	f := movedFixture(t, "zsh")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	starts := 0
	saved := beforeProbeStart
	t.Cleanup(func() { beforeProbeStart = saved })
	beforeProbeStart = func(string) {
		starts++
		if starts == 2 {
			cancel()
		}
	}
	r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "zsh"})
	if err == nil || r.ReorderOnly {
		t.Fatalf("premise: the cancelled run must return its error and not claim reorder_only: %+v %v", r, err)
	}
	if !strings.Contains(f.readRC(), shellsetup.ShimBlock("zsh", f.shims)) {
		t.Fatal("premise: the line was not written before the cancellation")
	}
	if got := pendingInState(t, f.managed); !slices.Equal(got, f.movedFiles()) {
		t.Fatalf("a cancelled run lost the moved file: %v", got)
	}
	beforeProbeStart = saved
	if next := repairOK(t, "zsh"); !slices.Equal(next.NewlyReordered, f.movedFiles()) {
		t.Fatalf("the next report did not list it: %v", next.NewlyReordered)
	}
}

func TestIntegrationWrapNoticeAckIgnoresAFileThatIsNotPending(t *testing.T) {
	f := movedFixture(t, "zsh")
	ctx := context.Background()
	repairOK(t, "zsh")
	if _, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "zsh", KeepPathOrder: true}); err != nil {
		t.Fatal(err)
	}
	ack, err := AcknowledgeWrapNotice(ctx, WrapNoticeRequest{Files: f.movedFiles()})
	if err != nil || len(ack.Reordered) != 0 || ack.Notice != "" {
		t.Fatalf("an ack after --keep-path-order told about a line that is gone: %+v %v", ack, err)
	}
	if got := string(stateBytes(t, f.managed)); strings.Contains(got, "notified_reordered") {
		t.Fatalf("a file that was not pending was recorded as told: %s", got)
	}
}

func TestIntegrationWrapNoticeStalePendingFileIsNotListedAndIsDropped(t *testing.T) {
	f := movedFixture(t, "zsh")
	ctx := context.Background()
	moved := repairOK(t, "zsh")
	if !slices.Equal(moved.NewlyReordered, f.movedFiles()) {
		t.Fatalf("premise: %v", moved.NewlyReordered)
	}
	// A release without pending_reordered removes Festival's line and leaves
	// the pending entry (and its own record of the file) behind.
	block := shellsetup.ShimBlock("zsh", f.shims)
	if !strings.Contains(f.readRC(), block) {
		t.Fatal("premise: the block is not in the profile")
	}
	f.writeRC(strings.Replace(f.readRC(), block, "", 1))
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(stateBytes(t, f.managed), &doc); err != nil {
		t.Fatal(err)
	}
	delete(doc, "written")
	doc["declined"], _ = json.Marshal(f.movedFiles())
	raw, _ := json.Marshal(doc)
	if err := os.WriteFile(filepath.Join(f.managed, "shim-state.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	check, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "zsh", Check: true})
	if err != nil || len(check.NewlyReordered) != 0 {
		t.Fatalf("--check listed a file that no longer holds the line: %v %v", check.NewlyReordered, err)
	}
	if got := pendingInState(t, f.managed); !slices.Equal(got, f.movedFiles()) {
		t.Fatalf("--check must only skip the file, not drop it: %v", got)
	}
	repair, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: "zsh", KeepPathOrder: false})
	if err != nil || len(repair.NewlyReordered) != 0 {
		t.Fatalf("the repair listed a file that no longer holds the line: %v %v", repair.NewlyReordered, err)
	}
	if got := pendingInState(t, f.managed); len(got) != 0 {
		t.Fatalf("a writing repair did not drop the stale file: %v", got)
	}
	ack, err := AcknowledgeWrapNotice(ctx, WrapNoticeRequest{Files: f.movedFiles()})
	if err != nil || len(ack.Reordered) != 0 {
		t.Fatalf("a stale file was acknowledged: %+v %v", ack, err)
	}
}

func TestIntegrationWrapNoticeListingNeedsTheLineOnDisk(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FESTIVAL_HOME", home)
	with := filepath.Join(home, ".with")
	without := filepath.Join(home, ".without")
	block := shellsetup.ShimBlock("zsh", filepath.Join(home, "shims"))
	if err := os.WriteFile(with, []byte("export A=1\n"+block), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(without, []byte("export A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := IntegrationReport{verifiedProfiles: verifiedFor(with, without)}
	if got := r.listableReordered([]string{with, without}); !slices.Equal(got, []string{with}) {
		t.Fatalf("listable = %v, want only the file that holds the line", got)
	}
}

func TestIntegrationWrapNoticeReorderOnlyNeedsEveryMovedFileTold(t *testing.T) {
	assumeShimLines(t)
	const told, fresh = "/home/a/.zshrc", "/home/a/.bashrc"
	rows := []struct {
		name     string
		verified bool
		moved    []string
		pending  []string
		notified string
		want     bool
	}{
		{"moved file listed in this report", true, []string{fresh}, []string{fresh}, "", true},
		{"moved file pending but its shell is shadowed, failed or timed out", false, []string{fresh}, []string{fresh}, "", false},
		{"moved file already told, shell unverified", false, []string{told}, nil, told, true},
		{"one told, one pending and unlisted", false, []string{told, fresh}, []string{fresh}, told, false},
		{"one told, one listed", true, []string{told, fresh}, []string{fresh}, told, true},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("FESTIVAL_HOME", home)
			doc := map[string]any{"schema_version": 1, "pending_reordered": row.pending}
			if row.notified != "" {
				doc["notified_reordered"] = []string{row.notified}
			}
			raw, _ := json.Marshal(doc)
			if err := os.WriteFile(filepath.Join(home, "shim-state.json"), raw, 0o600); err != nil {
				t.Fatal(err)
			}
			r := IntegrationReport{shimLineMoved: true, movedFiles: row.moved, verifiedProfiles: []shellProfiles{{Profiles: row.moved, Verified: row.verified}}}
			r.foldShimLineMove(true)
			if !r.ReorderOnly {
				t.Fatal("premise: the fold says reorder_only")
			}
			r.attachWrapNotice(home, false)
			if r.ReorderOnly != row.want {
				t.Fatalf("reorder_only = %v, want %v (listed %v)", r.ReorderOnly, row.want, r.NewlyReordered)
			}
		})
	}
}
