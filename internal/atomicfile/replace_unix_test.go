//go:build unix

package atomicfile

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const helperEnv = "ATOMICFILE_REPLACE_HELPER"

// TestReplaceHelper is not a test: it is the child process of
// TestReplaceFailedWriteKeepsOriginal, which runs it under a file size limit.
func TestReplaceHelper(t *testing.T) {
	path := os.Getenv(helperEnv)
	if path == "" {
		t.Skip("child process only")
	}
	if err := Replace(path, []byte(strings.Repeat("new\n", 1024)), 0o644); err == nil {
		os.Exit(0)
	}
	os.Exit(3)
}

// A write that fails midway (here: RLIMIT_FSIZE, the repro from the bug report)
// must leave the original bytes and no temporary file behind.
func TestReplaceFailedWriteKeepsOriginal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.bzl")
	orig := strings.Repeat("old\n", 512) // 2 KiB
	if err := os.WriteFile(path, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", `ulimit -f 1 && exec "$0" -test.run='^TestReplaceHelper$'`, os.Args[0])
	cmd.Env = append(os.Environ(), helperEnv+"="+path)
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 3 {
		// 3 is the child's "Replace returned an error" exit. Anything else
		// (success, a signal, a crash) means the scenario did not happen.
		t.Fatalf("child did not fail the write cleanly (err=%v): %s", err, out)
	}
	if got, _ := os.ReadFile(path); string(got) != orig {
		t.Errorf("original damaged: %d bytes, want %d", len(got), len(orig))
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Errorf("leftover files: %v", ents)
	}
}

func TestReplaceFollowsSymlink(t *testing.T) {
	dir := t.TempDir()
	realDir := filepath.Join(dir, "real")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(realDir, "t.bzl")
	if err := os.WriteFile(target, []byte("old"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o640); err != nil { // independent of the umask
		t.Fatal(err)
	}
	mid := filepath.Join(dir, "mid")
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, mid); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink("mid", link); err != nil { // chain, relative
		t.Fatal(err)
	}
	if err := Replace(link, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, l := range []string{link, mid} {
		if fi, err := os.Lstat(l); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%s is no longer a symlink (%v)", l, err)
		}
	}
	if b, _ := os.ReadFile(target); string(b) != "new" {
		t.Errorf("target = %q", b)
	}
	if fi, _ := os.Stat(target); fi.Mode().Perm() != 0o640 {
		t.Errorf("target mode = %v, want 0640", fi.Mode().Perm())
	}
	for _, d := range []string{dir, realDir} {
		for _, e := range mustReadDir(t, d) {
			if strings.HasPrefix(e, ".t") {
				t.Errorf("temporary file left in %s: %s", d, e)
			}
		}
	}
}

func TestReplaceDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "missing"), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := Replace(link, []byte("x"), 0o644); err == nil {
		t.Fatal("expected an error for a dangling symlink")
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("dangling symlink was replaced (%v)", err)
	}
}

func TestReplaceNewFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "new.bzl")
	if err := Replace(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "x" {
		t.Errorf("content = %q", b)
	}
}

func TestReplaceReadOnlyDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "f.bzl")
	if err := os.WriteFile(p, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(dir, 0o755) }()
	err := Replace(p, []byte("new"), 0o644)
	if err == nil {
		t.Fatal("expected an error for a read-only directory")
	}
	if msg := err.Error(); !strings.Contains(msg, dir) || !strings.Contains(msg, "not writable") || strings.Contains(strings.ReplaceAll(msg, dir, ""), "/.t") {
		t.Errorf("error should name the directory and not the temp file: %v", err)
	}
	if !errors.Is(err, fs.ErrPermission) {
		t.Errorf("error should wrap fs.ErrPermission: %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "old" {
		t.Errorf("file changed: %q", b)
	}
	if got := mustReadDir(t, dir); len(got) != 1 {
		t.Errorf("leftover files: %v", got)
	}
}

