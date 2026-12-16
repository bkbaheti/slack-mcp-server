//go:build !windows

package handler

import (
	"os/exec"
	"syscall"
)

// ownProcessGroup starts the command in its own process group and, on
// timeout, kills the whole group, so children of a wrapper script die too.
func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
