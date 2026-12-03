package app

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	errpkg "github.com/Obedience-Corp/festival-installer/internal/errors"
)

func wrapCheck(provider, status string, own, timedOut bool, path string) IntegrationCheck {
	return IntegrationCheck{ID: "provider_wrapper", Status: status, Provider: provider, OwnDefinition: own, TimedOut: timedOut, Path: path}
}

func TestWrapNoticeWrappedProvidersKeepsOnlyWrappedCustom(t *testing.T) {
	checks := []IntegrationCheck{
		wrapCheck("codex", "wrapped_custom", true, false, "/bin/zsh"),
		wrapCheck("claude", "wrapped_custom", true, false, "/bin/zsh"),
		wrapCheck("claude", "wrapped_custom", true, false, "/bin/bash"),
		wrapCheck("grok", "reordered", true, false, "/home/a/.zshrc"),
		wrapCheck("other", "reordered", false, false, "/home/a/.zshrc"),
		wrapCheck("claude", "ready", false, false, "/bin/zsh"),
		wrapCheck("codex", "absolute_path", true, false, "/bin/zsh"),
		wrapCheck("../x", "wrapped_custom", true, false, "/bin/zsh"),
		{ID: "bridge", Status: "wrapped_custom", Provider: "grok"},
	}
	want := []string{"claude", "codex", "grok"}
	if got := wrappedProviders(checks); !reflect.DeepEqual(got, want) {
		t.Fatalf("wrappedProviders = %v, want %v", got, want)
	}
	if got := wrappedProviders([]IntegrationCheck{wrapCheck("grok", "reordered", false, false, "/home/a/.zshrc")}); got != nil {
		t.Fatalf("reordered without an own definition counted: %v", got)
	}
}

func TestWrapNoticeNewlyWrappedSubtractsTold(t *testing.T) {
	assumeShimLines(t)
	checks := []IntegrationCheck{
		wrapCheck("claude", "wrapped_custom", true, false, ""),
		wrapCheck("codex", "wrapped_custom", true, false, ""),
	}
	if got := newlyWrapped(checks, []string{"claude"}); !reflect.DeepEqual(got, []string{"codex"}) {
		t.Fatalf("told claude: got %v", got)
	}
	if got := newlyWrapped(checks, []string{"claude", "codex", "grok"}); got != nil {
		t.Fatalf("told all: got %v", got)
	}
	r := IntegrationReport{verifiedProfiles: []shellProfiles{{Profiles: []string{"/home/a/.zshrc"}, Verified: true}}}
	pending := []string{"/home/a/.zshrc"}
	if got := without(r.listableReordered(pending), []string{"/home/a/.zshrc"}); got != nil {
		t.Fatalf("told file still pending: %v", got)
	}
	if got := without(r.listableReordered(pending), nil); !reflect.DeepEqual(got, pending) {
		t.Fatalf("untold file: got %v", got)
	}
}

func TestWrapNoticeUnverifiedChecksNeverCount(t *testing.T) {
	const rc = "/home/a/.zshrc"
	rows := []struct {
		name  string
		check IntegrationCheck
	}{
		{"partial bash result wrapped_custom", wrapCheck("claude", "wrapped_custom", true, true, rc)},
		{"moved block whose re-probe ran out of time", wrapCheck("claude", "reordered", true, true, rc)},
		{"probe that never finished", wrapCheck("claude", "failed", true, true, rc)},
		{"unclassified own definition", wrapCheck("claude", "unclassified", true, false, rc)},
		{"absolute_path own definition", wrapCheck("claude", "absolute_path", true, false, rc)},
		{"shadowed own definition", wrapCheck("claude", "shadowed", true, false, rc)},
		{"shims_unavailable unsupported_path", IntegrationCheck{ID: "provider_wrapper", Status: "shims_unavailable", Provider: "claude", Cause: "unsupported_path", Path: rc}},
		{"shims_unavailable shims_refused", IntegrationCheck{ID: "provider_wrapper", Status: "shims_unavailable", Provider: "claude", Cause: "shims_refused", Path: rc}},
		{"ready", wrapCheck("claude", "ready", false, false, rc)},
		{"not_installed", wrapCheck("claude", "not_installed", false, false, rc)},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			checks := []IntegrationCheck{row.check}
			if got := wrappedProviders(checks); got != nil {
				t.Errorf("wrappedProviders = %v", got)
			}
		})
	}
	t.Run("stale shims report no provider_wrapper check", func(t *testing.T) {
		checks := []IntegrationCheck{{ID: "shims", Status: "stale"}}
		if wrappedProviders(checks) != nil {
			t.Fatal("a stale shims report produced pending names")
		}
	})
}

