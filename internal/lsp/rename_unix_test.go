//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package lsp

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A pipe that replaced an indexed file must not block a rename.
func TestRenameSkipsPipe(t *testing.T) {
	const macro = "def macro(name):\n    return name\n"
	root := t.TempDir()
	createTestFile(t, root, "defs.bzl", macro)
	createTestFile(t, root, "use.bzl", "load(\":defs.bzl\", \"macro\")\n")
	createTestFile(t, root, "other.bzl", "load(\":defs.bzl\", \"macro\")\n")
	s := openFolders(t, pathToURI(root))
	uri := pathToURI(filepath.Join(root, "defs.bzl"))
	openDoc(s, uri, macro)

	pipe := filepath.Join(root, "use.bzl")
	if err := os.Remove(pipe); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(pipe, 0o644); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	t.Cleanup(func() { // releases a blocked reader if the test fails
		if f, err := os.OpenFile(pipe, os.O_RDWR, 0); err == nil {
			_ = f.Close()
		}
	})

	done := make(chan []string, 1)
	go func() {
		done <- s.knownRenameImporters(t.Context(), filepath.Join(root, "defs.bzl"), "macro")
	}()
	select {
	case importers := <-done:
		if len(importers) != 1 || filepath.Base(importers[0]) != "other.bzl" {
			t.Errorf("importers = %v, want other.bzl", importers)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("blocked reading a pipe")
	}
}
