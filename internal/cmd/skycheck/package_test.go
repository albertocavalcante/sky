package skycheck

import (
	"slices"
	"testing"
)

// Buck2 gives PACKAGE files, which can also be named BUCK_TREE, the syntax of BUCK.
func TestPackageFiles(t *testing.T) {
	const (
		src     = "if 1:\n    pass\n"
		finding = ": error resolve-error if statement not within a function"
	)
	sources := map[string]string{"PACKAGE": src, "p/BUCK_TREE": src, "p/PACKAGE.md": src, "p/README": src, "p/a.bzl": src}
	with := func(name, content string) map[string]string {
		files := map[string]string{name: content}
		for name, content := range sources {
			files[name] = content
		}
		return files
	}
	both := []string{"PACKAGE" + finding, "p/BUCK_TREE" + finding}
	bzl := []string{"p/a.bzl" + finding}
	for _, tc := range []struct {
		name  string
		files map[string]string
		args  []string
		want  []string
	}{
		{"flag", sources, []string{"--dialect=buck2"}, both},
		{"default", with("sky.toml", "[dialect]\ndefault = \"buck2\"\n"), nil, both},
		{"rule", with("sky.toml", "[[dialect.rules]]\npaths = [\"p/**\"]\nuse = \"buck2\"\n"), nil, both[1:]},
		{"marker", with(".buckconfig", ""), nil, both},
		{"no dialect", sources, nil, bzl},
		{"Bazel", with("MODULE.bazel", ""), nil, bzl},
		{"Bazel by flag", with(".buckconfig", ""), []string{"--dialect=bazel"}, bzl},
	} {
		if got := checkTree(t, tc.files, tc.args...); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
