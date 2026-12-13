package cli

import (
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Obedience-Corp/festival-installer/internal/app"
	"github.com/Obedience-Corp/festival-installer/internal/textsafe"
	"github.com/Obedience-Corp/festival-installer/internal/tui/theme"
)

type progressMode int

const (
	// progressOff is JSON, redirected and piped output: nothing is drawn, so
	// scripts and agents see exactly the output they always saw.
	progressOff progressMode = iota
	// progressPlain is a terminal that cannot redraw: one line per stage.
	progressPlain
	// progressLive is a terminal that can: flame and bar, redrawn in place.
	progressLive
)

func chooseProgressMode(asJSON, stderrIsTerminal bool, termEnv string) progressMode {
	switch {
	case asJSON, !stderrIsTerminal:
		return progressOff
	case termEnv == "dumb":
		return progressPlain
	default:
		return progressLive
	}
}

// updateProgress is what the update command shows while it works. Its zero
// value, and the value for JSON and piped runs, does nothing.
type updateProgress struct {
	fn   app.ProgressFunc
	live *liveProgress
	out  io.Writer
	stop func()
}

// startUpdateProgress decides what to show on stderr and shows it at once.
func startUpdateProgress(cmd *cobra.Command, asJSON bool) *updateProgress {
	errW := cmd.ErrOrStderr()
	f, isFile := errW.(*os.File)
	isTTY := isFile && term.IsTerminal(int(f.Fd()))
	switch chooseProgressMode(asJSON, isTTY, os.Getenv("TERM")) {
	case progressLive:
		// Colors follow stderr and NO_COLOR, not whatever stdout happens to be.
		lipgloss.SetColorProfile(termenv.NewOutput(f).EnvColorProfile())
		size := func() (int, int) {
			w, h, err := term.GetSize(int(f.Fd()))
			if err != nil {
				return 0, 0
			}
			return w, h
		}
		live := newLiveProgress(errW, theme.New(), size, theme.ReducedMotion())
		p := &updateProgress{fn: live.Report, live: live, out: live}
		sigs := make(chan os.Signal, 1)
		signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
		quit := make(chan struct{})
		go func() {
			select {
			case <-sigs:
				live.Stop()
				os.Exit(130)
			case <-quit:
			}
		}()
		p.stop = func() {
			signal.Stop(sigs)
			close(quit)
			live.Stop()
		}
		return p
	case progressPlain:
		p := &updateProgress{out: errW, fn: newPlainProgress(errW)}
		p.fn(app.ProgressEvent{Stage: "resolve", Percent: -1, Message: "checking for updates"})
		return p
	default:
		return &updateProgress{out: errW}
	}
}

// Func is the callback for app.UpdateOptions.Progress; nil when nothing is shown.
func (p *updateProgress) Func() app.ProgressFunc {
	if p == nil {
		return nil
	}
	return p.fn
}

// Writer is where warnings raised mid-operation should go.
func (p *updateProgress) Writer(fallback io.Writer) io.Writer {
	if p == nil || p.live == nil {
		return fallback
	}
	return p.out
}

// Stop removes the display. Call it before printing anything else.
func (p *updateProgress) Stop() {
	if p != nil && p.stop != nil {
		p.stop()
		p.stop = nil
	}
}

// newPlainProgress prints each new stage message once.
func newPlainProgress(w io.Writer) app.ProgressFunc {
	var last string
	return func(ev app.ProgressEvent) {
		line := textsafe.Line(ev.Message)
		if line == "" || line == last {
			return
		}
		last = line
		_, _ = io.WriteString(w, line+"\n")
	}
}

// updateNotes turns the warning text an update returns into separate lines a
// person can act on, leaving out what the result block already says.
// The terminal-setup note is returned on its own so it is never glued to
// anything else, and it is dropped when it only reports that all is well or that the
// person turned automatic setup off.
func updateNotes(res app.UpdateResult, warning string) []string {
	switch res.Action {
	case "package", "absent":
		// The result block carries the same facts.
		warning = ""
	}
	setup := app.IntegrationNote(res.Integrations)
	if setup != "" {
		warning = strings.Replace(warning, setup, "", 1)
	}
	var notes []string
	for _, line := range strings.Split(warning, "\n") {
		line = strings.TrimSpace(textsafe.Line(line))
		if line != "" && line != textsafe.Line(res.Upgrade) {
			notes = append(notes, line)
		}
	}
	if setup != "" && !integrationAllWell(res.Integrations) {
		notes = append(notes, textsafe.Line(setup))
	}
	return notes
}

func integrationAllWell(r *app.IntegrationReport) bool {
	return r != nil && (r.Ready || r.Disabled) && !r.NewTerminal
}