// An in-place write to a read-only file fails (as gofmt -w does); the atomic
// rename must not bypass that.
func TestReplaceReadOnlyFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "ro.bzl")
	if err := os.WriteFile(p, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o444); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.bzl")
	if err := os.Symlink("ro.bzl", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for _, path := range []string{p, link} {
		if err := Replace(path, []byte("new"), 0o644); !errors.Is(err, fs.ErrPermission) {
			t.Errorf("Replace(%s) = %v, want a permission error", path, err)
		}
	}
	if b, _ := os.ReadFile(p); string(b) != "old" {
		t.Errorf("file changed: %q", b)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o444 {
		t.Errorf("mode = %v", fi.Mode().Perm())
	}
	if got := mustReadDir(t, dir); len(got) != 2 {
		t.Errorf("leftover files: %v", got)
	}
}

func TestReplaceRefusesNonRegularFiles(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "pipe.bzl")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	for _, p := range []string{fifo, sub} {
		go func() { done <- Replace(p, []byte("x"), 0o644) }()
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), "not a regular file") || strings.Contains(err.Error(), "FIFO") != (p == fifo) {
				t.Errorf("Replace(%s) = %v, want a not-a-regular-file error", p, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("Replace(%s) blocked", p)
		}
	}
	if fi, err := os.Lstat(fifo); err != nil || fi.Mode()&os.ModeNamedPipe == 0 {
		t.Errorf("FIFO was replaced (%v)", err)
	}
	if fi, err := os.Lstat(sub); err != nil || !fi.IsDir() {
		t.Errorf("directory was replaced (%v)", err)
	}
}

func mustReadDir(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	return names
}

func TestReplaceMessagesNameTheFileType(t *testing.T) {
	dir := t.TempDir()
	err := Replace(dir, []byte("x"), 0o644)
	if err == nil || !strings.Contains(err.Error(), "is a directory") || strings.Contains(err.Error(), "d---") {
		t.Errorf("directory target: %v", err)
	}
}

func TestReplaceNewFileInReadOnlyDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(dir, 0o755) }()
	err := Replace(filepath.Join(dir, "new.bzl"), []byte("x"), 0o644)
	if err == nil || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("err = %v, want a permission error", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "directory "+dir+" is not writable") || !strings.Contains(msg, "write new.bzl") || strings.Contains(msg, "replace") || strings.Contains(strings.ReplaceAll(msg, dir, ""), "/.t") {
		t.Errorf("message = %q", msg)
	}
}

// Only a failure to create the temporary file means "directory not writable".
// Other permission errors (for example rename in a sticky directory) keep
// their own text.
func TestExplainWriteErrorKeepsOtherErrors(t *testing.T) {
	rename := &os.LinkError{Op: "rename", Old: "/d/.t1", New: "/d/f.bzl", Err: syscall.EPERM}
	if got := explainWriteError(rename, "/d/f.bzl", true); got != error(rename) {
		t.Errorf("rename error rewritten: %v", got)
	}
	elsewhere := &fs.PathError{Op: "open", Path: "/other/.t1", Err: syscall.EACCES}
	if got := explainWriteError(elsewhere, "/d/f.bzl", true); got != error(elsewhere) {
		t.Errorf("unrelated open error rewritten: %v", got)
	}
	tmp := &fs.PathError{Op: "open", Path: "/d/.t1", Err: syscall.EACCES}
	got := explainWriteError(tmp, "/d/f.bzl", true)
	if !strings.Contains(got.Error(), "directory /d is not writable") || !errors.Is(got, syscall.EACCES) || strings.Contains(got.Error(), ".t1") {
		t.Errorf("temp-file error = %v", got)
	}
}

// Opening a FIFO without a reader must fail rather than block, which is what
// protects Replace from a target swapped for a FIFO after its type check.
func TestOpenNonblockDoesNotBlockOnFIFO(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "p")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		f, err := os.OpenFile(fifo, os.O_WRONLY|openNonblock, 0)
		if err == nil {
			_ = f.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("open of a reader-less FIFO succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("open blocked")
	}
}
