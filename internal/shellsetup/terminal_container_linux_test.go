//go:build container_fs

package shellsetup

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const terminalProbeMode = "FESTIVAL_TEST_TERMINAL_PROBE"

// A person runs festival from a terminal. An interactive shell that shares that
// terminal without being in its foreground process group is stopped by the
// kernel, so a probe must not inherit the terminal. The test runs itself again
// as the foreground process of a new terminal and probes from there.
func TestProbeShimsFromAForegroundTerminal(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			if mode := os.Getenv(terminalProbeMode); mode != "" {
				probeFromTerminal(t, shell, mode)
				return
			}
			f := newShimShellFixture(t, shell)
			f.writeProfile(Block(Source(shell, f.helper)) + probeHelperFunctions(shell))
			if shell == "bash" {
				if err := os.WriteFile(filepath.Join(f.home, ".bash_profile"), []byte(". ~/.bashrc\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for _, mode := range []string{"-ic", "-lic"} {
				out, err := runInTerminal(t, "^TestProbeShimsFromAForegroundTerminal$/^"+shell+"$", mode)
				if err != nil || !strings.Contains(out, "PROBED FROM TERMINAL") {
					t.Fatalf("%s %s: %v\n%s", shell, mode, err, out)
				}
			}
		})
	}
}

func probeFromTerminal(t *testing.T, shell, mode string) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("no controlling terminal: %v", err)
	}
	defer func() { _ = tty.Close() }()
	foreground, err := unix.IoctlGetInt(int(tty.Fd()), unix.TIOCGPGRP)
	if err != nil || foreground != unix.Getpgrp() {
		t.Fatalf("not in the terminal's foreground: %d, %v", foreground, err)
	}
	binary, err := exec.LookPath(shell)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const nonce = "terminal"
	out, err := RunProbe(ctx, binary, mode, ProbeShims(shell, []string{"cgo", "fgo"}, ProviderNames, nonce))
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if !ParseProbe(out, nonce).Ready {
		t.Fatalf("probe did not finish: %q", out)
	}
	if after, err := unix.IoctlGetInt(int(tty.Fd()), unix.TIOCGPGRP); err != nil || after != foreground {
		t.Fatalf("the probe took the terminal: %d, was %d, %v", after, foreground, err)
	}
	fmt.Println("PROBED FROM TERMINAL")
}

func runInTerminal(t *testing.T, run, mode string) (string, error) {
	t.Helper()
	ptmx, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ptmx.Close() }()
	if err := unix.IoctlSetPointerInt(int(ptmx.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(int(ptmx.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	tty, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), self, "-test.run="+run, "-test.v")
	cmd.Env = append(os.Environ(), terminalProbeMode+"="+mode)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	err = cmd.Start()
	_ = tty.Close()
	if err != nil {
		t.Fatal(err)
	}
	// Linux reports EIO once the last process on the terminal is gone.
	out, _ := io.ReadAll(ptmx)
	return string(out), cmd.Wait()
}
