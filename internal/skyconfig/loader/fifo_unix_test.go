//go:build unix

package loader

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Opening a FIFO would wait for a writer for ever.
func TestLoadConfigRefusesFIFO(t *testing.T) {
	for _, name := range []string{"sky.toml", "config.sky"} {
		path := filepath.Join(t.TempDir(), name)
		if err := syscall.Mkfifo(path, 0o600); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := LoadConfig(path)
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), "not a regular file") {
				t.Errorf("%s: error = %v", name, err)
			}
		case <-time.After(5 * time.Second):
			// Release the blocked open before leaving the test.
			if f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NONBLOCK, 0); err == nil {
				_ = f.Close()
			}
			t.Fatalf("%s: waiting for a writer", name)
		}
	}
}
