package atomicfile

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTempCollisionDoesNotReplaceExistingFile(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, ".t0000000000")
	if err := os.WriteFile(victim, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	sequence := append(make([]byte, 5), []byte{1, 2, 3, 4, 5}...)
	temp, _, err := createTempWith(0644, bytes.NewReader(sequence), func(name string, mode os.FileMode) (*os.File, error) {
		return os.OpenFile(filepath.Join(dir, name), os.O_RDWR|os.O_CREATE|os.O_EXCL, mode)
	})
	if err != nil {
		t.Fatal(err)
	}
	name := temp.Name()
	if err := temp.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(victim); err != nil || string(got) != "keep" {
		t.Fatalf("victim = %q, %v", got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("temp leftovers: %v, %v", entries, err)
	}
}

func TestReadOnlyNewFileLeavesNoProbe(t *testing.T) {
	dir := t.TempDir()
	if err := Write(filepath.Join(dir, "result"), []byte("content"), 0444); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "result" {
		t.Fatalf("temporary files remain: %v, %v", entries, err)
	}
}

func TestWriteExactFailureRemovesReadOnlyTemp(t *testing.T) {
	dir := t.TempDir()
	destination := filepath.Join(dir, "destination")
	if err := os.Mkdir(destination, 0755); err != nil {
		t.Fatal(err)
	}
	if err := WriteExact(destination, []byte("secret"), 0444); err == nil {
		t.Fatal("expected rename failure")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "destination" {
		t.Fatalf("temporary file remains: %v, %v", entries, err)
	}
}

func TestWriteIgnoresPredictableTmp(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "out.json")
	victim := filepath.Join(dir, "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, p+".tmp"); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := Write(p, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(victim); !strings.HasPrefix(string(b), "keep") {
		t.Errorf("victim clobbered: %q", b)
	}
}

func TestWriteMaxLengthBasename(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, strings.Repeat("a", 255))
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Skipf("filesystem rejects a 255-byte name: %v", err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	for range 2 { // new file, then replace
		if err := Write(p, []byte("data"), 0o644); err != nil {
			t.Fatalf("Write with 255-byte basename: %v", err)
		}
	}
	if b, _ := os.ReadFile(p); string(b) != "data" {
		t.Errorf("content = %q", b)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Errorf("leftover files: %v", ents)
	}
}

func TestVerifyTempIdentityRejectsReplacement(t *testing.T) {
	dir := t.TempDir()
	tmp, err := os.CreateTemp(dir, ".t*")
	if err != nil {
		t.Fatal(err)
	}
	name := tmp.Name()
	info, err := tmp.Stat()
	if err != nil {
		t.Fatal(err)
	}
	release, err := holdTempIdentity(tmp, info)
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
	if err := os.WriteFile(name, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyTempIdentity(name, info); err == nil {
		t.Fatal("accepted replacement")
	}
	if err := cleanupTemp(name, info); err == nil {
		t.Fatal("accepted replacement cleanup")
	}
	data, err := os.ReadFile(name)
	if err != nil || string(data) != "replacement" {
		t.Fatalf("replacement=%q err=%v", data, err)
	}
}
