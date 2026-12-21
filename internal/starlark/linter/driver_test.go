package linter

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func TestSclRetainsDefaultParsing(t *testing.T) {
	src := []byte("x = struct(a = 1)\n")
	got, err := parseFile(src, "defs.scl", filekind.KindScl)
	want, otherErr := parseFile(src, "defs.scl", filekind.KindUnknown)
	if err != nil || otherErr != nil || got.Type != want.Type {
		t.Fatalf("scl parse differs from default: %v, %v", err, otherErr)
	}
}

func TestRunReportsUnreadableFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.star")
	if err := os.WriteFile(path, []byte("x = 1\n"), 0o000); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path); err == nil {
		t.Skip("file stays readable here (running as root or without permission bits)")
	}
	result, err := NewDriver(NewRegistry()).Run(context.Background(), []string{path})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Errors) != 1 || result.Errors[0].Path != path || !strings.HasPrefix(result.Errors[0].Err.Error(), "reading file: ") {
		t.Fatalf("errors = %v", result.Errors)
	}
}

func TestWorkspaceLocatorAndReaderBoundaries(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"MODULE.bazel", "pkg/BUILD.bazel", "pkg/sub/input.bzl"} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x = 1\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	loc := newWorkspaceLocator()
	found, pkg, label := loc.locate(filepath.Join(root, "pkg/sub/input.bzl"), root)
	if found != root || pkg != "pkg" || label != "sub/input.bzl" {
		t.Errorf("got root=%q pkg=%q label=%q", found, pkg, label)
	}
	if found, _, _ := loc.locate(filepath.Join(filepath.Dir(root), "outside.bzl"), root); found != "" {
		t.Errorf("outside file got root %q", found)
	}
	handle, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = handle.Close() }()
	read := workspaceReader(handle)
	if _, err := read("pkg/sub/input.bzl"); err != nil {
		t.Errorf("inside read: %v", err)
	}
	if _, err := read("../outside.bzl"); err == nil {
		t.Error("allowed traversal")
	}
	if _, err := read(filepath.Join(root, "pkg/sub/input.bzl")); err == nil {
		t.Error("allowed absolute path")
	}
	if _, err := read("pkg"); err == nil {
		t.Error("allowed directory")
	}
	big, err := os.Create(filepath.Join(root, "large.bzl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := big.Truncate((8 << 20) + 1); err != nil {
		_ = big.Close()
		t.Fatal(err)
	}
	if err := big.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := read("large.bzl"); err == nil {
		t.Error("allowed oversized dependency")
	}
}

func TestWorkspaceLocatorDoesNotCrossExplicitBoundary(t *testing.T) {
	parent := t.TempDir()
	if err := os.WriteFile(filepath.Join(parent, "WORKSPACE"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(parent, "selected")
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "main.bzl")
	if found, _, _ := newWorkspaceLocator().locate(file, root); found != "" {
		t.Errorf("discovered workspace outside selected root: %q", found)
	}
}
