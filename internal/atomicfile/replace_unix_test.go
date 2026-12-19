//go:build unix

package atomicfile

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
	cmd := exec.Command("sh", "-c", `ulimit -f 1 && exec "$0" -test.run='^TestReplaceHelper$'`, os.Args[0])
	cmd.Env = append(os.Environ(), helperEnv+"="+path)
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 3 {
		t.Skipf("file size limit did not make the write fail (err=%v): %s", err, out)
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
	if err := Replace(p, []byte("new"), 0o644); err == nil {
		t.Fatal("expected an error for a read-only directory")
	}
	if b, _ := os.ReadFile(p); string(b) != "old" {
		t.Errorf("file changed: %q", b)
	}
	if got := mustReadDir(t, dir); len(got) != 1 {
		t.Errorf("leftover files: %v", got)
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
