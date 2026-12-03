//go:build linux && container_fs

package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/Obedience-Corp/festival-installer/internal/app"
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

func TestWrapNoticeTUIAppliesTheCommandGate(t *testing.T) {
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = devNull.Close() })
	in, out, errTTY := openTerminal(t), openTerminal(t), openTerminal(t)
	saved := wrapNoticeStreams
	t.Cleanup(func() { wrapNoticeStreams = saved })
	rows := []struct {
		name    string
		ci      string
		streams []*os.File
		want    bool
	}{
		{"three terminals, CI unset", "", []*os.File{in, out, errTTY}, true},
		{"CI set", "true", []*os.File{in, out, errTTY}, false},
		{"stderr to /dev/null", "", []*os.File{in, out, devNull}, false},
		{"stdout to /dev/null", "", []*os.File{in, devNull, errTTY}, false},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			managed := t.TempDir()
			t.Setenv("FESTIVAL_HOME", managed)
			t.Setenv("HOME", t.TempDir())
			t.Setenv("CI", row.ci)
			wrapNoticeStreams = row.streams
			report := &app.IntegrationReport{NewlyWrapped: []string{"claude"}}
			text := tuiWrapNotice(context.Background(), report)
			_, statErr := os.Stat(filepath.Join(managed, "shim-state.json"))
			recorded := statErr == nil
			if (text != "") != row.want || recorded != row.want {
				t.Fatalf("text %q, recorded %v, want %v", text, recorded, row.want)
			}
		})
	}
}
