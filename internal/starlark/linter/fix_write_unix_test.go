//go:build unix

package linter

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestWriteFixResultsThroughSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.bzl")
	link := filepath.Join(dir, "link.bzl")
	if err := os.WriteFile(target, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.bzl", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	err := WriteFixResults([]FixResult{{Path: link, OriginalContent: []byte("old\n"), FixedContent: []byte("new\n")}})
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("symlink was replaced (%v)", err)
	}
	if b, _ := os.ReadFile(target); string(b) != "new\n" {
		t.Errorf("target = %q", b)
	}
	if fi, _ := os.Stat(target); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v, want 0640", fi.Mode().Perm())
	}
}

func TestWriteFixResultsReadOnlyDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "f.bzl")
	if err := os.WriteFile(file, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(dir, 0o755) }()
	err := WriteFixResults([]FixResult{{Path: file, OriginalContent: []byte("old\n"), FixedContent: []byte("new\n")}})
	if err == nil {
		t.Fatal("expected an error")
	}
	if b, _ := os.ReadFile(file); string(b) != "old\n" {
		t.Errorf("file changed: %q", b)
	}
}

func TestFixFilesUntilStableRejectsFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.bzl")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := NewDriver(NewRegistry()).FixFilesUntilStable(context.Background(), []Finding{{FilePath: path, Replacement: &Replacement{Start: 0, End: 0, Content: "x"}}}, 2)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO was accepted")
		}
	case <-time.After(2 * time.Second):
		// Release a blocking legacy reader before failing the test.
		fd, err := syscall.Open(path, syscall.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err == nil {
			_ = syscall.Close(fd)
		}
		t.Fatal("fix scan blocked on FIFO")
	}
}
