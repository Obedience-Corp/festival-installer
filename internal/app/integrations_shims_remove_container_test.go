//go:build container_fs

package app

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Obedience-Corp/festival-installer/internal/shellsetup"
)

type reordered struct {
	*shimFixture
	late       string
	personLine string
}

// newReordered leaves a profile whose grok is shadowed by the person's later
// PATH line and a shim block that the installer wrote and recorded.
func newReordered(t *testing.T, shell string) reordered {
	t.Helper()
	f := newShimFixture(t, shell, shimObeySupported)
	ctx := context.Background()
	if r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell}); err != nil || !r.Ready {
		t.Fatalf("first repair: %+v %v", r, err)
	}
	late := f.lateBin("grok")
	line := f.pathLine(late)
	f.appendRC(line)
	r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
	if err != nil || providerCheck(t, r, "grok").Status != providerReordered {
		t.Fatalf("control: the reorder repair did not write the block: %+v %v", r, err)
	}
	return reordered{shimFixture: f, late: late, personLine: line}
}

func (f *shimFixture) statePath() string { return filepath.Join(f.managed, shimStateName) }

func (f *shimFixture) state() shimState {
	f.t.Helper()
	_, st, err := readShimState(f.statePath())
	if err != nil {
		f.t.Fatal(err)
	}
	return st
}

func (f *shimFixture) stateKeys() map[string]json.RawMessage {
	f.t.Helper()
	data, err := os.ReadFile(f.statePath())
	if err != nil {
		f.t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		f.t.Fatal(err)
	}
	return raw
}

func (f *shimFixture) read(path string) string {
	f.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func (f *shimFixture) write(path, text string) {
	f.t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *shimFixture) assertNoShimBlock() {
	f.t.Helper()
	for _, path := range f.profiles() {
		if data, err := os.ReadFile(path); err == nil && strings.Contains(string(data), shellsetup.ShimBegin) {
			f.t.Fatalf("%s still holds a shim block", path)
		}
	}
}

func (f *shimFixture) assertNoShims() {
	f.t.Helper()
	if _, err := os.Stat(f.shims); !os.IsNotExist(err) {
		f.t.Fatalf("shim directory remains: %v", err)
	}
	_ = filepath.WalkDir(f.managed, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && hasShimMarker(path) {
			f.t.Fatalf("shim file remains: %s", path)
		}
		return nil
	})
}

func declinedSentence(path string) string {
	return "You removed Festival's provider PATH line from " + path + ". To let Festival keep it first again: `festival setup integrations --enable`. To turn provider wrapping off: `festival setup integrations --disable`."
}

func TestIntegrationShimsDisableRemovesEverything(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newReordered(t, shell)
			ctx := context.Background()
			r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell, Disable: true})
			if err != nil || !r.Disabled {
				t.Fatalf("disable: %+v %v", r, err)
			}
			for _, path := range f.profiles() {
				if text := f.read(path); strings.Contains(text, shellsetup.ShimBegin) || strings.Contains(text, shellsetup.Begin) {
					t.Fatalf("%s keeps a Festival block:\n%s", path, text)
				}
			}
			f.assertNoShims()
			if got := f.resolve("claude"); got != filepath.Join(f.real, "claude") {
				t.Fatalf("claude resolves to %q", got)
			}
			if calls := f.callsMatching("wrap shims remove --dir " + f.shims); len(calls) != 1 {
				t.Fatalf("remove calls %q", calls)
			}
			if len(f.state().Written) != 0 || len(shimChecks(r, "shims", "removed")) != 1 {
				t.Fatalf("state %+v checks %+v", f.state(), r.Checks)
			}
			again, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell, Disable: true})
			if err != nil || again.Changed || len(f.callsMatching("wrap shims remove")) != 1 {
				t.Fatalf("second disable: %+v %v", again, err)
			}
			if _, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell, Enable: true}); err != nil {
				t.Fatal(err)
			}
			after, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if err != nil || !after.Ready || len(f.state().Declined) != 0 {
				t.Fatalf("enable: %+v %v", after, err)
			}
			if c := providerCheck(t, after, "grok"); c.Status != providerReady {
				t.Fatalf("after enable the main block is last, so grok is %+v", c)
			}
		})
	}
}

