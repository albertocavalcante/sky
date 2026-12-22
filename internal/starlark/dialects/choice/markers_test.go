package choice

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/repository"
)

// tree creates empty files, and a directory for each name that ends in "/".
func tree(t *testing.T, base string, names ...string) {
	t.Helper()
	for _, name := range names {
		path := filepath.Join(base, name)
		dir := filepath.Dir(path)
		if strings.HasSuffix(name, "/") {
			dir = path
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if dir != path {
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func withMarkers(t *testing.T, flag string, table table, config string) *Classifier {
	t.Helper()
	c, err := New(flag, table, config, NewMarkers())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// explain returns the dialect and what decided, with paths relative to base.
func explain(t *testing.T, c *Classifier, base, name string) string {
	t.Helper()
	class, err := c.Classify(filepath.Join(base, name))
	if err != nil {
		t.Fatal(err)
	}
	rel := func(path string) string {
		out, err := filepath.Rel(base, path)
		if err != nil {
			t.Fatal(err)
		}
		return filepath.ToSlash(out)
	}
	parts := []string{class.Dialect, class.Reason.By}
	if class.Reason.File != "" {
		parts = append(parts, rel(class.Reason.File))
	}
	if class.Reason.Rule != "" {
		parts = append(parts, class.Reason.Rule)
	}
	for _, path := range class.Reason.Conflict {
		parts = append(parts, rel(path))
	}
	if class.Unsure {
		parts = append(parts, "unsure")
	}
	return strings.Join(parts, " ")
}

func TestMarkers(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files string
		path  string
		want  string
	}{
		{"none", "", "a.bzl", "bazel name"},
		{"Buck2", ".buckconfig", "p/q/a.bzl", "buck2 marker .buckconfig"},
		{"Buck2 build file", ".buckconfig", "p/BUILD", "buck2 marker .buckconfig"},
		{"Bazel", "WORKSPACE", "p/a.bzl", "bazel marker WORKSPACE"},
		{"first of several", "WORKSPACE MODULE.bazel", "a.bzl", "bazel marker MODULE.bazel"},
		{"both", ".buckconfig MODULE.bazel", "p/a.bzl", "bazel name .buckconfig MODULE.bazel unsure"},
		{"both, with a name of one host", ".buckconfig MODULE.bazel", "BUILD.bazel", "bazel name"},
		{"both, plain Starlark", ".buckconfig MODULE.bazel", "a.star", "starlark name"},
		{"Buck2 in Bazel", "MODULE.bazel p/.buckconfig", "p/q/a.bzl", "buck2 marker p/.buckconfig"},
		{"Bazel in Buck2", ".buckconfig p/REPO.bazel", "p/q/a.bzl", "bazel marker p/REPO.bazel"},
		{"beside, not above", "p/.buckconfig", "q/a.bzl", "bazel name"},
		{"a name of one host", ".buckconfig", "MODULE.bazel", "bazel name"},
		{"plain Starlark", ".buckconfig", "a.star", "starlark name"},
		{"PACKAGE of Buck2", ".buckconfig", "p/PACKAGE", "buck2 marker .buckconfig"},
		{"BUCK_TREE of Buck2", ".buckconfig", "BUCK_TREE", "buck2 marker .buckconfig"},
		{"PACKAGE of no project", "", "PACKAGE", "starlark name"},
		{"PACKAGE of Bazel", "MODULE.bazel", "PACKAGE", "starlark name"},
		{"PACKAGE of both", ".buckconfig MODULE.bazel", "PACKAGE", "starlark name .buckconfig MODULE.bazel unsure"},
		{"no other unknown name", ".buckconfig", "README", "starlark name"},
		{"no part of a name", ".buckconfig", "PACKAGE.md", "starlark name"},
		{"directories are no markers", ".buckconfig/ WORKSPACE/", "a.bzl", "bazel name"},
		{"repository root", ".buckconfig .git/", "p/a.bzl", "buck2 marker .buckconfig"},
		{"above the repository", ".buckconfig p/.git/", "p/q/a.bzl", "bazel name"},
		{"above a work tree or submodule", ".buckconfig p/.git", "p/q/a.bzl", "bazel name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			tree(t, base, strings.Fields(tc.files)...)
			// The file and most of its directories do not exist, as for a new document.
			if got := explain(t, withMarkers(t, "", table{}, ""), base, tc.path); got != tc.want {
				t.Errorf("%s, want %s", got, tc.want)
			}
		})
	}
}

// Every choice of the user wins over the markers and is certain.
func TestChoiceOverMarkers(t *testing.T) {
	base := t.TempDir()
	tree(t, base, ".buckconfig", "MODULE.bazel", "b/.buckconfig")
	config := filepath.Join(base, "sky.toml")
	for _, name := range []string{"a.bzl", "b/a.bzl"} {
		for want, c := range map[string]*Classifier{
			"bazel flag":                           withMarkers(t, bazel, table{}, ""),
			"bazel default sky.toml":               withMarkers(t, "", table{Default: bazel}, config),
			"bazel rule sky.toml dialect.rules[1]": withMarkers(t, "", table{Rules: rules("x", buck2, "**", bazel)}, config),
		} {
			if got := explain(t, c, base, name); got != want {
				t.Errorf("%s: %s, want %s", name, got, want)
			}
		}
	}
	// A table without an answer leaves it to the markers.
	other := withMarkers(t, "", table{Rules: rules("x", bazel)}, config)
	if got := explain(t, other, base, "b/a.bzl"); got != "buck2 marker b/.buckconfig" {
		t.Error(got)
	}
	if got := explain(t, other, base, "a.bzl"); !strings.HasSuffix(got, "unsure") {
		t.Error(got)
	}
}

func TestUnsure(t *testing.T) {
	base := t.TempDir()
	certain := withMarkers(t, "", table{Default: bazel}, filepath.Join(base, "sky.toml"))
	unsure := certain.Unsure()
	for name, want := range map[string]string{"a.bzl": "bazel default sky.toml unsure", "MODULE.bazel": "bazel name"} {
		if got := explain(t, unsure, base, name); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
	if got := explain(t, certain, base, "a.bzl"); got != "bazel default sky.toml" {
		t.Errorf("the original changed: %s", got)
	}
}

// Personal settings of Buck2 in the home directory say nothing about projects.
func TestMarkersIgnoreHome(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	tree(t, base, ".buckconfig", "home/.buckconfig", "home/p/", "home/q/.buckconfig")
	link := filepath.Join(base, "link")
	if err := os.Symlink(home, link); err != nil {
		t.Skip(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	c := withMarkers(t, "", table{}, "")
	for name, want := range map[string]string{
		"home/a.bzl": "bazel name", "home/p/a.bzl": "bazel name", "link/p/a.bzl": "bazel name",
		"home/q/a.bzl": "buck2 marker home/q/.buckconfig", "a.bzl": "buck2 marker .buckconfig",
	} {
		if got := explain(t, c, base, name); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
}

// A CI may check out the project into the home directory.
func TestMarkersInHomeThatIsAWorkTree(t *testing.T) {
	for _, git := range []string{"home/.git/", "home/.git"} {
		base := t.TempDir()
		home := filepath.Join(base, "home")
		tree(t, base, ".buckconfig", "home/WORKSPACE", "home/p/", git)
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		for _, name := range []string{"home/a.bzl", "home/p/a.bzl"} {
			if got := explain(t, withMarkers(t, "", table{}, ""), base, name); got != "bazel marker home/WORKSPACE" {
				t.Errorf("%s: %s: %s", git, name, got)
			}
		}
		// The search still ends there.
		if err := os.Remove(filepath.Join(home, "WORKSPACE")); err != nil {
			t.Fatal(err)
		}
		if got := explain(t, withMarkers(t, "", table{}, ""), base, "home/a.bzl"); got != "bazel name" {
			t.Errorf("%s: %s", git, got)
		}
	}
}

// The path as given counts, also through a symlink, as in an editor.
func TestMarkersThroughSymlink(t *testing.T) {
	base := t.TempDir()
	tree(t, base, "real/.buckconfig", "real/p/", "other/MODULE.bazel")
	if err := os.Symlink(filepath.Join(base, "real", "p"), filepath.Join(base, "other", "p")); err != nil {
		t.Skip(err)
	}
	if got := explain(t, withMarkers(t, "", table{}, ""), base, "other/p/a.bzl"); got != "bazel marker other/MODULE.bazel" {
		t.Error(got)
	}
}

func TestMarkersForRelativePath(t *testing.T) {
	base := t.TempDir()
	tree(t, base, ".buckconfig", "p/")
	t.Chdir(filepath.Join(base, "p"))
	for _, name := range []string{"a.bzl", "x/a.bzl"} {
		if got := classify(t, withMarkers(t, "", table{}, ""), name); got != "buck2 bzl" {
			t.Errorf("%s: %s", name, got)
		}
		if got := classify(t, mustNew(t, "", table{}, ""), name); got != "bazel bzl" {
			t.Errorf("%s without markers: %s", name, got)
		}
	}
}

// Many files of a tree ask the disk once for each directory.
func TestMarkersRememberUntilForget(t *testing.T) {
	base := t.TempDir()
	tree(t, base, ".buckconfig", "p/q/")
	c := withMarkers(t, "", table{}, "")
	check := func(want string) {
		t.Helper()
		for _, name := range []string{"p/q/a.bzl", "p/b.bzl", "c.bzl"} {
			if got := explain(t, c, base, name); got != want {
				t.Errorf("%s: %s, want %s", name, got, want)
			}
		}
	}
	check("buck2 marker .buckconfig")
	if err := os.Remove(filepath.Join(base, ".buckconfig")); err != nil {
		t.Fatal(err)
	}
	check("buck2 marker .buckconfig")
	c.markers.Forget()
	check("bazel name")
}

// In random trees the answer is that of a plain search, whatever was asked before.
func TestMarkersMatchPlainSearch(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 8))
	for range 60 {
		base := t.TempDir()
		tree(t, base, ".git/")
		dirs := []string{"."}
		has := map[string][]string{}
		for range 12 {
			dir := filepath.Join(dirs[r.IntN(len(dirs))], string(rune('a'+r.IntN(3))))
			if !slices.Contains(dirs, dir) {
				dirs = append(dirs, dir)
			}
			for _, name := range []string{".buckconfig", "WORKSPACE", ".git"} {
				if r.IntN(6) == 0 {
					tree(t, base, filepath.Join(dir, name))
					has[dir] = append(has[dir], name)
				}
			}
		}
		c := withMarkers(t, "", table{}, "")
		for range 40 {
			start := dirs[r.IntN(len(dirs))]
			want := "bazel name"
			for dir := start; ; dir = filepath.Dir(dir) {
				buck, work := slices.Contains(has[dir], ".buckconfig"), slices.Contains(has[dir], "WORKSPACE")
				at := func(name string) string { return filepath.ToSlash(filepath.Join(dir, name)) }
				if buck && work {
					want = "bazel name " + at(".buckconfig") + " " + at("WORKSPACE") + " unsure"
				} else if buck {
					want = "buck2 marker " + at(".buckconfig")
				} else if work {
					want = "bazel marker " + at("WORKSPACE")
				}
				if buck || work || dir == "." || slices.Contains(has[dir], ".git") {
					break
				}
			}
			if got := explain(t, c, base, filepath.Join(start, "a.bzl")); got != want {
				t.Fatalf("%s in %v: %s, want %s", start, has, got, want)
			}
		}
	}
}

func TestMarkerNames(t *testing.T) {
	var ofBazel []string
	for _, m := range markers {
		if !IsMarkerName(m.name) || CheckName(m.dialect) != nil {
			t.Errorf("%+v", m)
		}
		if m.dialect == bazel {
			ofBazel = append(ofBazel, m.name)
		}
	}
	if want := repository.Markers(bazel); !slices.Equal(ofBazel, want) {
		t.Errorf("markers of Bazel = %v, repository has %v", ofBazel, want)
	}
	if IsMarkerName("BUILD.bazel") {
		t.Error("BUILD.bazel is no marker")
	}
}
