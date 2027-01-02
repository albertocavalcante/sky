package linter

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// oldWorkspace writes files whose last change is long enough ago to identify them.
func oldWorkspace(t *testing.T, files map[string]string) *os.Root {
	t.Helper()
	if !hasChangeTime {
		t.Skip("files have no state here")
	}
	dir := t.TempDir()
	for name, content := range files {
		writeIn(t, dir, name, content)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	if traceableDevice(root) == 0 {
		t.Skip("the file system of the temporary directory does not keep the time of a change")
	}
	time.Sleep(settleTime + 100*time.Millisecond)
	return root
}

func writeIn(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// inLint returns the files as one lint sees them.
func inLint(t *testing.T, root *os.Root) *workspaceFiles {
	t.Helper()
	files := &workspaceFiles{open: func() *os.Root { return root }}
	t.Cleanup(files.close)
	return files
}

func TestFileState(t *testing.T) {
	root := oldWorkspace(t, map[string]string{
		"top.bzl": "", "pkg/a.bzl": "a = 1\n", "other/a.bzl": "a = 3\n", "x/y/a.bzl": "", "tools/b.bzl": "", "x/b.bzl": "",
	})
	dir := root.Name()
	outside := t.TempDir()
	writeIn(t, outside, "a.bzl", "")
	must(t, os.Symlink(filepath.Join(outside, "a.bzl"), filepath.Join(dir, "link.bzl")))
	must(t, os.Symlink("pkg/a.bzl", filepath.Join(dir, "inner.bzl")))
	must(t, os.Symlink(outside, filepath.Join(dir, "linked")))
	must(t, os.Symlink("../x/y", filepath.Join(dir, "tools", "up")))
	writeIn(t, dir, "pkg/new.bzl", "")

	for _, name := range []string{"top.bzl", "pkg/a.bzl", "x/y/a.bzl"} {
		_, read, err := inLint(t, root).read(name)
		must(t, err)
		if state := inLint(t, root).state(name); !state.Known() || state.Absent() || state != read {
			t.Errorf("%s did not change: read as %+v, then %+v", name, read, state)
		}
	}
	for _, name := range []string{"none.bzl", "pkg/none.bzl", "no/none.bzl"} {
		if _, read, err := inLint(t, root).read(name); err == nil || !read.Absent() || inLint(t, root).state(name) != read {
			t.Errorf("%s: read as %+v, %v", name, read, err)
		}
	}
	// Among them are a file that changed just now, and a path that leads to
	// x/b.bzl although its text suggests tools/b.bzl.
	for _, name := range []string{"link.bzl", "inner.bzl", "linked/a.bzl", "pkg", ".", "../a.bzl", outside, "pkg/new.bzl", "tools/up/../b.bzl"} {
		if state := inLint(t, root).state(name); state.Known() {
			t.Errorf("%s has the state %+v", name, state)
		}
	}
}

// Neither the size nor the time that a program can set gives this change away.
func TestFileStateAfterChange(t *testing.T) {
	root := oldWorkspace(t, map[string]string{"pkg/a.bzl": "a = 1\n"})
	path := filepath.Join(root.Name(), "pkg", "a.bzl")
	_, before, err := inLint(t, root).read("pkg/a.bzl")
	must(t, err)
	info, err := os.Stat(path)
	must(t, err)
	must(t, os.WriteFile(path, []byte("a = 2\n"), 0o644))
	must(t, os.Chtimes(path, info.ModTime(), info.ModTime()))
	time.Sleep(settleTime + 100*time.Millisecond)
	if after := inLint(t, root).state("pkg/a.bzl"); !after.Known() || after == before {
		t.Errorf("state %+v after a change, %+v before", after, before)
	}
}

// A lint keeps directories open. If another one takes the place of an open one, the
// state that comes with a read is still that of the file that was read.
func TestFileStateOfSwappedDirectory(t *testing.T) {
	root := oldWorkspace(t, map[string]string{"pkg/a.bzl": "a = 1\n", "new/a.bzl": "a = 2\n"})
	path := func(name string) string { return filepath.Join(root.Name(), name) }
	files := inLint(t, root)
	old := files.state("pkg/a.bzl")
	must(t, os.Rename(path("pkg"), path("old")))
	must(t, os.Rename(path("new"), path("pkg")))
	data, read, err := files.read("pkg/a.bzl")
	must(t, err)
	if string(data) != "a = 2\n" || read == old {
		t.Errorf("read %q as %+v, the state of the old file is %+v", data, read, old)
	}
	if now := inLint(t, root).state("pkg/a.bzl"); now.Known() && now != read {
		t.Errorf("the next lint sees %+v, want %+v", now, read)
	}
}

func TestFileStateWithoutWorkspace(t *testing.T) {
	files := &workspaceFiles{open: func() *os.Root { return nil }}
	if files.state("a.bzl").Known() {
		t.Error("a file has a state without a workspace")
	}
}

func TestFileStateLimitsOpenDirectories(t *testing.T) {
	root := oldWorkspace(t, nil)
	files := inLint(t, root)
	for i := range 2 * maxOpenDirs {
		dir := string(rune('A'+i/26)) + "x" + string(rune('a'+i%26))
		must(t, root.Mkdir(dir, 0o755))
		if !files.state(dir + "/none.bzl").Absent() {
			t.Errorf("%s: want no file", dir)
		}
	}
	if len(files.dirs) != maxOpenDirs {
		t.Errorf("%d open directories, want %d", len(files.dirs), maxOpenDirs)
	}
}
