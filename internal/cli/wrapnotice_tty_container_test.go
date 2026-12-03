//go:build linux && container_fs

package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/Obedience-Corp/festival-installer/internal/app"
	"github.com/spf13/cobra"
	"golang.org/x/sys/unix"
)

func openTerminal(t *testing.T) *os.File {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatalf("open /dev/ptmx: %v", err)
	}
	t.Cleanup(func() { _ = master.Close() })
	if err := unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = slave.Close() })
	return slave
}

func TestWrapNoticeTTYNeedsStdinStdoutAndStderr(t *testing.T) {
	in, out, errTTY := openTerminal(t), openTerminal(t), openTerminal(t)
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = devNull.Close() })
	rows := []struct {
		name         string
		stdout, errw any
		want         bool
	}{
		{"all three are terminals", out, errTTY, true},
		{"stderr redirected to /dev/null", out, devNull, false},
		{"stderr is a buffer", out, &bytes.Buffer{}, false},
		{"stdout redirected to /dev/null", devNull, errTTY, false},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			cmd := &cobra.Command{}
			cmd.SetIn(in)
			cmd.SetOut(row.stdout.(interface{ Write([]byte) (int, error) }))
			cmd.SetErr(row.errw.(interface{ Write([]byte) (int, error) }))
			t.Setenv("CI", "")
			if got := wrapNoticeInteractive(cmd, false); got != row.want {
				t.Fatalf("wrapNoticeInteractive = %v, want %v", got, row.want)
			}
			acker := &fakeAcker{ack: app.WrapNoticeAck{Notice: "text"}}
			report := &app.IntegrationReport{NewlyReordered: []string{"/home/a/.zshrc"}}
			tellWrapNotice(context.Background(), cmd.ErrOrStderr(), cmd.ErrOrStderr(), wrapNoticeInteractive(cmd, false), report, acker.do)
			if (len(acker.calls) == 1) != row.want {
				t.Fatalf("ack calls = %d with interactive = %v: the notice must not be recorded when it cannot be shown", len(acker.calls), row.want)
			}
		})
	}
}
