//go:build !windows

package remote

import (
	"errors"
	"os/exec"
	"syscall"
)

// ownProcessGroup starts cmd in its own process group and makes cancelling it kill the whole group
// so an ssh process and any child processes end together instead of holding pipes open.
func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if err == nil || errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return cmd.Process.Kill()
	}
}
