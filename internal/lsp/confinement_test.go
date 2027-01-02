package lsp

import (
	"os"
	"path/filepath"
	"testing"
)

// The answers are those of withinWorkspace, also when a directory is known already.
func TestConfinementIsWithinWorkspace(t *testing.T) {
	base := t.TempDir()
	root, outside := filepath.Join(base, "root"), filepath.Join(base, "outside")
	for _, dir := range []string{filepath.Join(root, "pkg", "sub"), outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{filepath.Join(root, "a.bzl"), filepath.Join(root, "pkg", "b.bzl"), filepath.Join(root, "pkg", "sub", "c.bzl"), filepath.Join(outside, "d.bzl")} {
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		filepath.Join(root, "file_out.bzl"):   filepath.Join(outside, "d.bzl"),
		filepath.Join(root, "file_in.bzl"):    filepath.Join(root, "a.bzl"),
		filepath.Join(root, "dir_out"):        outside,
		filepath.Join(root, "dir_in"):         filepath.Join(root, "pkg"),
		filepath.Join(root, "pkg", "broken"):  filepath.Join(root, "none"),
		filepath.Join(base, "linked_root"):    root,
		filepath.Join(outside, "back_in.bzl"): filepath.Join(root, "a.bzl"),
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("no links: %v", err)
		}
	}
	names := []string{
		"", "a.bzl", "pkg", "pkg/b.bzl", "pkg/sub/c.bzl", "pkg/broken", "file_out.bzl", "file_in.bzl", "dir_out/d.bzl",
		"dir_out/back_in.bzl", "dir_in/b.bzl", "dir_in/sub/c.bzl", "missing.bzl", "missing/x.bzl", "../outside/d.bzl",
	}
	inside := 0
	for _, root := range []string{root, filepath.Join(base, "linked_root")} {
		var links confinement
		for range 2 {
			for _, name := range names {
				path := filepath.Join(root, name)
				want := withinWorkspace(root, path)
				if got := links.within(root, path); got != want {
					t.Errorf("within(%s, %s) = %v, want %v", root, name, got, want)
				}
				if want {
					inside++
				}
			}
		}
	}
	if inside == 0 {
		t.Error("no path is in the workspace")
	}
}