func TestIntegrationShimsDisableSweepsWithoutObey(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newReordered(t, shell)
			for _, name := range []string{"obey", "obey.base"} {
				if err := os.Remove(filepath.Join(f.bin, name)); err != nil {
					t.Fatal(err)
				}
			}
			notes, mine := filepath.Join(f.shims, "notes.txt"), filepath.Join(f.shims, "mine.sh")
			f.write(notes, "mine\n")
			f.write(mine, "#!/bin/sh\n# my script\n\n\n# obey-wrap-shim v1\n")
			r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: shell, Disable: true})
			if err != nil || !r.Disabled {
				t.Fatalf("disable: %+v %v", r, err)
			}
			for _, name := range providerNames {
				if _, err := os.Stat(f.shimPath(name)); !os.IsNotExist(err) {
					t.Fatalf("shim %s remains: %v", name, err)
				}
			}
			for _, path := range []string{notes, mine} {
				if _, err := os.Stat(path); err != nil {
					t.Fatalf("a file Festival did not write was removed: %v", err)
				}
			}
			removed := shimChecks(r, "shims", "removed")
			if len(removed) != 1 || !strings.Contains(removed[0].Message, "was kept") {
				t.Fatalf("shims check %+v", r.Checks)
			}
			f.assertNoShimBlock()
		})
	}
}

func TestIntegrationShimsNoShellSetupInstallOptOut(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newReordered(t, shell)
			r := integrationAfterInstall(context.Background(), true)
			if r == nil || !r.Disabled {
				t.Fatalf("install opt-out: %+v", r)
			}
			f.assertNoShimBlock()
			f.assertNoShims()
			if len(shimChecks(*r, "shims", "removed")) != 1 {
				t.Fatalf("checks %+v", r.Checks)
			}
		})
	}
}

func TestIntegrationShimsKeepPathOrder(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newReordered(t, shell)
			ctx := context.Background()
			p1 := map[string]string{}
			for _, path := range f.profiles() {
				p1[path] = f.read(path)
			}
			for _, opts := range []IntegrationOptions{{Check: true, KeepPathOrder: true}, {Enable: true, KeepPathOrder: true}, {Disable: true, KeepPathOrder: true}} {
				opts.Shell = shell
				if _, err := ReconcileIntegrations(ctx, opts); err == nil || !strings.Contains(err.Error(), "conflict") {
					t.Fatalf("%+v: %v", opts, err)
				}
				for path, want := range p1 {
					if f.read(path) != want {
						t.Fatalf("%+v changed %s", opts, path)
					}
				}
			}
			r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell, KeepPathOrder: true})
			if err != nil || !r.Ready {
				t.Fatalf("keep-path-order: %+v %v", r, err)
			}
			for path, before := range p1 {
				want, err := shellsetup.MergeMarked(before, shellsetup.ShimBegin, shellsetup.ShimEnd, "")
				if err != nil || f.read(path) != want || strings.Index(want, shellsetup.Begin) != strings.Index(before, shellsetup.Begin) {
					t.Fatalf("%s is not P1 without the shim block:\n%s", path, f.read(path))
				}
			}
			if _, err := os.Stat(f.shimPath("claude")); err != nil {
				t.Fatalf("shims were removed: %v", err)
			}
			keys := f.stateKeys()
			if string(keys["keep_path_order"]) != "true" || keys["written"] != nil {
				t.Fatalf("state %v", keys)
			}
			if c := providerCheck(t, r, "grok"); c.Status != providerShadowed || c.Undo != undoEnable || !strings.Contains(c.Message, "keep your PATH order") {
				t.Fatalf("grok %+v", c)
			}
			kept := f.readRC()
			plain, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if err != nil || plain.Changed || f.readRC() != kept {
				t.Fatalf("plain repair after keep-path-order: %+v %v", plain, err)
			}
			enabled, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell, Enable: true})
			if err != nil || providerCheck(t, enabled, "grok").Status != providerReordered || !strings.HasSuffix(f.readRC(), shellsetup.ShimBlock(shell, f.shims)) {
				t.Fatalf("enable: %+v %v", enabled, err)
			}
			if _, ok := f.stateKeys()["keep_path_order"]; ok {
				t.Fatal("keep_path_order survived --enable")
			}
		})
	}
}

