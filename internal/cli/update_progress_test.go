package cli

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Obedience-Corp/festival-installer/internal/app"
	"github.com/Obedience-Corp/festival-installer/internal/tui/theme"
)

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func (l *lockedBuffer) Len() int { return len(l.String()) }

func fixedSize(w, h int) func() (int, int) { return func() (int, int) { return w, h } }

func TestChooseProgressMode(t *testing.T) {
	tests := []struct {
		name     string
		asJSON   bool
		terminal bool
		term     string
		want     progressMode
	}{
		{"json on a terminal stays silent", true, true, "xterm-256color", progressOff},
		{"piped stderr stays silent", false, false, "xterm-256color", progressOff},
		{"terminal draws live", false, true, "xterm-256color", progressLive},
		{"dumb terminal gets plain lines", false, true, "dumb", progressPlain},
	}
	for _, tc := range tests {
		if got := chooseProgressMode(tc.asJSON, tc.terminal, tc.term); got != tc.want {
			t.Errorf("%s: mode = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestLiveProgressShowsSomethingBeforeAnyEvent(t *testing.T) {
	var buf lockedBuffer
	l := newLiveProgress(&buf, theme.New(), fixedSize(100, 40), true)
	defer l.Stop()
	if !strings.Contains(buf.String(), "checking for updates") {
		t.Fatalf("first frame must say what is happening, got %q", buf.String())
	}
}

func TestLiveProgressFollowsEventsAndKeepsPercentWhenUnknown(t *testing.T) {
	var buf lockedBuffer
	l := newLiveProgress(&buf, theme.New(), fixedSize(100, 40), true)
	defer l.Stop()

	l.Report(app.ProgressEvent{Stage: "download", Percent: 0.5, Message: "fetching camp"})
	frame := lastFrame(buf.String())
	for _, want := range []string{"downloading", "fetching camp", "50%"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("frame after download event lacks %q:\n%q", want, frame)
		}
	}

	l.Report(app.ProgressEvent{Stage: "verify", Percent: -1, Message: "checking signature"})
	frame = lastFrame(buf.String())
	if !strings.Contains(frame, "verifying") || !strings.Contains(frame, "50%") {
		t.Fatalf("unknown percent must keep the last known value:\n%q", frame)
	}
}

func TestLiveProgressStopRemovesTheDisplayAndRestoresTheCursor(t *testing.T) {
	var buf lockedBuffer
	l := newLiveProgress(&buf, theme.New(), fixedSize(100, 40), true)
	l.Report(app.ProgressEvent{Stage: "activate", Percent: 0.9, Message: "installing"})
	l.Stop()
	l.Stop() // second call is a no-op

	out := buf.String()
	if !strings.HasSuffix(out, "\x1b[J\x1b[?25h") {
		t.Fatalf("stop must clear the block and show the cursor, tail: %q", out[max(0, len(out)-40):])
	}
	if l.drawn != 0 {
		t.Fatalf("nothing should be left drawn, drawn=%d", l.drawn)
	}
	before := buf.Len()
	l.Report(app.ProgressEvent{Stage: "done", Percent: 1})
	if buf.Len() != before {
		t.Fatal("a late event after Stop must not draw")
	}
}

func TestLiveProgressWriteGoesAboveTheDisplay(t *testing.T) {
	var buf lockedBuffer
	l := newLiveProgress(&buf, theme.New(), fixedSize(100, 40), true)
	defer l.Stop()
	before := len(buf.String())
	if _, err := l.Write([]byte("WARNING: unsigned source")); err != nil {
		t.Fatal(err)
	}
	added := buf.String()[before:]
	warn := strings.Index(added, "WARNING: unsigned source\n")
	redraw := strings.LastIndex(added, "checking for updates")
	if warn < 0 || redraw < warn {
		t.Fatalf("warning must be written first, then the display redrawn:\n%q", added)
	}
}

func TestLiveProgressFallsBackToOneLineOnASmallTerminal(t *testing.T) {
	var buf lockedBuffer
	l := newLiveProgress(&buf, theme.New(), fixedSize(30, 40), true)
	defer l.Stop()
	if l.drawn != 1 {
		t.Fatalf("a 30 column terminal gets a single line, drawn=%d", l.drawn)
	}
	var short lockedBuffer
	s := newLiveProgress(&short, theme.New(), fixedSize(100, 5), true)
	defer s.Stop()
	if s.drawn != 1 {
		t.Fatalf("a 5 row terminal gets a single line, drawn=%d", s.drawn)
	}
}

func TestLiveProgressAnimatesWhileWaiting(t *testing.T) {
	var buf lockedBuffer
	l := newLiveProgress(&buf, theme.New(), fixedSize(100, 40), false)
	first := buf.Len()
	deadline := time.Now().Add(2 * time.Second)
	for buf.Len() == first && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	l.Stop()
	if buf.Len() == first {
		t.Fatal("no redraw happened while waiting with no events")
	}
}

func TestLiveProgressReducedMotionOnlyDrawsOnEvents(t *testing.T) {
	var buf lockedBuffer
	l := newLiveProgress(&buf, theme.New(), fixedSize(100, 40), true)
	defer l.Stop()
	first := buf.Len()
	time.Sleep(3 * liveFrameInterval)
	if buf.Len() != first {
		t.Fatal("reduced motion must not animate on its own")
	}
	l.Report(app.ProgressEvent{Stage: "download", Percent: 0.2, Message: "x"})
	if buf.Len() == first {
		t.Fatal("an event must still redraw")
	}
}

func TestPlainProgressPrintsEachStageOnce(t *testing.T) {
	var buf bytes.Buffer
	fn := newPlainProgress(&buf)
	fn(app.ProgressEvent{Stage: "resolve", Message: "checking for updates"})
	fn(app.ProgressEvent{Stage: "download", Message: "downloading camp"})
	fn(app.ProgressEvent{Stage: "download", Message: "downloading camp"})
	fn(app.ProgressEvent{Stage: "verify", Message: ""})
	if got, want := buf.String(), "checking for updates\ndownloading camp\n"; got != want {
		t.Fatalf("plain progress = %q, want %q", got, want)
	}
}

// lastFrame is the text after the final cursor rewind: what a person sees now.
func lastFrame(out string) string {
	i := strings.LastIndex(out, "\r")
	if i < 0 {
		return out
	}
	return out[i:]
}

func TestRenderUpdateResultBlocks(t *testing.T) {
	tests := []struct {
		name string
		res  app.UpdateResult
		want string
	}{
		{"upgraded", app.UpdateResult{Package: app.FestivalPackageID, Action: "upgraded", From: "0.3.43", Version: "0.3.44"},
			"festival suite upgraded 0.3.43 -> 0.3.44\n"},
		{"upgraded and self replaced", app.UpdateResult{Package: app.FestivalPackageID, Action: "upgraded", From: "0.3.43", Version: "0.3.44", SelfReplaced: true},
			"festival suite upgraded 0.3.43 -> 0.3.44\nfestival was updated to 0.3.44; restart it to use the new version\n"},
		{"current", app.UpdateResult{Package: app.FestivalPackageID, Action: "current", Version: "0.3.44"},
			"festival suite is up to date (0.3.44)\n"},
		{"package with a newer version", app.UpdateResult{Package: app.FestivalPackageID, Action: "package", Version: "0.3.43", Latest: "0.3.44", Upgrade: "yay -Syu festival-bin"},
			"update available: 0.3.43 -> 0.3.44\nupgrade with: yay -Syu festival-bin\n"},
		{"package already current", app.UpdateResult{Package: app.FestivalPackageID, Action: "package", Version: "0.3.44", Latest: "0.3.44", Upgrade: "yay -Syu festival-bin"},
			"festival suite is up to date (0.3.44), installed with a package manager\nupgrade with: yay -Syu festival-bin\n"},
		{"package with no lookup", app.UpdateResult{Package: app.FestivalPackageID, Action: "package", Version: "0.3.44"},
			"festival suite is installed with a package manager; festival update does not replace it\n"},
	}
	for _, tc := range tests {
		var b bytes.Buffer
		if err := renderUpdateResult(&b, tc.res); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if b.String() != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, b.String(), tc.want)
		}
	}
}

