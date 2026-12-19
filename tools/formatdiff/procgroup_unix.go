//go:build unix

package main

import (
	"os/exec"
	"syscall"
)

// configureProcessGroup runs the tool in its own process group and kills the
// whole group on cancellation, so a hung tool's children do not linger.
func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