func TestWrapNoticeListableReorderedRejectsBadPathsAndUnverifiedShells(t *testing.T) {
	assumeShimLines(t)
	pending := []string{"relative", "/home/a/`x`", "/home/a/\x1b[31m", "/" + strings.Repeat("a", 5000), "/home/a/.zshrc", "/home/a/.bashrc", "/home/a/.profile"}
	r := IntegrationReport{verifiedProfiles: []shellProfiles{
		{Profiles: []string{"relative", "/home/a/`x`", "/home/a/\x1b[31m", "/" + strings.Repeat("a", 5000), "/home/a/.zshrc"}, Verified: true},
		{Profiles: []string{"/home/a/.bashrc"}, Verified: false},
	}}
	if got := r.listableReordered(pending); !reflect.DeepEqual(got, []string{"/home/a/.zshrc"}) {
		t.Fatalf("listableReordered = %v", got)
	}
}

func TestWrapNoticeTextExact(t *testing.T) {
	const off = "To turn this off: Settings > System > Terminal integration, or `festival setup integrations --disable`."
	const undo = "To undo only the moved line: `festival setup integrations --keep-path-order`. To turn wrapping off: Settings > System > Terminal integration, or `festival setup integrations --disable`."
	const moved = "Festival moved its line in `/home/u/.zshrc` so your provider commands start through obey first."
	const one = "`claude` now starts through obey so it can be sent to from the app. Your own `claude` function or alias still runs."
	rows := []struct {
		name      string
		providers []string
		files     []string
		want      string
	}{
		{"one provider", []string{"claude"}, nil, strings.Join([]string{one, off}, "\n")},
		{"two providers", []string{"claude", "codex"}, nil, strings.Join([]string{"`claude` and `codex` now start through obey so they can be sent to from the app. Your own functions and aliases still run.", off}, "\n")},
		{"one file", nil, []string{"/home/u/.zshrc"}, strings.Join([]string{moved, undo}, "\n")},
		{"provider and file", []string{"claude"}, []string{"/home/u/.zshrc"}, strings.Join([]string{moved, one, undo}, "\n")},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			got := WrapNoticeText(row.providers, row.files)
			if got != row.want {
				t.Fatalf("text:\n%s\nwant:\n%s", got, row.want)
			}
			if n := strings.Count(got, "--disable"); n != 1 {
				t.Errorf("--disable appears %d times", n)
			}
			wantUndo := 0
			if len(row.files) > 0 {
				wantUndo = 1
			}
			if n := strings.Count(got, "--keep-path-order"); n != wantUndo {
				t.Errorf("--keep-path-order appears %d times, want %d", n, wantUndo)
			}
			lower := strings.ToLower(got)
			for _, bad := range []string{"campaign", "camp ", "cursor", "copilot"} {
				if strings.Contains(lower, bad) {
					t.Errorf("text names %q", bad)
				}
			}
		})
	}
}

func TestWrapNoticeTextFitsTheLimit(t *testing.T) {
	var shorts []string
	for i := 0; i < 200; i++ {
		shorts = append(shorts, "/home/u/.p"+strings.Repeat("x", i%7)+string(rune('a'+i%26))+strings.Repeat("y", i/26))
	}
	var tens []string
	for i := 0; i < 10; i++ {
		tens = append(tens, "/"+strings.Repeat(string(rune('a'+i)), 299))
	}
	rows := []struct {
		name  string
		files []string
	}{
		{"one 4096 path", []string{"/" + strings.Repeat("a", 4095)}},
		{"ten 300 paths", tens},
		{"200 short paths", shorts},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			got := WrapNoticeText([]string{"claude", "codex", "grok"}, row.files)
			if n := utf8.RuneCountInString(got); n > wrapNoticeMaxText {
				t.Fatalf("text is %d characters, limit %d", n, wrapNoticeMaxText)
			}
			for _, line := range strings.Split(got, "\n")[:1] {
				for _, field := range strings.Split(line, "`") {
					if utf8.RuneCountInString(field) > wrapNoticeShownPath+3 && strings.HasPrefix(field, "...") {
						t.Errorf("shown path has %d characters", utf8.RuneCountInString(field))
					}
				}
			}
		})
	}
	many := WrapNoticeText(nil, shorts)
	first := strings.Split(many, "\n")[0]
	if !strings.Contains(first, " more files") || strings.Count(first, "`") >= 2*len(shorts) {
		t.Fatalf("many paths were not counted: %q", first)
	}
	if strings.Contains(first, "`"+"1") || strings.Contains(first, " more files`") {
		t.Fatalf("the count is quoted: %q", first)
	}
	long := WrapNoticeText(nil, []string{"/" + strings.Repeat("a", 4095)})
	if strings.Contains(long, strings.Repeat("a", wrapNoticeShownPath+1)) {
		t.Fatal("a 4096-character path was shown whole")
	}
}

