package tui

import (
	"context"
	"os"

	"github.com/Obedience-Corp/festival-installer/internal/app"
	"github.com/Obedience-Corp/festival-installer/internal/textsafe"
	"golang.org/x/term"
)

// wrapNoticeStreams are the streams the notice must be visible on: the same
// three the commands require.
var wrapNoticeStreams = []*os.File{os.Stdin, os.Stdout, os.Stderr}

func wrapNoticeAllowed(ci string, streams []*os.File) bool {
	if ci != "" {
		return false
	}
	for _, f := range streams {
		if f == nil || !term.IsTerminal(int(f.Fd())) {
			return false
		}
	}
	return true
}

func tuiWrapNotice(ctx context.Context, report *app.IntegrationReport) string {
	if report == nil || report.Disabled || len(report.NewlyWrapped)+len(report.NewlyReordered) == 0 {
		return ""
	}
	if !wrapNoticeAllowed(os.Getenv("CI"), wrapNoticeStreams) {
		return ""
	}
	res, err := app.AcknowledgeWrapNotice(ctx, app.WrapNoticeRequest{Providers: report.NewlyWrapped, Files: report.NewlyReordered})
	if err != nil {
		return ""
	}
	return textsafe.Block(res.Notice)
}
