//go:build unix

package skylint

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const fixHelperEnv = "SKYLINT_FIX_HELPER"

// TestFixHelper is the child process of TestFixWriteFailureKeepsOriginal.
func TestFixHelper(t *testing.T) {
	file := os.Getenv(fixHelperEnv)
	if file == "" {
		t.Skip("child process only")
	}
	var out, errb bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--fix", file}, nil, &out, &errb)
	if code == exitError && strings.Contains(errb.String(), "failed to write fixes") {
		os.Exit(3)
	}
	os.Exit(0)
}

// A --fix write that fails midway (file size limit) must leave the original.
func TestFixWriteFailureKeepsOriginal(t *testing.T) {
	file := filepath.Join(t.TempDir(), "big.bzl")
	src := fixableSrc + strings.Repeat("# padding so the file needs more than one block\n", 30)
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", `ulimit -f 1 && exec "$0" -test.run='^TestFixHelper$'`, os.Args[0])
	cmd.Env = append(os.Environ(), fixHelperEnv+"="+file)
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 3 {
		t.Fatalf("child did not fail the write cleanly (err=%v): %s", err, out)
	}
	if b, _ := os.ReadFile(file); string(b) != src {
		t.Errorf("original damaged: %d bytes, want %d", len(b), len(src))
	}
	if ents, _ := os.ReadDir(filepath.Dir(file)); len(ents) != 1 {
		t.Errorf("leftover files: %v", ents)
	}
}
