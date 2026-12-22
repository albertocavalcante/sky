//go:build unix

package repository

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Reading a named pipe would wait for a writer forever.
func TestBazelNameSkipsNamedPipes(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "MODULE.bazel"), 0o600); err != nil {
		t.Skip(err)
	}
	got := make(chan string, 1)
	go func() { got <- BazelName(dir) }()
	select {
	case name := <-got:
		if name != "" {
			t.Errorf("BazelName = %q", name)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("BazelName is still waiting for the pipe")
	}
}
