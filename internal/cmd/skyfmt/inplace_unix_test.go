//go:build unix

package skyfmt

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const unformatted = "def foo():\n  return   1\n"

func runSkyfmt(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	code = RunWithIO(context.Background(), args, nil, &out, &errb)
	return code, out.String(), errb.String()
}

func TestWriteThroughSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.bzl")
	link := filepath.Join(dir, "link.bzl")
	if err := os.WriteFile(target, []byte(unformatted), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.bzl", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if code, _, stderr := runSkyfmt(t, "-w", link); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("symlink was replaced by a regular file (%v)", err)
	}
	if b, _ := os.ReadFile(target); string(b) != "def foo():\n    return 1\n" {
		t.Errorf("target not formatted: %q", b)
	}
	if fi, _ := os.Stat(target); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v, want 0640", fi.Mode().Perm())
	}
}

func TestWriteReadOnlyDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "f.bzl")
	if err := os.WriteFile(file, []byte(unformatted), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(dir, 0o755) }()
	code, _, stderr := runSkyfmt(t, "-w", file)
	if code != exitError || !strings.Contains(stderr, file) {
		t.Errorf("exit %d, stderr %q; want exit %d naming the file", code, stderr, exitError)
	}
	if b, _ := os.ReadFile(file); string(b) != unformatted {
		t.Errorf("file changed: %q", b)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Errorf("leftover files: %v", ents)
	}
}

// -d output must be accepted by git apply and reproduce the formatted file.
func TestDiffAppliesWithGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cases := []struct{ name, src string }{
		{"lf", unformatted},
		{"no trailing newline", "def foo():\n  return   1"},
		{"crlf", "def foo():\r\n  return   1\r\n"},
		{"crlf no trailing newline", "def foo():\r\n  return   1"},
		{"several hunks", strings.Repeat("x=1\n", 30) + "y   =   2\n" + strings.Repeat("z=3\n", 30) + "w   =   4\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			if err := os.WriteFile("f.bzl", []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			// Reference result: what -w produces on a copy.
			if err := os.WriteFile("ref.bzl", []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			if code, _, stderr := runSkyfmt(t, "-w", "ref.bzl"); code != exitOK {
				t.Fatalf("-w: exit %d: %s", code, stderr)
			}
			want, _ := os.ReadFile("ref.bzl")
			if string(want) == tc.src {
				t.Fatal("case needs formatting")
			}

			code, diff, stderr := runSkyfmt(t, "-d", "f.bzl")
			if code != exitOK || diff == "" {
				t.Fatalf("-d: exit %d, diff %q, stderr %q", code, diff, stderr)
			}
			if err := os.WriteFile("p.diff", []byte(diff), 0o644); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command("git", "apply", "--check", "p.diff").CombinedOutput(); err != nil {
				t.Fatalf("git apply --check: %v\n%s\ndiff:\n%s", err, out, diff)
			}
			if out, err := exec.Command("git", "apply", "p.diff").CombinedOutput(); err != nil {
				t.Fatalf("git apply: %v\n%s", err, out)
			}
			if got, _ := os.ReadFile("f.bzl"); string(got) != string(want) {
				t.Errorf("patched = %q, want %q", got, want)
			}
		})
	}
}

func TestWriteReadOnlyFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "ro.bzl")
	if err := os.WriteFile(file, []byte(unformatted), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o444); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runSkyfmt(t, "-w", file); code != exitError || !strings.Contains(stderr, "permission denied") {
		t.Errorf("exit %d, stderr %q; want exit %d and a permission error", code, stderr, exitError)
	}
	if b, _ := os.ReadFile(file); string(b) != unformatted {
		t.Errorf("read-only file changed: %q", b)
	}
}

func TestWriteReadOnlyDirectoryMessage(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "f.bzl")
	if err := os.WriteFile(file, []byte(unformatted), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(dir, 0o755) }()
	_, _, stderr := runSkyfmt(t, "-w", file)
	if !strings.Contains(stderr, "directory "+resolved+" is not writable") || strings.Contains(stderr, "/.t") {
		t.Errorf("stderr %q should say the directory is not writable without naming a temp file", stderr)
	}
}

// -d on an absolute path inside the working directory still applies.
func TestDiffAbsolutePathAppliesWithGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	file := filepath.Join(dir, "f.bzl")
	if err := os.WriteFile(file, []byte(unformatted), 0o644); err != nil {
		t.Fatal(err)
	}
	_, diff, _ := runSkyfmt(t, "-d", file)
	if err := os.WriteFile("p.diff", []byte(diff), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "apply", "--check", "p.diff").CombinedOutput(); err != nil {
		t.Fatalf("git apply --check: %v\n%s\n%s", err, out, diff)
	}
}

const writeHelperEnv = "SKYFMT_WRITE_HELPER"

// TestWriteHelper is the child process of TestWriteFailureKeepsOriginal.
func TestWriteHelper(t *testing.T) {
	file := os.Getenv(writeHelperEnv)
	if file == "" {
		t.Skip("child process only")
	}
	var out, errb bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-w", file}, nil, &out, &errb)
	if code == exitError && strings.Contains(errb.String(), "file too large") {
		os.Exit(3) // the write failed with EFBIG, as the size limit demands
	}
	_, _ = os.Stderr.WriteString("unexpected result: code " + strconv.Itoa(code) + ": " + errb.String())
	os.Exit(4)
}

// The data-loss repro: a write that fails midway (file size limit) must leave
// the original bytes. Reverting -w to a truncating write fails this test.
func TestWriteFailureKeepsOriginal(t *testing.T) {
	file := filepath.Join(t.TempDir(), "big.bzl")
	src := strings.Repeat("x   =   1\n", 200) // 2 KB, needs formatting
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", `ulimit -f 1 && exec "$0" -test.run='^TestWriteHelper$'`, os.Args[0])
	cmd.Env = append(os.Environ(), writeHelperEnv+"="+file)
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
