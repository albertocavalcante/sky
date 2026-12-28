package workspacecheck

import (
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

// None of these tests calls Invalidate or Reset, as in an editor that does not
// report changed files.

const (
	chainMain = "load(\":a.bzl\", \"A\")\n"
	chainA    = "load(\"//sub:b.bzl\", \"B\")\nA = B\n"
	chainB    = "load(\"//:main.bzl\", \"M\")\nB = 1\n"
	devTool   = "bazel_dep(name = \"tool\", version = \"1.0.0\", dev_dependency = True)\n"
)

func removeFile(t *testing.T, root, rel string) {
	t.Helper()
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
		t.Fatal(err)
	}
}

func TestDiskChangesWithoutInvalidation(t *testing.T) {
	base := map[string]string{"WORKSPACE": "", "MODULE.bazel": "module(name = \"demo\")\n", "BUILD.bazel": ""}
	cycle := map[string]string{"a.bzl": chainA, "sub/BUILD.bazel": "", "sub/b.bzl": chainB}
	for _, tc := range []struct {
		name          string
		main          string
		files         map[string]string
		write         map[string]string
		remove        []string
		before, after []string
	}{
		{
			name:   "changed library",
			main:   "load(\":lib.bzl\", \"new\")\n",
			files:  map[string]string{"lib.bzl": "def old():\n    pass\n"},
			write:  map[string]string{"lib.bzl": "def new(name):\n    pass\n"},
			before: []string{CodeLoadMissingSymbol},
		},
		{
			name:   "library fixed after a parse error",
			main:   "load(\":lib.bzl\", \"new\")\n",
			files:  map[string]string{"lib.bzl": "def broken(\n"},
			write:  map[string]string{"lib.bzl": "old = 1\n"},
			before: []string{},
			after:  []string{CodeLoadMissingSymbol},
		},
		{
			name:   "added library closes a cycle",
			main:   chainMain,
			files:  map[string]string{"a.bzl": chainA, "sub/BUILD.bazel": ""},
			write:  map[string]string{"sub/b.bzl": chainB},
			before: []string{},
			after:  []string{CodeLoadCycle},
		},
		{
			name:   "deleted library opens a cycle",
			main:   chainMain,
			files:  cycle,
			remove: []string{"sub/b.bzl"},
			before: []string{CodeLoadCycle},
		},
		{
			name:   "changed library opens a cycle",
			main:   chainMain,
			files:  cycle,
			write:  map[string]string{"sub/b.bzl": "B = 1\n"},
			before: []string{CodeLoadCycle},
		},
		{
			name:   "added BUILD.bazel closes a cycle",
			main:   chainMain,
			files:  map[string]string{"a.bzl": chainA, "sub/b.bzl": chainB},
			write:  map[string]string{"sub/BUILD.bazel": ""},
			before: []string{},
			after:  []string{CodeLoadCycle},
		},
		{
			name:   "deleted BUILD.bazel opens a cycle",
			main:   chainMain,
			files:  cycle,
			remove: []string{"sub/BUILD.bazel"},
			before: []string{CodeLoadCycle},
		},
		{
			name:   "added .bazelignore opens a cycle",
			main:   chainMain,
			files:  cycle,
			write:  map[string]string{".bazelignore": "sub\n"},
			before: []string{CodeLoadCycle},
		},
		{
			name:   "changed module name opens a cycle",
			main:   chainMain,
			files:  map[string]string{"a.bzl": "load(\"@demo//sub:b.bzl\", \"B\")\nA = B\n", "sub/BUILD.bazel": "", "sub/b.bzl": chainB},
			write:  map[string]string{"MODULE.bazel": "module(name = \"renamed\")\n"},
			before: []string{CodeLoadCycle},
		},
		{
			name:   "changed MODULE.bazel",
			main:   "load(\"@tool//:t.bzl\", \"T\")\n",
			write:  map[string]string{"MODULE.bazel": "module(name = \"demo\")\n" + devTool},
			before: []string{},
			after:  []string{CodeBzlmodDevDepLeak},
		},
		{
			name:   "changed included segment",
			main:   "load(\"@tool//:t.bzl\", \"T\")\n",
			files:  map[string]string{"MODULE.bazel": "module(name = \"demo\")\ninclude(\"//:dev.MODULE.bazel\")\n", "dev.MODULE.bazel": devTool},
			write:  map[string]string{"dev.MODULE.bazel": ""},
			before: []string{CodeBzlmodDevDepLeak},
		},
		{
			name:   "deleted MODULE.bazel beside WORKSPACE",
			main:   "load(\"@tool//:t.bzl\", \"T\")\n",
			files:  map[string]string{"MODULE.bazel": "module(name = \"demo\")\n" + devTool},
			remove: []string{"MODULE.bazel"},
			before: []string{CodeBzlmodDevDepLeak},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFiles(t, root, base)
			writeFiles(t, root, tc.files)
			writeFiles(t, root, map[string]string{"main.bzl": tc.main})
			c := New(Options{})
			check := func(c *Checker) []string {
				return codesOf(c.CheckFile(filepath.Join(root, "main.bzl"), []byte(tc.main)))
			}
			if got := check(c); !slices.Equal(got, tc.before) {
				t.Fatalf("before the change: %v, want %v", got, tc.before)
			}
			writeFiles(t, root, tc.write)
			for _, rel := range tc.remove {
				removeFile(t, root, rel)
			}
			if got := check(New(Options{})); !slices.Equal(got, tc.after) {
				t.Fatalf("a new checker after the change: %v, want %v", got, tc.after)
			}
			if got := check(c); !slices.Equal(got, tc.after) {
				t.Errorf("after the change: %v, want %v", got, tc.after)
			}
		})
	}
}

