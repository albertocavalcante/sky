//go:build unix

package tester

import (
	"os"
	"path/filepath"
	"testing"
)

// Updating a snapshot must never truncate the committed one first, and must
// write through a symlinked snapshot file.
func TestWriteSnapshotIsAtomicAndFollowsSymlinks(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.snap")
	link := filepath.Join(dir, "x.snap")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.snap", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	sm := &SnapshotManager{}
	if err := sm.writeSnapshot(link, "new"); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("symlink was replaced (%v)", err)
	}
	if b, _ := os.ReadFile(target); string(b) != "new" {
		t.Errorf("target = %q", b)
	}

	if os.Geteuid() == 0 {
		return
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(dir, 0o755) }()
	if err := sm.writeSnapshot(target, "newer"); err == nil {
		t.Error("expected an error for a read-only directory")
	}
	if b, _ := os.ReadFile(target); string(b) != "new" {
		t.Errorf("snapshot changed after a failed write: %q", b)
	}
}
