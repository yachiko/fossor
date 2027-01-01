//go:build !windows

package git

import (
	"os"
	"os/exec"
	"syscall"
)

// detach starts Git in its own session. Without a controlling terminal, Git
// and SSH cannot prompt on /dev/tty underneath the TUI; they fail instead,
// while agents, credential helpers and askpass programs keep working.
// Cancellation kills the whole process group so helpers such as ssh do not
// outlive Git and hold its output pipes open.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != syscall.ESRCH {
			return err
		}
		return os.ErrProcessDone
	}
}

// detachGracefully is detach for commands that change the repository. Ending
// them starts with SIGTERM, on which Git removes its lock files.
func detachGracefully(cmd *exec.Cmd) {
	detach(cmd)
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM); err != syscall.ESRCH {
			return err
		}
		return os.ErrProcessDone
	}
}

// killLeftovers ends what is left of the process group of a stopped command,
// such as a hook that ignores SIGTERM.
func killLeftovers(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
