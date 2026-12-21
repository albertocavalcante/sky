//go:build unix

package plugins

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestWASIRootFSRejectsFIFO(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "fifo"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	cleanupWASICloser(t, root)
	if f, err := (wasiRootFS{root}).Open("fifo"); err == nil {
		_ = f.Close()
		t.Fatal("opened FIFO")
	}
}
