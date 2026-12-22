//go:build darwin || linux

package lsp

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Reading a FIFO would wait for a writer for ever.
func TestLintConfigRefusesFIFO(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	for _, name := range []string{".skylint.json", "sky.toml"} {
		base := t.TempDir()
		path := filepath.Join(base, name)
		if err := syscall.Mkfifo(path, 0o600); err != nil {
			t.Fatal(err)
		}
		d := newLintDrivers(nil)
		problem := make(chan string, 1)
		go func() {
			_, p := d.forDir(base)
			problem <- p
		}()
		select {
		case p := <-problem:
			if !strings.Contains(p, "not a regular file") {
				t.Errorf("%s: problem = %q", name, p)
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
