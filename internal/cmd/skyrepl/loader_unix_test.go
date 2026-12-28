//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package skyrepl

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"go.starlark.net/starlark"
)

// A pipe can be read only once, even if a file that it loads changes.
func TestPipeIsReadOnce(t *testing.T) {
	dir := t.TempDir()
	lib, pipe := filepath.Join(dir, "lib.star"), filepath.Join(dir, "pipe.star")
	if err := os.WriteFile(lib, []byte("A = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	written := make(chan error, 1)
	go func() { written <- os.WriteFile(pipe, fmt.Appendf(nil, "load(%q, \"A\")\nB = A\n", lib), 0o600) }()

	run, globals, _ := prompt(t, t.Context())
	load := fmt.Sprintf("load(%q, \"B\")\n", pipe)
	if err := run(load); err != nil {
		t.Fatal(err)
	}
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lib, []byte("A = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // releases a blocked reader if the test fails
		if f, err := os.OpenFile(pipe, os.O_RDWR, 0); err == nil {
			_ = f.Close()
		}
	})
	done := make(chan error, 1)
	go func() { done <- run(load) }()
	select {
	case err := <-done:
		if err != nil || globals["B"] != starlark.MakeInt(1) {
			t.Errorf("B = %v, error %v, want the value from before", globals["B"], err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("blocked reading the pipe again")
	}
}
