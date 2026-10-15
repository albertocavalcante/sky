//go:build !darwin && !linux

package tester

import "os"

// sysStat has no portable source of inode or change time here; polling then
// compares existence, size and modification time only.
func sysStat(os.FileInfo) (ino uint64, ctime int64) {
	return 0, 0
}