func TestIntegrationShimsDeletedBlockIsNeverReAdded(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newReordered(t, shell)
			ctx := context.Background()
			p2, err := shellsetup.MergeMarked(f.readRC(), shellsetup.ShimBegin, shellsetup.ShimEnd, "")
			if err != nil {
				t.Fatal(err)
			}
			f.writeRCOnly(p2)
			r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if err != nil || !r.Ready || f.readRC() != p2 {
				t.Fatalf("repair 1: %+v %v", r, err)
			}
			st := f.state()
			if !slices.Contains(st.Declined, f.profile) || slices.Contains(st.Written, f.profile) {
				t.Fatalf("state %+v", st)
			}
			g := providerCheck(t, r, "grok")
			if g.Status != providerShadowed || g.Path != f.profile || g.Undo != undoEnable || g.Message != declinedSentence(f.profile) {
				t.Fatalf("grok %+v", g)
			}
			for _, name := range []string{"claude", "codex"} {
				if c := providerCheck(t, r, name); c.Status != providerReady {
					t.Fatalf("%s %+v", name, c)
				}
			}
			state1 := f.read(f.statePath())
			check, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell, Check: true})
			if c := providerCheck(t, check, "grok"); err != nil || c.Status != providerShadowed || c.Repairable || f.read(f.statePath()) != state1 || f.readRC() != p2 {
				t.Fatalf("check: %+v %v", check, err)
			}
			if _, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell}); err != nil || f.read(f.statePath()) != state1 || f.readRC() != p2 {
				t.Fatalf("repair 2 changed state or profile: %v", err)
			}
			enabled, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell, Enable: true})
			if err != nil || providerCheck(t, enabled, "grok").Status != providerReordered || len(f.state().Declined) != 0 || !strings.HasSuffix(f.readRC(), shellsetup.ShimBlock(shell, f.shims)) {
				t.Fatalf("enable: %+v %v", enabled, err)
			}
		})
	}
}

// writeRCOnly replaces the profile without touching the bash login file.
func (f *shimFixture) writeRCOnly(text string) {
	f.t.Helper()
	f.write(f.profile, text)
}

func TestIntegrationShimsDeletedBlockWithoutShadowIsSilent(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newReordered(t, shell)
			text, err := shellsetup.MergeMarked(f.readRC(), shellsetup.ShimBegin, shellsetup.ShimEnd, "")
			if err != nil || !strings.Contains(text, f.personLine) {
				t.Fatalf("person's line missing: %v", err)
			}
			text = strings.Replace(text, f.personLine, "", 1)
			f.writeRCOnly(text)
			r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: shell})
			if err != nil || !r.Ready || f.readRC() != text {
				t.Fatalf("repair: %+v %v", r, err)
			}
			for _, c := range r.Checks {
				if c.Status == providerShadowed || strings.Contains(c.Message, "You removed") {
					t.Fatalf("decline reported without a shadow: %+v", c)
				}
			}
			if c := providerCheck(t, r, "grok"); c.Status != providerReady {
				t.Fatalf("grok %+v", c)
			}
			if !slices.Contains(f.state().Declined, f.profile) {
				t.Fatalf("decline not recorded: %+v", f.state())
			}
		})
	}
}

func TestIntegrationShimsBashDeclinesPerProfile(t *testing.T) {
	f := newReordered(t, "bash")
	login := filepath.Join(f.home, ".bash_profile")
	rc0 := f.read(f.profile)
	cut, err := shellsetup.MergeMarked(f.read(login), shellsetup.ShimBegin, shellsetup.ShimEnd, "")
	if err != nil {
		t.Fatal(err)
	}
	f.write(login, cut)
	r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: "bash"})
	if err != nil || !r.Ready {
		t.Fatalf("repair: %+v %v", r, err)
	}
	if f.read(f.profile) != rc0 || f.read(login) != cut {
		t.Fatal("a profile was rewritten")
	}
	st := f.state()
	if !slices.Contains(st.Declined, login) || slices.Contains(st.Declined, f.profile) || !slices.Contains(st.Written, f.profile) {
		t.Fatalf("state %+v", st)
	}
	if c := providerCheck(t, r, "grok"); c.Status != providerReady {
		t.Fatalf("grok %+v", c)
	}
}

