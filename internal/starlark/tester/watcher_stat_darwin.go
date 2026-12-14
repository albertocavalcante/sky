package tester

import (
	"os"
	"syscall"
)

// sysStat returns the inode number and change time (UnixNano) of fi.
func sysStat(fi os.FileInfo) (ino uint64, ctime int64) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0
	}
	return st.Ino, st.Ctimespec.Nano()
}
