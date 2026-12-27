//go:build unix

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestTimeoutKillsGrandchildren checks that a timed-out tool's children die
// with it instead of lingering.
func TestTimeoutKillsGrandchildren(t *testing.T) {
	old := commandTimeout
	commandTimeout = 30 * time.Second
	t.Cleanup(func() { commandTimeout = old })

	dir := t.TempDir()
	pidTmp := filepath.Join(dir, "pid.tmp")
	pidFile := filepath.Join(dir, "pid")
	script := filepath.Join(dir, "spawn")
	writeFile(t, script, "#!/bin/sh\nsleep 60 &\necho $! > "+pidTmp+" && mv "+pidTmp+" "+pidFile+"\nwait\n")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		_, err := run(ctx, script, nil, nil)
		errCh <- err
	}()

	stopAndWait := func() {
		cancel()
		if runErr := <-errCh; runErr != nil {
			t.Logf("command exited after cancel: %v", runErr)
		}
	}

	// Wait for the shell to spawn sleep and publish its PID before cancelling,
	// so slow shell startup on a busy machine cannot beat the timeout.
	var pid int
	startDeadline := time.NewTimer(25 * time.Second)
	defer startDeadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()

	for pid == 0 {
		select {
		case err := <-errCh:
			t.Fatalf("command exited before writing pid file: %v", err)
		case <-startDeadline.C:
			stopAndWait()
			t.Fatal("timed out waiting for shell to write pid file")
		case <-ticker.C:
			data, err := os.ReadFile(pidFile)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				stopAndWait()
				t.Fatal(err)
			}
			n, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil {
				stopAndWait()
				t.Fatal(err)
			}
			pid = n
		}
	}

	cancel()
	err := <-errCh
	if !errors.Is(err, errTimeout) {
		t.Fatalf("want errTimeout, got %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); err != nil {
			return // gone
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Fatalf("grandchild %d survived the timeout", pid)
}
