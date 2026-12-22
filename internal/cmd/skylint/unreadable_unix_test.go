//go:build unix

package skylint

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestUnreadableDirectoryKeepsOtherFiles(t *testing.T) {
	root := t.TempDir()
	good, blocked := filepath.Join(root, "a.bzl"), filepath.Join(root, "z-blocked")
	if err := os.WriteFile(good, []byte("load(\":deps.bzl\", \"unused\")\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(blocked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(blocked, 0700) })
	if _, err := os.ReadDir(blocked); err == nil {
		t.Skip("permissions do not prevent directory reads")
	}
	var out, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--format=json", root}, nil, &out, &stderr)
	if code != exitError || !strings.Contains(out.String(), "a.bzl") || !strings.Contains(stderr.String(), "z-blocked") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), stderr.String())
	}
	out.Reset()
	stderr.Reset()
	code = RunWithIO(context.Background(), []string{"--format=sarif", root}, nil, &out, &stderr)
	if code != exitError || out.Len() != 0 || !strings.Contains(stderr.String(), "z-blocked") {
		t.Fatalf("SARIF exit %d, stdout %q, stderr %q", code, out.String(), stderr.String())
	}

}

func TestSARIFFIFOInputFailsWithoutBlocking(t *testing.T) {
	root := t.TempDir()
	fifo := filepath.Join(root, "blocked.star")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{fifo, root} {
		var out, stderr bytes.Buffer
		done := make(chan int, 1)
		go func() { done <- RunWithIO(context.Background(), []string{"--format=sarif", path}, nil, &out, &stderr) }()
		select {
		case code := <-done:
			if code != exitError || out.Len() != 0 || !strings.Contains(stderr.String(), "not a regular file") {
				t.Fatalf("path %s: exit %d stdout %q stderr %q", path, code, out.String(), stderr.String())
			}
		case <-time.After(2 * time.Second):
			fd, err := syscall.Open(fifo, syscall.O_WRONLY|syscall.O_NONBLOCK, 0)
			if err == nil {
				_ = syscall.Close(fd)
			}
			t.Fatal("lint blocked on FIFO")
		}
	}
}

// A path that the user typed may be a pipe, as in --config=<(generate).
func TestConfigFromPipe(t *testing.T) {
	root := t.TempDir()
	pipe, file := filepath.Join(root, "config"), filepath.Join(root, "a.bzl")
	if err := syscall.Mkfifo(pipe, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("load(\":deps.bzl\", \"unused\")\n"), 0600); err != nil {
		t.Fatal(err)
	}
	written := make(chan error, 1)
	go func() { written <- os.WriteFile(pipe, []byte(`{"disable": ["all"]}`), 0600) }()
	var out, stderr bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- RunWithIO(context.Background(), []string{"--config=" + pipe, file}, nil, &out, &stderr)
	}()
	select {
	case code := <-done:
		if code != exitOK || strings.Contains(stderr.String(), "regular file") {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), stderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiting for the pipe")
	}
	if err := <-written; err != nil {
		t.Error(err)
	}
}
