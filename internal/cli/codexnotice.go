package cli

import (
	"context"

	"github.com/Obedience-Corp/festival-installer/internal/app"
	"github.com/Obedience-Corp/festival-installer/internal/jsonout"
	"github.com/spf13/cobra"
)

type codexNoticeAcker func(context.Context) (app.CodexNoticeAck, error)

// ackCodexNoticeFn is a seam; only the hidden ack command calls it.
var ackCodexNoticeFn codexNoticeAcker = app.AcknowledgeCodexNotice

func newCodexNoticeCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "codex-notice", Short: "Record that the app showed the Codex hook notice", Hidden: true, Args: cobra.NoArgs}
	var asJSON bool
	ack := &cobra.Command{
		Use:   "ack",
		Short: "Clear the pending Codex hook notice and report whether this call cleared it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := ackCodexNoticeFn(cmd.Context())
			if err != nil {
				return err
			}
			if asJSON {
				return jsonout.Success(cmd.OutOrStdout(), "setup codex-notice ack", res, nil)
			}
			return nil
		},
	}
	ack.Flags().BoolVar(&asJSON, "json", false, "emit JSON output")
	cmd.AddCommand(ack)
	return cmd
}
