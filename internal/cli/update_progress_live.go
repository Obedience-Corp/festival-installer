package cli

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/Obedience-Corp/festival-installer/internal/app"
	"github.com/Obedience-Corp/festival-installer/internal/tui/anim"
	"github.com/Obedience-Corp/festival-installer/internal/tui/theme"
)

const (
	liveFrameInterval = 120 * time.Millisecond
	liveMinWidth      = 44
	liveStartPercent  = 0.05
)

// stageLabels turn the app's stage ids into words a person would say.
var stageLabels = map[string]string{
	"resolve":  "checking",
	"download": "downloading",
	"verify":   "verifying",
	"extract":  "unpacking",
	"activate": "installing",
	"done":     "done",
}

// liveProgress draws the hub's flame and progress bar on a terminal and
// redraws it in place with cursor movement. It owns the lines it drew, so
// Stop and Write can remove them cleanly: a final result block then lands on
// an otherwise untouched screen.
type liveProgress struct {
	mu      sync.Mutex
	w       io.Writer
	styles  theme.Styles
	size    func() (width, height int)
	reduced bool

	frame   int
	percent float64
	stage   string
	message string
	drawn   int
	stopped bool

	quit chan struct{}
	done chan struct{}
}

// newLiveProgress shows the first frame immediately, so there is no silent gap
// while the first network call runs, and animates until Stop unless reduced
// motion is on.
func newLiveProgress(w io.Writer, styles theme.Styles, size func() (int, int), reduced bool) *liveProgress {
	l := &liveProgress{
		w:       w,
		styles:  styles,
		size:    size,
		reduced: reduced,
		percent: liveStartPercent,
		stage:   "resolve",
		message: "checking for updates",
		quit:    make(chan struct{}),
		done:    make(chan struct{}),
	}
	l.mu.Lock()
	_, _ = io.WriteString(l.w, "\x1b[?25l")
	l.drawLocked()
	l.mu.Unlock()
	if reduced {
		close(l.done)
		return l
	}
	go l.animate()
	return l
}

func (l *liveProgress) animate() {
	defer close(l.done)
	t := time.NewTicker(liveFrameInterval)
	defer t.Stop()
	for {
		select {
		case <-l.quit:
			return
		case <-t.C:
			l.mu.Lock()
			if !l.stopped {
				l.frame++
				l.drawLocked()
			}
			l.mu.Unlock()
		}
	}
}

// Report is the app.ProgressFunc. An unknown percent keeps the last known one.
func (l *liveProgress) Report(ev app.ProgressEvent) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopped {
		return
	}
	if ev.Stage != "" {
		l.stage = ev.Stage
	}
	if ev.Percent >= 0 {
		l.percent = ev.Percent
	}
	if ev.Message != "" {
		l.message = ev.Message
	}
	if l.reduced {
		l.drawLocked()
	}
}

// Write puts text above the animation: warnings from the verify step land
// here instead of corrupting the redraw.
func (l *liveProgress) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopped {
		return l.w.Write(p)
	}
	l.eraseLocked()
	n, err := l.w.Write(p)
	if len(p) > 0 && p[len(p)-1] != '\n' {
		_, _ = io.WriteString(l.w, "\n")
	}
	l.drawLocked()
	return n, err
}

// Stop removes the animation and restores the cursor. It is safe to call twice.
func (l *liveProgress) Stop() {
	l.mu.Lock()
	if l.stopped {
		l.mu.Unlock()
		return
	}
	l.stopped = true
	l.eraseLocked()
	_, _ = io.WriteString(l.w, "\x1b[?25h")
	l.mu.Unlock()
	close(l.quit)
	<-l.done
}

func (l *liveProgress) view() string {
	width, height := 80, 0
	if l.size != nil {
		if w, h := l.size(); w > 0 {
			width, height = w, h
		}
	}
	label := stageLabels[l.stage]
	if label == "" {
		label = l.stage
	}
	msg := l.message
	if strings.HasPrefix(strings.ToLower(msg), label) {
		// The message already starts with the stage word: say it once.
		label, msg = msg, ""
	}
	if width >= liveMinWidth {
		msg := truncateRunes(msg, width-len(label)-4)
		block := anim.ProgressFlame(l.percent, label, msg, l.frame, l.styles)
		if height == 0 || strings.Count(block, "\n")+2 <= height {
			return block
		}
	}
	line := truncateRunes(strings.TrimSpace(fmt.Sprintf("%s %s", label, msg))+fmt.Sprintf(" %d%%", int(l.percent*100)), width-1)
	return l.styles.Fire.Render(line)
}

func (l *liveProgress) drawLocked() {
	lines := strings.Split(l.view(), "\n")
	var b strings.Builder
	b.WriteString(l.rewindSeq())
	for i, line := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("\x1b[2K" + line)
	}
	b.WriteString("\x1b[J")
	l.drawn = len(lines)
	_, _ = io.WriteString(l.w, b.String())
}

func (l *liveProgress) eraseLocked() {
	if l.drawn == 0 {
		return
	}
	_, _ = io.WriteString(l.w, l.rewindSeq()+"\x1b[J")
	l.drawn = 0
}

// rewindSeq moves the cursor to the start of the first drawn line.
func (l *liveProgress) rewindSeq() string {
	if l.drawn == 0 {
		return ""
	}
	if l.drawn == 1 {
		return "\r"
	}
	return fmt.Sprintf("\r\x1b[%dA", l.drawn-1)
}

func truncateRunes(s string, limit int) string {
	if limit < 1 {
		return ""
	}
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	if limit == 1 {
		return string(r[:1])
	}
	return string(r[:limit-1]) + "…"
}
