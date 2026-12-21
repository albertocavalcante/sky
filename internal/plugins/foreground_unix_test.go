//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package plugins

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// The helper is a separate process so its real signal handlers and exit
// status can be tested without changing the test runner's disposition.
func TestForegroundHelper(t *testing.T) {
	dir := os.Getenv("SKY_FOREGROUND_TEST_DIR")
	if dir == "" {
		return
	}
	cmd := exec.Command("sh", "-c", `
trap 'echo cleaned > "$1/cleanup"; exit 3' INT
trap 'exit 7' TERM
printf '%s' "$$" > "$1/ready"
while :; do sleep 0.1; done
`, "sh", dir)
	code, err := RunForegroundCommand(cmd)
	if err != nil {
		t.Fatal(err)
	}
	os.Exit(code)
}

func TestForegroundForwardsSignalsAndWaits(t *testing.T) {
	for _, tc := range []struct {
		name  string
		sig   syscall.Signal
		code  int
		group bool
	}{
		{"terminate", syscall.SIGTERM, 7, false},
		{"interrupt", syscall.SIGINT, 3, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestForegroundHelper$")
			cmd.Env = append(os.Environ(), "SKY_FOREGROUND_TEST_DIR="+dir)
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}()
			var pid int
			for ctx.Err() == nil {
				if data, err := os.ReadFile(filepath.Join(dir, "ready")); err == nil {
					pid, _ = strconv.Atoi(string(data))
					if pid > 0 {
						break
					}
				}
				time.Sleep(10 * time.Millisecond)
			}
			if pid == 0 {
				t.Fatal("child did not start")
			}
			// Clean up only the test-owned process group if an assertion fails.
			defer func() { _ = syscall.Kill(-pid, syscall.SIGKILL) }()
			target := cmd.Process.Pid
			if tc.group {
				target = -target
			}
			if err := syscall.Kill(target, tc.sig); err != nil {
				t.Fatal(err)
			}
			var exitErr *exec.ExitError
			if err := cmd.Wait(); !errors.As(err, &exitErr) || exitErr.ExitCode() != tc.code {
				t.Fatalf("exit=%v, want %d", err, tc.code)
			}
			if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
				t.Fatalf("child still exists: %v", err)
			}
			if tc.group {
				if data, err := os.ReadFile(filepath.Join(dir, "cleanup")); err != nil || string(data) != "cleaned\n" {
					t.Fatalf("cleanup = %q, %v", data, err)
				}
			}
		})
	}
}