func TestIntegrationShimsUnreadableStateBlocksWrites(t *testing.T) {
	cases := map[string]func(f *shimFixture){
		"not_json":  func(f *shimFixture) { f.write(f.statePath(), "not json") },
		"schema_2":  func(f *shimFixture) { f.write(f.statePath(), `{"schema_version":2}`) },
		"directory": func(f *shimFixture) { mustReplaceWithDir(f.t, f.statePath()) },
	}
	for _, shell := range []string{"bash", "zsh", "fish"} {
		for label, corrupt := range cases {
			t.Run(shell+"/"+label, func(t *testing.T) {
				f := newReordered(t, shell)
				ctx := context.Background()
				corrupt(f.shimFixture)
				stamp := fileStamp(t, f.statePath())
				f.appendRC(f.pathLine(filepath.Join(f.home, "late-bin2")))
				f.provider(filepath.Join(f.home, "late-bin2"), "claude")
				before := f.readRC()
				r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
				if err != nil || !r.Ready || f.readRC() != before || fileStamp(t, f.statePath()) != stamp {
					t.Fatalf("repair with unreadable state: %+v %v", r, err)
				}
				bad := shimChecks(r, "shim_state", "unreadable")
				if len(bad) != 1 || !strings.Contains(bad[0].Message, f.statePath()) {
					t.Fatalf("shim_state check %+v", r.Checks)
				}
				if c := providerCheck(t, r, "claude"); c.Status != providerShadowed || c.Repairable {
					t.Fatalf("claude %+v", c)
				}
				if _, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell, KeepPathOrder: true}); err == nil || !strings.Contains(err.Error(), f.statePath()) {
					t.Fatalf("keep-path-order with unreadable state: %v", err)
				}
				if d, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell, Disable: true}); err != nil || !d.Disabled {
					t.Fatalf("disable: %+v %v", d, err)
				}
				f.assertNoShimBlock()
				f.assertNoShims()
				if fileStamp(t, f.statePath()) != stamp {
					t.Fatal("disable overwrote the unreadable state")
				}
			})
		}
	}
}

func mustReplaceWithDir(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

func dropLine(text, prefix string) string {
	var out []string
	for _, line := range strings.SplitAfter(text, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), prefix) {
			out = append(out, line)
		}
	}
	return strings.Join(out, "")
}

func TestIntegrationShimsMatchedPairBroken(t *testing.T) {
	body := func(f *shimFixture) string {
		lines := strings.Split(strings.TrimSuffix(shellsetup.ShimBlock(f.shell, f.shims), "\n"), "\n")
		return strings.Join(lines[2:len(lines)-1], "\n") + "\n"
	}
	variants := []struct {
		label    string
		damage   func(f *shimFixture, text string) string
		shadowed bool
	}{
		{"begin_deleted", func(_ *shimFixture, text string) string { return dropLine(text, shellsetup.ShimBegin) }, false},
		{"end_deleted", func(_ *shimFixture, text string) string { return dropLine(text, shellsetup.ShimEnd) }, false},
		{"begin_and_body_deleted", func(f *shimFixture, text string) string {
			return strings.Replace(dropLine(text, shellsetup.ShimBegin), body(f), "", 1)
		}, true},
	}
	for _, shell := range []string{"bash", "zsh", "fish"} {
		for _, v := range variants {
			t.Run(shell+"/"+v.label, func(t *testing.T) {
				f := newReordered(t, shell)
				ctx := context.Background()
				damaged := v.damage(f.shimFixture, f.readRC())
				if _, _, err := shellsetup.MarkedAtEnd(damaged, shellsetup.ShimBegin, shellsetup.ShimEnd); err == nil || !strings.Contains(err.Error(), "festival provider shims") {
					t.Fatalf("control: damage not detected: %v", err)
				}
				f.writeRCOnly(damaged)
				r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
				if err != nil || !r.Ready || f.readRC() != damaged || len(shimChecks(r, "profile", "failed")) != 0 {
					t.Fatalf("repair: %+v %v", r, err)
				}
				if !slices.Contains(f.state().Declined, f.profile) {
					t.Fatalf("not declined: %+v", f.state())
				}
				g := providerCheck(t, r, "grok")
				if v.shadowed && (g.Status != providerShadowed || g.Path != f.profile || g.Message != declinedSentence(f.profile)) {
					t.Fatalf("grok %+v", g)
				}
				if !v.shadowed && g.Status != providerReady {
					t.Fatalf("the remaining PATH line still puts the shim first, so grok should be ready: %+v", g)
				}
				d, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell, Disable: true})
				if err != nil || !d.Disabled || len(shimChecks(d, "profile", "unmatched")) == 0 || len(shimChecks(d, "profile", "failed")) != 0 {
					t.Fatalf("disable: %+v %v", d, err)
				}
				for _, c := range d.Checks {
					optOutOK := c.ID == "bridge" || c.ID == "shims" && c.Status == "removed" || c.ID == "profile" && c.Status == "unmatched"
					if !optOutOK && c.Status != "ready" && c.Status != "not_required" && c.Status != "disabled" {
						t.Fatalf("the CLI opt-out would fail on %+v", c)
					}
				}
				want, err := shellsetup.Merge(damaged, "")
				if err != nil || f.readRC() != want {
					t.Fatalf("disable touched the damaged shim lines:\n%s", f.readRC())
				}
			})
		}
		t.Run(shell+"/old_body", func(t *testing.T) {
			f := newReordered(t, shell)
			old := shellsetup.Marked(shellsetup.ShimBegin, shellsetup.ShimEnd, "# an older Festival line\n")
			current := shellsetup.ShimBlock(shell, f.shims)
			f.writeRCOnly(strings.Replace(f.readRC(), current, old, 1))
			r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: shell})
			if err != nil || !r.Ready || len(f.state().Declined) != 0 || !strings.HasSuffix(f.readRC(), current) {
				t.Fatalf("old body: %+v %v\n%s", r, err, f.readRC())
			}
			if c := providerCheck(t, r, "grok"); c.Status != providerReordered {
				t.Fatalf("grok %+v", c)
			}
		})
	}
}

