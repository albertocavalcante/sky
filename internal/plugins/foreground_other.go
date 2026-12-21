//go:build !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd

package plugins

import (
	"os"
	"os/exec"
)

// Windows console interrupts already reach attached child processes.
func prepareForeground(cmd *exec.Cmd) func(os.Signal) {
	return func(sig os.Signal) {
		if sig != os.Interrupt {
			_ = cmd.Process.Kill()
		}
	}
}
