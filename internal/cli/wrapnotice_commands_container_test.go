//go:build linux && container_fs

package cli

import (
	"bytes"
	"context"
	"os"
	"testing"

	"github.com/Obedience-Corp/festival-installer/internal/app"
	"github.com/spf13/cobra"
)

type commandRun struct {
	name string
	args []string
	cmd  func() *cobra.Command
}

func wrapNoticeCommandRuns(t *testing.T, report *app.IntegrationReport) []commandRun {
	t.Helper()
	savedInstall, savedUpdate, savedObey, savedReconcile := installTargetFn, updateFestivalFn, updateObeyFn, reconcileIntegrationsFn
	t.Cleanup(func() {
		installTargetFn, updateFestivalFn, updateObeyFn, reconcileIntegrationsFn = savedInstall, savedUpdate, savedObey, savedReconcile
	})
	installTargetFn = func(context.Context, string, app.InstallOptions) (app.InstallResult, error) {
		return app.InstallResult{Integrations: report}, nil
	}
	updateFestivalFn = func(context.Context, app.UpdateOptions) (app.UpdateResult, string, error) {
		return app.UpdateResult{Integrations: report}, "", nil
	}
	updateObeyFn = func(context.Context, app.UpdateOptions) (app.UpdateResult, string, error) {
		return app.UpdateResult{Integrations: report}, "", nil
	}
	reconcileIntegrationsFn = func(context.Context, app.IntegrationOptions) (app.IntegrationReport, error) {
		return *report, nil
	}
	return []commandRun{
		{"install festival", []string{"festival"}, NewInstallCommand},
		{"install obey", []string{"obey"}, NewInstallCommand},
		{"update festival", []string{"festival"}, NewUpdateCommand},
		{"update obey", []string{"obey"}, NewUpdateCommand},
		{"setup integrations", []string{"integrations"}, NewSetupCommand},
	}
}

// TestWrapNoticeCommandsApplyTheTerminalCheck runs each real command with fake
// results and counts what it asks the installer to record.
func TestWrapNoticeCommandsApplyTheTerminalCheck(t *testing.T) {
	in, out, errTTY := openTerminal(t), openTerminal(t), openTerminal(t)
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = devNull.Close() })
	report := &app.IntegrationReport{Ready: true, NewlyWrapped: []string{"claude"}, NewlyReordered: []string{"/home/u/.zshrc"}}
	runs := wrapNoticeCommandRuns(t, report)
	savedAck := ackWrapNoticeFn
	t.Cleanup(func() { ackWrapNoticeFn = savedAck })
	rows := []struct {
		name   string
		stdout any
		stderr any
		extra  []string
		ci     string
		want   int
	}{
		{"three terminals", out, errTTY, nil, "", 1},
		{"stderr to /dev/null", out, devNull, nil, "", 0},
		{"stdout to /dev/null", devNull, errTTY, nil, "", 0},
		{"stderr a buffer", out, &bytes.Buffer{}, nil, "", 0},
		{"CI set", out, errTTY, nil, "true", 0},
		{"--json", out, errTTY, []string{"--json"}, "", 0},
	}
	for _, run := range runs {
		for _, row := range rows {
			t.Run(run.name+"/"+row.name, func(t *testing.T) {
				var calls int
				ackWrapNoticeFn = func(context.Context, app.WrapNoticeRequest) (app.WrapNoticeAck, error) {
					calls++
					return app.WrapNoticeAck{}, nil
				}
				t.Setenv("CI", row.ci)
				cmd := run.cmd()
				cmd.SetIn(in)
				cmd.SetOut(row.stdout.(interface{ Write([]byte) (int, error) }))
				cmd.SetErr(row.stderr.(interface{ Write([]byte) (int, error) }))
				cmd.SetArgs(append(append([]string{}, run.args...), row.extra...))
				if err := cmd.Execute(); err != nil {
					t.Fatal(err)
				}
				if calls != row.want {
					t.Fatalf("%s asked the installer to record %d times, want %d", run.name, calls, row.want)
				}
			})
		}
	}
	t.Run("setup integrations --check never records", func(t *testing.T) {
		var calls int
		ackWrapNoticeFn = func(context.Context, app.WrapNoticeRequest) (app.WrapNoticeAck, error) {
			calls++
			return app.WrapNoticeAck{}, nil
		}
		t.Setenv("CI", "")
		cmd := NewSetupCommand()
		cmd.SetIn(in)
		cmd.SetOut(out)
		cmd.SetErr(errTTY)
		cmd.SetArgs([]string{"integrations", "--check"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if calls != 0 {
			t.Fatalf("--check recorded %d times", calls)
		}
	})
}
