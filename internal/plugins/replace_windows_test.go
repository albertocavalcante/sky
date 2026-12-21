package plugins

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// Win32 handles without FILE_SHARE_DELETE prevent renaming a live binary.
func holdPluginWithoutDelete(t *testing.T, path string) func() {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	closeHandle := func() {
		once.Do(func() {
			if err := windows.CloseHandle(handle); err != nil {
				t.Errorf("close reader: %v", err)
			}
		})
	}
	t.Cleanup(closeHandle)
	return closeHandle
}

func TestReplacePluginBinaryWaitsForReader(t *testing.T) {
	dir := t.TempDir()
	staged, live := filepath.Join(dir, "staged"), filepath.Join(dir, "live")
	writeTestFile(t, staged, "new")
	writeTestFile(t, live, "old")
	release := holdPluginWithoutDelete(t, live)
	if err := os.Rename(staged, live); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("rename with held reader = %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(20 * time.Millisecond)
		release()
	}()
	err := replacePluginBinary(staged, live)
	<-done
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(live); err != nil || string(got) != "new" {
		t.Fatalf("live plugin = %q, %v", got, err)
	}
}

func TestRestoreBinaryRetainsBackupWhenReaderStaysOpen(t *testing.T) {
	dir := t.TempDir()
	backup, live := filepath.Join(dir, "backup"), filepath.Join(dir, "live")
	writeTestFile(t, backup, "old")
	writeTestFile(t, live, "new")
	holdPluginWithoutDelete(t, live)
	if err := restoreBinary(backup, live); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("restore with held reader = %v", err)
	}
	for path, want := range map[string]string{backup: "old", live: "new"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", path, got, err, want)
		}
	}
}