// The replacement has the size and time of the original, so only the identity
// of the file tells them apart.
func TestLibraryReplacedByRename(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"MODULE.bazel": "", "BUILD.bazel": "", "lib.bzl": "OLD = 1\n", "next.bzl": "NEW = 1\n",
	})
	lib, next := filepath.Join(root, "lib.bzl"), filepath.Join(root, "next.bzl")
	when := time.Unix(1_700_000_000, 0)
	for _, p := range []string{lib, next} {
		if err := os.Chtimes(p, when, when); err != nil {
			t.Fatal(err)
		}
	}
	c := New(Options{})
	check := func() []string {
		return codesOf(c.CheckFile(filepath.Join(root, "BUILD.bazel"), []byte("load(\":lib.bzl\", \"NEW\")\n")))
	}
	if got := check(); !slices.Equal(got, []string{CodeLoadMissingSymbol}) {
		t.Fatalf("before the rename: %v", got)
	}
	if err := os.Rename(next, lib); err != nil {
		t.Fatal(err)
	}
	if got := check(); len(got) != 0 {
		t.Errorf("after the rename: %v, want none", got)
	}
}

// The file is replaced after its state was taken and before it is read, and the
// original comes back later. Its state must not lead to the other content.
func TestFileReplacedBeforeRead(t *testing.T) {
	const module = "module(name = \"demo\")\n"
	for _, tc := range []struct{ file, original, replacement, code string }{
		{"lib.bzl", "OLD = 1\n", "NEW = 1\n", CodeLoadMissingSymbol},
		{"MODULE.bazel", module + devTool, module, CodeBzlmodDevDepLeak},
	} {
		t.Run(tc.file, func(t *testing.T) {
			root := t.TempDir()
			writeFiles(t, root, map[string]string{"MODULE.bazel": module, "BUILD.bazel": "", "lib.bzl": "NEW = 1\n"})
			writeFiles(t, root, map[string]string{tc.file: tc.original})
			path, saved := filepath.Join(root, tc.file), filepath.Join(root, "saved")
			replaced := false
			c := New(Options{ReadFile: func(p string) ([]byte, error) {
				if p == path && !replaced {
					replaced = true
					if err := os.Rename(path, saved); err != nil {
						t.Error(err)
					}
					writeFiles(t, root, map[string]string{tc.file: tc.replacement})
				}
				return os.ReadFile(p)
			}})
			check := func() []string {
				src := []byte("load(\":lib.bzl\", \"NEW\")\nload(\"@tool//:t.bzl\", \"T\")\n")
				return codesOf(c.CheckFile(filepath.Join(root, "main.bzl"), src))
			}
			if got := check(); len(got) != 0 {
				t.Fatalf("with the replacement: %v, want none", got)
			}
			if err := os.Rename(saved, path); err != nil {
				t.Fatal(err)
			}
			if got := check(); !slices.Equal(got, []string{tc.code}) {
				t.Errorf("with the original: %v, want %s", got, tc.code)
			}
		})
	}
}

