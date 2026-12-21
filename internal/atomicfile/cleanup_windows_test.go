package atomicfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCleanupRejectsReplacedTemp(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, ".temp")
	if err := os.WriteFile(name, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	original, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	info, err := original.Stat()
	if err != nil {
		t.Fatal(err)
	}
	release, err := holdTempIdentity(original, info)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := original.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(name, filepath.Join(dir, "original")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := cleanupTemp(name, info); err == nil {
		t.Fatal("deleted replacement")
	}
	got, err := os.ReadFile(name)
	if err != nil || string(got) != "replacement" {
		t.Fatalf("replacement = %q, %v", got, err)
	}
}

func TestCleanupDoesNotFollowReplacementSymlink(t *testing.T) {
	dir := t.TempDir()
	tmp, err := os.CreateTemp(dir, ".t*")
	if err != nil {
		t.Fatal(err)
	}
	name := tmp.Name()
	identity, err := tmp.Stat()
	if err != nil {
		t.Fatal(err)
	}
	release, err := holdTempIdentity(tmp, identity)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := tmp.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(name, filepath.Join(dir, "original")); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(dir, "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, name); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := cleanupTemp(name, identity); err == nil {
		t.Fatal("accepted substituted symlink")
	}
	got, err := os.ReadFile(victim)
	if err != nil || string(got) != "keep" {
		t.Fatalf("victim = %q, %v", got, err)
	}
}
