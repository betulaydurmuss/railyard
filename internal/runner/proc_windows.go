//go:build windows

package runner

import "os/exec"

func setGroup(*exec.Cmd) {}

func stop(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}
