//go:build unix

package filekind

import "syscall"

func sourceReadFlags() int { return syscall.O_NONBLOCK }
