package linter

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	bazelworkspace "github.com/albertocavalcante/bazel-workspace-go"
	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/parsecompat"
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
	loc := bazelworkspace.NewLocator()
	found, ok := loc.Locate(filepath.Join(root, "pkg/sub/input.bzl"), root)
	if !ok || found.Root != root || found.Package != "pkg" || found.Label != "sub/input.bzl" {
		t.Errorf("got ok=%v root=%q pkg=%q label=%q", ok, found.Root, found.Package, found.Label)
	}
	if outside, ok := loc.Locate(filepath.Join(filepath.Dir(root), "outside.bzl"), root); ok {
		t.Errorf("outside file got root %q", outside.Root)
	}
	handle, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = handle.Close() }()
	read := (&workspaceFiles{open: func() *os.Root { return handle }}).read
	if _, _, err := read("pkg/sub/input.bzl"); err != nil {
		t.Errorf("inside read: %v", err)
	}
	if _, _, err := read("../outside.bzl"); err == nil {
		t.Error("allowed traversal")
	}
	if _, _, err := read(filepath.Join(root, "pkg/sub/input.bzl")); err == nil {
		t.Error("allowed absolute path")
	}
	if _, _, err := read("pkg"); err == nil {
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
	if _, _, err := read("large.bzl"); err == nil {
		t.Error("allowed oversized dependency")
	}
}