func TestWrapNoticeNormalizeProviders(t *testing.T) {
	got, err := normalizeWrapProviders([]string{"grok", "claude", "grok"})
	if err != nil || !reflect.DeepEqual(got, []string{"claude", "grok"}) {
		t.Fatalf("got %v, %v", got, err)
	}
	if _, err := normalizeWrapProviders([]string{"claude", "gemini"}); errpkg.Code(err) != "E_WRAP_NOTICE_PROVIDER" {
		t.Fatalf("unknown provider: %v", err)
	}
}

func TestWrapNoticeNormalizeFiles(t *testing.T) {
	got, err := normalizeWrapFiles([]string{"/b/.zshrc", "/a/.zshrc", "/b/.zshrc"})
	if err != nil || !reflect.DeepEqual(got, []string{"/a/.zshrc", "/b/.zshrc"}) {
		t.Fatalf("got %v, %v", got, err)
	}
	for _, bad := range []string{"relative", "/a/`b`", "/a/\nb", ""} {
		if _, err := normalizeWrapFiles([]string{bad}); errpkg.Code(err) != "E_WRAP_NOTICE_FILE" {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestWrapNoticeRecordPendingNamesEveryFileAndRefusesWhatItCannotHold(t *testing.T) {
	var st shimState
	r := IntegrationReport{}
	r.recordPendingReorder(&st, "/home/a/.bashrc")
	r.recordPendingReorder(&st, "/home/a/.bash_profile")
	if !reflect.DeepEqual(st.PendingReordered, []string{"/home/a/.bashrc", "/home/a/.bash_profile"}) || r.reorderUnrecorded {
		t.Fatalf("every moved file must be pending: %+v %+v", st, r)
	}
	for _, path := range []string{"/home/a/`x`", "relative", "/home/a/\x1b[31m"} {
		r := IntegrationReport{shimLineMoved: true}
		r.recordPendingReorder(&shimState{}, path)
		r.foldShimLineMove(true)
		if r.ReorderOnly {
			t.Errorf("%q: a path the notice cannot carry must not silence the toast", path)
		}
	}
	bad := shimState{extra: map[string]json.RawMessage{notifiedReorderedKey: json.RawMessage(`"x"`)}}
	r = IntegrationReport{shimLineMoved: true}
	r.recordPendingReorder(&bad, "/home/a/.zshrc")
	r.foldShimLineMove(true)
	if r.ReorderOnly || len(bad.PendingReordered) != 0 {
		t.Errorf("an unreadable notified_reordered must not record or silence: %+v %+v", r, bad)
	}
	ok := IntegrationReport{shimLineMoved: true}
	ok.recordPendingReorder(&shimState{}, "/home/a/.zshrc")
	ok.foldShimLineMove(true)
	if !ok.ReorderOnly {
		t.Error("a recorded move with no other change is reorder_only")
	}
	changed := IntegrationReport{shimLineMoved: true, Changed: true}
	changed.recordPendingReorder(&shimState{}, "/home/a/.zshrc")
	changed.foldShimLineMove(true)
	if changed.ReorderOnly {
		t.Error("a move with another change is not reorder_only")
	}
}

// assumeShimLines stands in for the startup files of the synthetic paths some
// tests use; the tests that read real files do not call it.
func assumeShimLines(t *testing.T) {
	t.Helper()
	saved := holdsShimLine
	holdsShimLine = func(string) bool { return true }
	t.Cleanup(func() { holdsShimLine = saved })
}
