package tui

import (
	"context"

	"github.com/Obedience-Corp/festival-installer/internal/app"
	"github.com/Obedience-Corp/festival-installer/internal/textsafe"
)

func tuiWrapNotice(ctx context.Context, report *app.IntegrationReport) string {
	if report == nil || report.Disabled || len(report.NewlyWrapped)+len(report.NewlyReordered) == 0 {
		return ""
	}
	res, err := app.AcknowledgeWrapNotice(ctx, app.WrapNoticeRequest{Providers: report.NewlyWrapped, Files: report.NewlyReordered})
	if err != nil {
		return ""
	}
	return textsafe.Block(res.Notice)
}
