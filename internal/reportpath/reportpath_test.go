package reportpath

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNames(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real, link := filepath.Join(root, "real"), filepath.Join(root, "link")
	outside := filepath.Join(root, "outside", "x.star")
	for _, dir := range []string{filepath.Join(real, "sub"), filepath.Dir(outside)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range map[string]string{link: real, filepath.Join(real, "out"): filepath.Dir(outside)} {
		if err := os.Symlink(target, name); err != nil {
			t.Skip(err)
		}
	}
	type names struct{ path, name, annotation string }
	check := func(t *testing.T, tests []names) {
		t.Helper()
		for _, tc := range tests {
			if got := Name(tc.path); got != tc.name {
				t.Errorf("Name(%q) = %q, want %q", tc.path, got, tc.name)
			}
			if got := Annotation(tc.path); got != tc.annotation {
				t.Errorf("Annotation(%q) = %q, want %q", tc.path, got, tc.annotation)
			}
		}
	}
	for _, dir := range []string{real, link} {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			t.Chdir(dir)
			t.Setenv("GITHUB_WORKSPACE", "")
			check(t, []names{
				{"", "", ""},
				{"a.star", "a.star", "a.star"},
				{filepath.Join(".", "sub", "..", "sub", "a.star"), "sub/a.star", "sub/a.star"},
				{filepath.Join(real, "sub", "a.star"), "sub/a.star", "sub/a.star"},
				{filepath.Join(link, "sub", "a.star"), "sub/a.star", "sub/a.star"},
				{filepath.Join(real, "..a.star"), "..a.star", "..a.star"},
				{filepath.Join(real, "out", "x.star"), "out/x.star", "out/x.star"},
				{outside, outside, outside},
				{real, real, real},
			})
		})
	}
	t.Run("below the workspace", func(t *testing.T) {
		t.Chdir(filepath.Join(real, "sub"))
		t.Setenv("GITHUB_WORKSPACE", link)
		check(t, []names{
			{"a.star", "a.star", "sub/a.star"},
			{filepath.Join(real, "b.star"), filepath.Join(real, "b.star"), "b.star"},
			{outside, outside, outside},
		})
	})
	t.Run("outside the workspace", func(t *testing.T) {
		t.Chdir(filepath.Dir(outside))
		t.Setenv("GITHUB_WORKSPACE", real)
		check(t, []names{{outside, "x.star", outside}})
	})
}
