//go:build darwin || linux

package lsp

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestWatchedFileReplacedByFIFO(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "defs.bzl")
	createTestFile(t, root, "defs.bzl", "old = 1\n")
	load := NewWorkspaceIndex(root).diskSymbols(path)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan []SymbolDef, 1)
	go func() { done <- load().symbols }()
	select {
	case defs := <-done:
		if len(defs) > 0 {
			t.Fatalf("unexpected symbols from pipe: %v", defs)
		}
	case <-time.After(3 * time.Second):
		// Release a regressed blocking open before leaving the test.
		if f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NONBLOCK, 0); err == nil {
			_ = f.Close()
		}
		t.Fatal("waiting for a FIFO writer")
	}
}

func TestLoadModuleRefusesFIFO(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "defs.bzl")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	// A second descriptor lets even a regressed blocking reader return.
	f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := checkModuleFile(root, path); err == nil {
		t.Error("a pipe is not a module destination")
	}
}