func TestIntegrationShimsReadOnlyProfile(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newReordered(t, shell)
			ctx := context.Background()
			f.provider(filepath.Join(f.home, "late-bin2"), "claude")
			f.appendRC(f.pathLine(filepath.Join(f.home, "late-bin2")))
			if err := os.Chmod(f.profile, 0o400); err != nil {
				t.Fatal(err)
			}
			before := f.readRC()
			r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if err != nil || !r.Ready || f.readRC() != before || len(shimChecks(r, "profile", "failed")) != 0 {
				t.Fatalf("repair: %+v %v", r, err)
			}
			c := providerCheck(t, r, "claude")
			if c.Status != providerShadowed || !strings.Contains(c.Message, f.profile) || !strings.Contains(c.Message, "read-only") {
				t.Fatalf("claude %+v", c)
			}
			check, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell, Check: true})
			if c := providerCheck(t, check, "claude"); err != nil || c.Status != providerShadowed || c.Repairable {
				t.Fatalf("check claude %+v %v", c, err)
			}
		})
	}
}

func TestIntegrationShimsOldObeyAfterShimsRemovesThem(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newReordered(t, shell)
			f.setObey(shimObeyOldExit1)
			r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: shell})
			if err != nil || !r.Ready {
				t.Fatalf("repair: %+v %v", r, err)
			}
			f.assertNoShims()
			f.assertNoShimBlock()
			assertShimsUnavailable(t, r)
			if !strings.Contains(string(f.helperBytes()), "command obey wrap claude") || len(f.state().Written) != 0 {
				t.Fatalf("helper or state: %+v", f.state())
			}
		})
	}
}

func TestIntegrationShimsObeyGoneRemovesShimsAndBlock(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newReordered(t, shell)
			ctx := context.Background()
			for _, name := range []string{"obey", "obey.base"} {
				if err := os.Remove(filepath.Join(f.bin, name)); err != nil {
					t.Fatal(err)
				}
			}
			r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell})
			if err != nil || !r.Ready || len(shimChecks(r, "wrapper", "not_required")) != 1 {
				t.Fatalf("repair without obey: %+v %v", r, err)
			}
			f.assertNoShims()
			f.assertNoShimBlock()
			if !strings.Contains(f.readRC(), shellsetup.Begin) {
				t.Fatal("main block removed while camp and fest remain")
			}
			for _, name := range []string{"camp", "fest"} {
				if err := os.Remove(filepath.Join(f.bin, name)); err != nil {
					t.Fatal(err)
				}
			}
			if r, err := ReconcileIntegrations(ctx, IntegrationOptions{Shell: shell}); err != nil || !r.Ready {
				t.Fatalf("repair without tools: %+v %v", r, err)
			}
			for _, path := range f.profiles() {
				if text, err := os.ReadFile(path); err == nil && (strings.Contains(string(text), shellsetup.Begin) || strings.Contains(string(text), shellsetup.ShimBegin)) {
					t.Fatalf("%s keeps a Festival block", path)
				}
			}
		})
	}
}