func TestUpdateNotesPackageOriginSaysUpdateAvailableOnce(t *testing.T) {
	res := app.UpdateResult{Package: app.FestivalPackageID, Action: "package", Version: "0.3.43", Latest: "0.3.44", Upgrade: "yay -Syu festival-bin"}
	warning := "update available: 0.3.43 -> 0.3.44\nupgrade with: yay -Syu festival-bin"
	var out bytes.Buffer
	if err := renderUpdateResult(&out, res); err != nil {
		t.Fatal(err)
	}
	all := out.String() + strings.Join(updateNotes(res, warning), "\n")
	if n := strings.Count(all, "update available"); n != 1 {
		t.Fatalf("update available appears %d times:\n%s", n, all)
	}
	if n := strings.Count(all, "upgrade with:"); n != 1 {
		t.Fatalf("upgrade with appears %d times:\n%s", n, all)
	}
}

func TestUpdateNotesKeepSetupProblemSeparate(t *testing.T) {
	report := &app.IntegrationReport{Checks: []app.IntegrationCheck{
		{ID: "shell", Status: "failed", Message: "The shell did not load the expected helpers."},
	}}
	setup := app.IntegrationNote(report)
	res := app.UpdateResult{Package: app.FestivalPackageID, Action: "upgraded", From: "0.3.43", Version: "0.3.44", Integrations: report}
	warning := "receipt reports festival 0.3.42 but the managed camp shipped in festival 0.3.43\n" + setup
	notes := updateNotes(res, warning)
	if len(notes) != 2 {
		t.Fatalf("want the skew note and the setup note as two lines, got %q", notes)
	}
	if strings.Contains(notes[0], "setup needs attention") || !strings.Contains(notes[1], "setup needs attention") {
		t.Fatalf("setup problem must be its own note: %q", notes)
	}
	for _, n := range notes {
		if strings.Contains(n, "; Components") {
			t.Fatalf("notes are glued together: %q", n)
		}
	}
}

func TestUpdateNotesStaySilentWhenSetupIsFine(t *testing.T) {
	ready := &app.IntegrationReport{Ready: true}
	res := app.UpdateResult{Package: app.FestivalPackageID, Action: "current", Version: "0.3.44", Integrations: ready}
	if notes := updateNotes(res, app.IntegrationNote(ready)); len(notes) != 0 {
		t.Fatalf("a healthy setup needs no note, got %q", notes)
	}
	fresh := &app.IntegrationReport{Ready: true, NewTerminal: true}
	res.Integrations = fresh
	notes := updateNotes(res, app.IntegrationNote(fresh))
	if len(notes) != 1 || !strings.Contains(notes[0], "Open a new terminal") {
		t.Fatalf("a new terminal is worth one note, got %q", notes)
	}
}