// A change of permissions keeps the size and time of the file.
func TestLibraryBecomesReadable(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"MODULE.bazel": "", "BUILD.bazel": "", "lib.bzl": "OLD = 1\n"})
	lib := filepath.Join(root, "lib.bzl")
	denied := true
	c := New(Options{ReadFile: func(p string) ([]byte, error) {
		if denied && p == lib {
			return nil, os.ErrPermission
		}
		return os.ReadFile(p)
	}})
	check := func() []string {
		return codesOf(c.CheckFile(filepath.Join(root, "BUILD.bazel"), []byte("load(\":lib.bzl\", \"NEW\")\n")))
	}
	if got := check(); len(got) != 0 {
		t.Fatalf("while lib.bzl cannot be read: %v, want none", got)
	}
	denied = false
	if err := os.Chmod(lib, 0o400); err != nil {
		t.Fatal(err)
	}
	if got := check(); !slices.Equal(got, []string{CodeLoadMissingSymbol}) {
		t.Errorf("once it can: %v, want %s", got, CodeLoadMissingSymbol)
	}
}

// Opening a new file invalidates that file only, not the library that loads it.
func TestUnsavedFileClosesCycle(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"MODULE.bazel": "", "BUILD.bazel": "", "sub/BUILD.bazel": "", "main.bzl": chainMain, "a.bzl": chainA,
	})
	unsaved := filepath.Join(root, "sub", "b.bzl")
	open := false
	c := New(Options{
		ReadFile: func(p string) ([]byte, error) {
			if open && p == unsaved {
				return []byte(chainB), nil
			}
			return os.ReadFile(p)
		},
		FileExists: func(p string) bool { return open && p == unsaved },
	})
	if got := codesOf(checkOne(t, c, root, "main.bzl")); len(got) != 0 {
		t.Fatalf("before the file is open: %v, want none", got)
	}
	open = true
	c.Invalidate(unsaved)
	if got := codesOf(checkOne(t, c, root, "main.bzl")); !slices.Equal(got, []string{CodeLoadCycle}) {
		t.Errorf("with the file open: %v, want %s", got, CodeLoadCycle)
	}
}

func TestAddedModuleFile(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"WORKSPACE": "", "BUILD.bazel": ""})
	c := New(Options{})
	check := func() []string {
		return codesOf(c.CheckFile(filepath.Join(root, "main.bzl"), []byte("load(\"@tool//:t.bzl\", \"T\")\n")))
	}
	if got := check(); len(got) != 0 {
		t.Fatalf("without MODULE.bazel: %v, want none", got)
	}
	writeFiles(t, root, map[string]string{"MODULE.bazel": "module(name = \"demo\")\n" + devTool})
	if got := check(); !slices.Equal(got, []string{CodeBzlmodDevDepLeak}) {
		t.Errorf("with MODULE.bazel: %v, want %s", got, CodeBzlmodDevDepLeak)
	}
}

func TestConcurrentChecksSeeDiskChanges(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"MODULE.bazel": "", "BUILD.bazel": "", "lib.bzl": "V = 1\n"})
	c := New(Options{})
	check := func() []string {
		return codesOf(c.CheckFile(filepath.Join(root, "main.bzl"), []byte("load(\":lib.bzl\", \"NEW\")\n")))
	}
	for i := range 20 {
		// Checks run while the file changes, and may see either content.
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() { _ = check() })
		}
		content, want := "NEW = 1\n", 0
		if i%2 == 0 {
			content, want = "OTHER = 1\n", 1
		}
		writeFiles(t, root, map[string]string{"lib.bzl": content})
		wg.Wait()
		if got := check(); len(got) != want {
			t.Fatalf("round %d: %v, want %d diagnostics", i, got, want)
		}
	}
}

// An editor can rewrite a file in place at the same length, which leaves only
// the modification time to tell the versions apart.
func TestDiskChangeOfTheSameSize(t *testing.T) {
	const main = "load(\":lib.bzl\", \"NEW\")\n"
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"MODULE.bazel": "", "BUILD.bazel": "", "lib.bzl": "OLD = 1\n", "main.bzl": main})
	c := New(Options{})
	check := func() []string {
		return codesOf(c.CheckFile(filepath.Join(root, "main.bzl"), []byte(main)))
	}
	if got := check(); !slices.Equal(got, []string{CodeLoadMissingSymbol}) {
		t.Fatalf("before the change: %v", got)
	}

	lib := filepath.Join(root, "lib.bzl")
	before, err := os.Stat(lib)
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, root, map[string]string{"lib.bzl": "NEW = 1\n"})
	later := before.ModTime().Add(time.Second)
	if err := os.Chtimes(lib, later, later); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(lib)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || before.Size() != after.Size() {
		t.Fatal("the file was not rewritten in place at the same size")
	}
	if got := check(); len(got) != 0 {
		t.Fatalf("after the change: %v, want none", got)
	}
}
