//go:build !windows

package plugins

import "os"

func replacePluginBinary(oldPath, newPath string) error {
	return os.Rename(oldPath, newPath)
}
