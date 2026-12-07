//go:build !windows

package runner

import (
	"os/exec"
	"syscall"
)

// setGroup starts the command in its own process group so that stopping
// it also stops anything it started.
func setGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func stop(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
}
