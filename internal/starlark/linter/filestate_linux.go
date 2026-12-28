package linter

import (
	"io/fs"
	"os"
	"syscall"
)

const hasChangeTime = true

func changeOf(info fs.FileInfo) (dev, ino uint64, change int64, ok bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, 0, false
	}
	return uint64(st.Dev), st.Ino, st.Ctim.Nano(), true
}

// keepsChangeTime reports whether f is on one of the usual local file systems.
func keepsChangeTime(f *os.File) bool {
	var st syscall.Statfs_t
	if err := syscall.Fstatfs(int(f.Fd()), &st); err != nil {
		return false
	}
	switch uint32(st.Type) { // see linux/magic.h
	case 0xef53, // ext2, ext3 and ext4
		0x58465342, // XFS
		0x9123683e, // Btrfs
		0x01021994, // tmpfs
		0xf2f52010, // F2FS
		0x2fc12fc1: // ZFS
		return true
	}
	return false
}
