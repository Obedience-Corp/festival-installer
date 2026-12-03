package cli

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/Obedience-Corp/festival-installer/internal/app"
	"github.com/Obedience-Corp/festival-installer/internal/jsonout"
	"github.com/Obedience-Corp/festival-installer/internal/textsafe"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// Seams for the commands that tell the wrap notice, so a test can run the real
// command and count what it asks the installer to record.
var (
	installTargetFn                         = app.InstallTarget
	updateFestivalFn                        = app.UpdateFestival
	updateObeyFn                            = app.UpdateObey
	reconcileIntegrationsFn                 = app.ReconcileIntegrations
	ackWrapNoticeFn         wrapNoticeAcker = app.AcknowledgeWrapNotice
)

type wrapNoticeAcker func(context.Context, app.WrapNoticeRequest) (app.WrapNoticeAck, error)

func newWrapNoticeCommand(ack wrapNoticeAcker) *cobra.Command {
	cmd := &cobra.Command{
		Use:    "wrap-notice",
		Short:  "Record that the one-time wrap notice was shown",
		Hidden: true,
		Args:   cobra.NoArgs,
	}
	cmd.AddCommand(newWrapNoticeAckCommand(ack))
	return cmd
}

func newWrapNoticeAckCommand(ack wrapNoticeAcker) *cobra.Command {
	var providers, files []string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "ack",
		Short: "Record names or profile files as told and print the notice for the ones newly recorded",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := ack(cmd.Context(), app.WrapNoticeRequest{Providers: providers, Files: files})
			if err != nil {
				return err
			}
			if asJSON {
				return jsonout.Success(cmd.OutOrStdout(), "setup wrap-notice ack", res, nil)
			}
			if res.Notice == "" {
				return nil
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), textsafe.Block(res.Notice))
			return err
		},
	}
	cmd.Flags().StringArrayVar(&providers, "provider", nil, "provider name to record: claude, codex or grok (repeatable)")
	cmd.Flags().StringArrayVar(&files, "file", nil, "profile path reported as reordered (repeatable)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit JSON output")
	return cmd
}

func wrapNoticeAllowed(asJSON bool, ci string, tty bool) bool {
	return !asJSON && ci == "" && tty
}

// wrapNoticeInteractive is true only when the person can see the text: stdin,
// stdout and stderr are all terminals. A redirected stream would record the
// names as told and throw the text away.
func wrapNoticeInteractive(cmd *cobra.Command, asJSON bool) bool {
	return wrapNoticeAllowed(asJSON, os.Getenv("CI"), cmdStdioIsTTY(cmd) && isTerminalFile(cmd.ErrOrStderr()))
}

func isTerminalFile(w any) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

func tellWrapNotice(ctx context.Context, out, errOut io.Writer, interactive bool, report *app.IntegrationReport, ack wrapNoticeAcker) {
	if !interactive || report == nil || report.Disabled {
		return
	}
	if len(report.NewlyWrapped)+len(report.NewlyReordered) == 0 {
		return
	}
	res, err := ack(ctx, app.WrapNoticeRequest{Providers: report.NewlyWrapped, Files: report.NewlyReordered})
	if err != nil {
		_, _ = fmt.Fprintln(errOut, "wrap notice: "+textsafe.Line(err.Error()))
		return
	}
	if res.Notice != "" {
		_, _ = fmt.Fprintln(out, textsafe.Block(res.Notice))
	}
}
