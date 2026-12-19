//go:build !windows

package contractor

import (
	"os/exec"
	"syscall"
)

func configureProcess(cmd *exec.Cmd) {
	// A process group alone still inherits the UI’s controlling terminal.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		return cmd.Process.Kill()
	}
}
