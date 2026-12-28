//go:build unix

package plugins

import (
	"context"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestInstall_RejectsFIFO(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}

	s := NewStore(filepath.Join(dir, "root"))

	runBounded := func(name string, fn func() error) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- fn() }()
		select {
		case err := <-done:
			if err == nil {
				t.Fatalf("%s: expected error for FIFO", name)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: hung opening FIFO", name)
		}
	}

	runBounded("InstallFromPath", func() error {
		_, err := s.InstallFromPath(context.Background(), "foo", fifo, "1.0", TypeExecutable)
		return err
	})
	runBounded("InstallFromURL", func() error {
		_, err := s.InstallFromURL(context.Background(), "foo", "file://"+fifo, "", "1.0", "", TypeExecutable)
		return err
	})
	runBounded("fetchMarketplaceIndex", func() error {
		_, err := fetchMarketplaceIndex(context.Background(), Marketplace{Name: "fifo", URL: fifo})
		return err
	})
}
