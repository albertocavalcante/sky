//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package plugins

import (
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

func prepareForeground(cmd *exec.Cmd) func(os.Signal) {
	// Keep a foreground terminal child in the shell's job-control group.
	// Terminal-generated interrupts reach that group directly, and moving
	// the child into a background group would prevent interactive input.
	for _, stream := range []any{cmd.Stdin, cmd.Stdout, cmd.Stderr} {
		if file, ok := stream.(*os.File); ok {
			pgid, err := unix.IoctlGetInt(int(file.Fd()), unix.TIOCGPGRP)
			if err == nil && pgid == syscall.Getpgrp() {
				return func(sig os.Signal) {
					if sig != os.Interrupt {
						_ = cmd.Process.Signal(sig)
					}
				}
			}
		}
	}

	// A non-interactive child owns its process group, so termination also
	// reaches ordinary subprocesses started by the child.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return func(sig os.Signal) {
		_ = syscall.Kill(-cmd.Process.Pid, sig.(syscall.Signal))
	}
}
