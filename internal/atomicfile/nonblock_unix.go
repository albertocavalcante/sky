//go:build unix

package atomicfile

import "syscall"

// openNonblock keeps the writability probe from blocking on a FIFO.
const openNonblock = syscall.O_NONBLOCK