func TestWorkspaceLocatorRemembersDirectories(t *testing.T) {
	top := t.TempDir()
	for _, name := range []string{"a/MODULE.bazel", "a/BUILD", "a/b/c/BUILD.bazel", "a/b/c/d/e/x", "a/b/f/x", "a/n/WORKSPACE", "a/n/m/x", "a/n/b/c/x", "o/x"} {
		p := filepath.Join(top, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want := []struct{ file, root, pkg, label string }{
		{"a/b/c/d/e/x.bzl", "a", "b/c", "d/e/x.bzl"},
		{"a/b/c/d/x.bzl", "a", "b/c", "d/x.bzl"},
		{"a/b/f/x.bzl", "a", "", "b/f/x.bzl"},
		{"a/b/x.bzl", "a", "", "b/x.bzl"},
		{"a/n/m/x.bzl", "a/n", "", "m/x.bzl"},
		// b/c is a package in the workspace a, and not in a/n.
		{"a/n/b/c/x.bzl", "a/n", "", "b/c/x.bzl"},
		{"a/x.bzl", "a", "", "x.bzl"},
		{"o/x.bzl", "", "", ""},
	}
	check := func(limit string) {
		loc := bazelworkspace.NewLocator()
		// Also in the other order, so that each directory comes from the cache once.
		backward := slices.Clone(want)
		slices.Reverse(backward)
		for _, w := range slices.Concat(want, backward) {
			if w.root != "" {
				w.root = filepath.Join(top, w.root)
			}
			got, _ := loc.Locate(filepath.Join(top, w.file), limit)
			if got.Root != w.root || got.Package != w.pkg || got.Label != w.label {
				t.Errorf("limit %q, %s: root=%q pkg=%q label=%q", limit, w.file, got.Root, got.Package, got.Label)
			}
		}
	}
	check("")
	check(top)

	loc, file := bazelworkspace.NewLocator(), filepath.Join(top, "a/b/x.bzl")
	if got, _ := loc.Locate(file, ""); got.Root != filepath.Join(top, "a") {
		t.Errorf("without a limit: root=%q", got.Root)
	}
	if got, _ := loc.Locate(file, filepath.Join(top, "a/b")); got.Root != "" {
		t.Errorf("the cache leads above the limit: root=%q", got.Root)
	}
}

// The editor keeps one driver, so a later lint must see new marker files.
func TestDriverSeesNewWorkspaceMarkers(t *testing.T) {
	top := t.TempDir()
	path := filepath.Join(top, "a", "x.bzl")
	write := func(name string) {
		t.Helper()
		p := filepath.Join(top, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x = 1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var pkg, label string
	registry := NewRegistry()
	if err := registry.Register(&Rule{Name: "probe", Run: func(pass *Pass) (any, error) {
		pkg, label = pass.File.Pkg, pass.File.Label
		return nil, nil
	}}); err != nil {
		t.Fatal(err)
	}
	d := NewDriver(registry)
	lints := map[string]func() error{
		"Run":        func() error { _, err := d.Run(context.Background(), []string{path}); return err },
		"RunContent": func() error { _, err := d.RunContent(path, []byte("x = 1\n")); return err },
		"RunContentInWorkspace": func() error {
			_, err := d.RunContentInWorkspace(path, []byte("x = 1\n"), top)
			return err
		},
	}
	check := func(wantPkg, wantLabel string) {
		t.Helper()
		for name, lint := range lints {
			if err := lint(); err != nil {
				t.Fatal(err)
			}
			if pkg != wantPkg || label != wantLabel {
				t.Errorf("%s: pkg=%q label=%q, want %q %q", name, pkg, label, wantPkg, wantLabel)
			}
		}
	}
	write("MODULE.bazel")
	write("a/x.bzl")
	check("", "a/x.bzl")
	write("a/BUILD.bazel")
	check("a", "x.bzl")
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
	if got, ok := bazelworkspace.NewLocator().Locate(file, root); ok {
		t.Errorf("discovered workspace outside selected root: %q", got.Root)
	}
}

func TestRunContentContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewDriver(NewRegistry()).RunContentContext(ctx, "file.star", []byte("x = 1\n"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestRunContentContextStopsBetweenRules(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ranSecond := false
	first := &Rule{Name: "first", Run: func(*Pass) (any, error) { cancel(); return nil, nil }}
	second := &Rule{Name: "second", Requires: []*Rule{first}, Run: func(*Pass) (any, error) { ranSecond = true; return nil, nil }}
	registry := NewRegistry()
	if err := registry.Register(first, second); err != nil {
		t.Fatal(err)
	}
	_, err := NewDriver(registry).RunContentContext(ctx, "file.star", []byte("x = 1\n"))
	if !errors.Is(err, context.Canceled) || ranSecond {
		t.Fatalf("err=%v, second rule ran=%v", err, ranSecond)
	}
}

func TestDiscoverySkipsSymlinkedDirectoryWithSourceSuffix(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "out"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "defs.bzl"), []byte("x = 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("out", filepath.Join(root, "bazel-work.bzl")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	files, err := NewDriver(NewRegistry()).expandPath(context.Background(), root)
	if err != nil || len(files) != 1 || filepath.Base(files[0]) != "defs.bzl" {
		t.Fatalf("files=%v err=%v", files, err)
	}
}

func TestGenericUnsupportedLiteralDiagnostic(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"x = b\"PK\"\n", "bytes literal"},
		{"x = 5.e10\n", "floating-point exponent"},
	} {
		_, err := NewDriver(NewRegistry()).RunContent("x.star", []byte(tc.src))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%q: %v", tc.src, err)
		}
	}
}

func TestShiftParseErrorCountsTheByteOrderMark(t *testing.T) {
	for _, tc := range []struct {
		src                     string
		line, column, endColumn int
	}{
		{"x = b\"a\"\n", 1, 6, 10},
		{"\nx = b\"a\"\n", 2, 5, 9},
	} {
		_, err := NewDriver(NewRegistry()).RunContent("a.star", []byte("\ufeff"+tc.src))
		var got *parsecompat.UnsupportedError
		if !errors.As(err, &got) {
			t.Fatalf("%q: err = %v", tc.src, err)
		}
		if got.Line != tc.line || got.Column != tc.column || got.EndColumn != tc.endColumn {
			t.Errorf("%q: %d:%d-%d, want %d:%d-%d", tc.src, got.Line, got.Column, got.EndColumn, tc.line, tc.column, tc.endColumn)
		}
		var cause build.ParseError
		if !errors.As(err, &cause) || cause.Pos.Line != tc.line {
			t.Fatalf("%q: cause = %v", tc.src, got.Cause)
		}
		_, plain := parseFile([]byte(tc.src), "a.star", filekind.KindStarlark)
		var original build.ParseError
		if !errors.As(plain, &original) {
			t.Fatal(plain)
		}
		shift := 0
		if tc.line == 1 {
			shift = 1
		}
		if cause.Pos.LineRune != original.Pos.LineRune+shift {
			t.Errorf("%q: cause at column %d, without the mark %d", tc.src, cause.Pos.LineRune, original.Pos.LineRune)
		}
	}
}

func TestWorkspaceReaderDropsTheByteOrderMark(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "MODULE.bazel"), []byte("\ufeffx = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if got, _, err := (&workspaceFiles{open: func() *os.Root { return root }}).read("MODULE.bazel"); err != nil || string(got) != "x = 1\n" {
		t.Errorf("read %q, %v", got, err)
	}
}
