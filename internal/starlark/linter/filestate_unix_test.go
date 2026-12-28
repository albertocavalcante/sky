//go:build darwin || linux

package linter

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Opening a named pipe waits for a writer.
func TestFileStateDoesNotWaitForPipe(t *testing.T) {
	root := oldWorkspace(t, nil)
	must(t, syscall.Mkfifo(filepath.Join(root.Name(), "pipe"), 0o600))
	files := inLint(t, root)
	done := make(chan bool, 1)
	go func() { done <- files.state("pipe").Known() || files.state("pipe/a.bzl").Known() }()
	select {
	case known := <-done:
		if known {
			t.Error("a named pipe has a state")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("waits for the pipe")
	}
}
