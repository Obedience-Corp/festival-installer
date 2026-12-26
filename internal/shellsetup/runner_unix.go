//go:build unix

package shellsetup

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// prepareCommand gives the child its own session, so it has no controlling
// terminal. In a new process group of the caller's session, an interactive
// bash or zsh is stopped by the kernel when it reaches for the terminal
// festival runs in, and never finishes. A session leader also leads its process
// group, so cancelling still ends the background children it started.
func prepareCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
