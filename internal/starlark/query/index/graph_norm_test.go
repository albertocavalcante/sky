package index

import (
	"fmt"
	"slices"
	"sort"
	"testing"
)

func TestLoadGraph_RelativeLabelAndPathLookup(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, "lib/base.bzl", "base.bzl")
	writeFile := func(name, content string) {
		t.Helper()
		writeTree(t, root, name)
		if err := writeContent(root, name, content); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("lib/utils.bzl", `load(":base.bzl", "x")`+"\n")
	writeFile("top.bzl", `load("//lib/utils.bzl", "y")`+"\n")
	writeFile("a.bzl", `load("//lib:utils.bzl", "y")`+"\n")

	idx := New(root)
	if _, err := idx.AddPattern("//..."); err != nil {
		t.Fatal(err)
	}
	g := idx.BuildLoadGraph()

	// ":base.bzl" in lib/utils.bzl is lib/base.bzl, not the root base.bzl.
	if got := g.LoadedBy("//lib:base.bzl"); len(got) != 1 || got[0] != "lib/utils.bzl" {
		t.Errorf("LoadedBy(//lib:base.bzl) = %v", got)
	}
	if got := g.LoadedBy("//:base.bzl"); len(got) != 0 {
		t.Errorf("LoadedBy(//:base.bzl) = %v, want none", got)
	}

	// Path and label spellings all find the same loaders.
	for _, q := range []string{"lib/utils.bzl", "//lib/utils.bzl", "//lib:utils.bzl"} {
		got := append([]string(nil), g.LoadedBy(q)...)
		sort.Strings(got)
		if len(got) != 2 || got[0] != "a.bzl" || got[1] != "top.bzl" {
			t.Errorf("LoadedBy(%q) = %v, want [a.bzl top.bzl]", q, got)
		}
	}

	// Transitive loads follow the relative label.
	all := g.AllLoads("top.bzl")
	sort.Strings(all)
	if len(all) != 2 {
		t.Errorf("AllLoads(top.bzl) = %v, want utils and lib/base", all)
	}
}

func TestLoadGraph_RelativeLabelUsesEnclosingBuildPackage(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, "pkg/BUILD", "pkg/base.bzl", "pkg/sub/a.bzl")
	if err := writeContent(root, "pkg/sub/a.bzl", `load(":base.bzl", "x")`+"\n"); err != nil {
		t.Fatal(err)
	}
	idx := New(root)
	if _, errs := idx.AddPattern("//..."); len(errs) > 0 {
		t.Fatal(errs)
	}
	g := idx.BuildLoadGraph()
	if got := g.LoadedBy("//pkg:base.bzl"); len(got) != 1 || got[0] != "pkg/sub/a.bzl" {
		t.Errorf("LoadedBy(//pkg:base.bzl) = %v", got)
	}
	if got := g.LoadedBy("//pkg/sub:base.bzl"); len(got) != 0 {
		t.Errorf("LoadedBy(//pkg/sub:base.bzl) = %v, want none", got)
	}
}

func TestLoadGraph_EnclosingPackageReverseLookup(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, "pkg/BUILD", "pkg/sub/base.bzl")
	if err := writeContent(root, "pkg/x.bzl", `load(":sub/base.bzl", "x")`+"\n"); err != nil {
		t.Fatal(err)
	}
	idx := New(root)
	if _, errs := idx.AddPattern("//..."); len(errs) > 0 {
		t.Fatal(errs)
	}
	g := idx.BuildLoadGraph()
	for _, q := range []string{"pkg/sub/base.bzl", "//pkg/sub/base.bzl", "//pkg/sub:base.bzl", "//pkg:sub/base.bzl"} {
		if got := g.LoadedBy(q); len(got) != 1 || got[0] != "pkg/x.bzl" {
			t.Errorf("LoadedBy(%q) = %v", q, got)
		}
	}
}

func TestLoadGraph_LoadedByMergesSpellings(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, "pkg/BUILD", "pkg/sub/base.bzl")
	if err := writeContent(root, "pkg/a.bzl", `load("//pkg:sub/base.bzl", "x")`+"\n"); err != nil {
		t.Fatal(err)
	}
	if err := writeContent(root, "pkg/b.bzl", `load("//pkg/sub:base.bzl", "x")`+"\n"); err != nil {
		t.Fatal(err)
	}
	idx := New(root)
	if _, errs := idx.AddPattern("//..."); len(errs) > 0 {
		t.Fatal(errs)
	}
	g := idx.BuildLoadGraph()
	for _, q := range []string{"//pkg:sub/base.bzl", "//pkg/sub:base.bzl", "//pkg/sub/base.bzl", "pkg/sub/base.bzl"} {
		got := append([]string(nil), g.LoadedBy(q)...)
		sort.Strings(got)
		if len(got) != 2 || got[0] != "pkg/a.bzl" || got[1] != "pkg/b.bzl" {
			t.Errorf("LoadedBy(%q) = %v, want [pkg/a.bzl pkg/b.bzl]", q, got)
		}
	}
}

func TestLoadGraph_DirectLoad(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, "pkg/BUILD", "pkg/base.bzl")
	src := "# c\n\n\nload(\":base.bzl\", \"x\")\n"
	if err := writeContent(root, "pkg/a.bzl", src); err != nil {
		t.Fatal(err)
	}
	idx := New(root)
	if _, errs := idx.AddPattern("//..."); len(errs) > 0 {
		t.Fatal(errs)
	}
	g := idx.BuildLoadGraph()
	if got := g.directLoad("pkg/a.bzl", "//pkg:base.bzl").Line; got != 4 {
		t.Errorf("line = %d, want 4", got)
	}
	if got := g.directLoad("pkg/a.bzl", "//pkg:other.bzl").Line; got != 0 {
		t.Errorf("line for unknown module = %d, want 0", got)
	}
}

func TestLookupNormalizesBackslashes(t *testing.T) {
	// Real Windows separators cannot occur on this OS; exercise the helper
	// with an explicit separator.
	if got := toSlashSep(`lib\a.bzl`, '\\'); got != "lib/a.bzl" {
		t.Errorf("toSlashSep = %q", got)
	}
}

func TestMainRepositoryLabelSpellingsInLoadGraph(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, "BUILD.bazel", "a/x.bzl", "a/y.bzl")
	for name, content := range map[string]string{
		"BUILD.bazel": "load(\"@//a:x.bzl\", \"x\")\n",
		"a/x.bzl":     "load(\"@@//a:y.bzl\", \"y\")\n",
	} {
		if err := writeContent(root, name, content); err != nil {
			t.Fatal(err)
		}
	}
	idx := New(root)
	if _, errs := idx.AddPattern("//..."); len(errs) > 0 {
		t.Fatal(errs)
	}
	g := idx.BuildLoadGraph()
	for _, label := range []string{"//a:x.bzl", "@//a:x.bzl", "@@//a:x.bzl"} {
		if got := g.LoadedBy(label); len(got) != 1 || got[0] != "BUILD.bazel" {
			t.Errorf("LoadedBy(%q)=%v", label, got)
		}
	}
	if got := g.AllLoads("BUILD.bazel"); len(got) != 2 || got[0] != "@//a:x.bzl" || got[1] != "@@//a:y.bzl" {
		t.Fatalf("AllLoads=%v", got)
	}
	if got := moduleToPath("@external//a:x.bzl"); got != "" {
		t.Fatalf("external path=%q", got)
	}
}

// A load with no "//", ":" or "@" names a file relative to the loading file.
func TestLoadGraph_FileRelativeLoads(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"base.star":            `load("ROOTONLY.star", "q")`,
		"sub/mid.star":         `load("base.star", "h")`,
		"sub/base.star":        `load("./leaf.star", "z")`,
		"sub/leaf.star":        `z = 1`,
		"sub/deep/up.star":     `load("../leaf.star", "z")`,
		"sub/deep/down.star":   `load("more/x.star", "x")`,
		"sub/deep/more/x.star": `x = 1`,
		"top.star":             `load("sub/leaf.star", "z")`,
		"escape.star":          `load("../base.star", "q")`,
		"sub/escape.star":      `load("../../base.star", "q")`,
		"c/a.star":             `load("b.star", "b")`,
		"c/b.star":             `load("a.star", "a")`,
		// Modules that are not file-relative paths stay as written. Where one
		// could be read as a path, the file that reading names exists.
		"keep/repo.star":        `load("@r//a:b", "b")`,
		"keep/repopath.star":    `load("@r//a/b.star", "b")`,
		"keep/cell.star":        `load("cell//p:f.bzl", "f")`,
		"keep/scheme.star":      `load("ext://x", "x")`,
		"keep/abs.star":         `load("/abs/x.star", "x")`,
		"keep/empty.star":       `load("", "x")`,
		"keep/@r/a/b.star":      `b = 1`,
		"keep/abs/x.star":       `x = 1`,
		"keep/cell/p:f.bzl":     `f = 1`,
		"keep/ext:/x":           `x = 1`,
		"dotdot.star":           `load("..", "x")`,
		"sub/deep/dotdot2.star": `load("../../..", "x")`,
	}
	for name, content := range files {
		writeTree(t, root, name)
		if err := writeContent(root, name, content+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	idx := New(root)
	if _, errs := idx.AddPattern("//..."); len(errs) > 0 {
		t.Fatal(errs)
	}
	g := idx.BuildLoadGraph()

	for query, want := range map[string][]string{
		"//sub:base.star":        {"sub/mid.star"},
		"sub/base.star":          {"sub/mid.star"},
		"//sub:leaf.star":        {"sub/base.star", "sub/deep/up.star", "top.star"},
		"//sub/deep:more/x.star": {"sub/deep/down.star"},
		"//sub/deep/more:x.star": {"sub/deep/down.star"},
		"//:base.star":           nil,
		"//:ROOTONLY.star":       {"base.star"},
		"//sub:ROOTONLY.star":    nil,
	} {
		got := slices.Sorted(slices.Values(g.LoadedBy(query)))
		if !slices.Equal(got, want) {
			t.Errorf("LoadedBy(%q) = %v, want %v", query, got, want)
		}
	}

	for file, want := range map[string][]string{
		"sub/mid.star":     {"//sub:base.star", "//sub:leaf.star"},
		"sub/deep/up.star": {"//sub:leaf.star"},
		"base.star":        {"//:ROOTONLY.star"},
		// Paths leaving the workspace never match a file inside it.
		"escape.star":     {"../base.star"},
		"sub/escape.star": {"../base.star"},

		"keep/repo.star":        {"@r//a:b"},
		"keep/repopath.star":    {"@r//a/b.star"},
		"keep/cell.star":        {"cell//p:f.bzl"},
		"keep/scheme.star":      {"ext://x"},
		"keep/abs.star":         {"/abs/x.star"},
		"keep/empty.star":       {""},
		"dotdot.star":           {".."},
		"sub/deep/dotdot2.star": {".."},
	} {
		if got := g.AllLoads(file); !slices.Equal(got, want) {
			t.Errorf("AllLoads(%q) = %v, want %v", file, got, want)
		}
	}

	if got := g.directLoad("sub/mid.star", "//sub:base.star").Line; got != 1 {
		t.Errorf("line = %d, want 1", got)
	}
	if got, want := fmt.Sprint(g.DetectCycles()), "[[c/a.star c/b.star c/a.star]]"; got != want {
		t.Errorf("DetectCycles = %s, want %s", got, want)
	}
}

func TestLoadGraphExtensionOwnership(t *testing.T) {
	const (
		importer = "pkg/use.bzl"
		outer    = "//:defs.bzl"
		sibling  = "//pkg:defs.bzl"
	)
	for _, tc := range []struct {
		name    string
		markers []string
		want    string
	}{
		{"Buck2", []string{".buckconfig"}, sibling},
		{"Bazel", []string{"MODULE.bazel"}, outer},
		{"unowned", nil, outer},
		{"conflicting", []string{".buckconfig", "MODULE.bazel"}, outer},
		{"Bazel inside Buck2", []string{".buckconfig", "pkg/MODULE.bazel"}, sibling},
		{"Buck2 inside Bazel", []string{"MODULE.bazel", "pkg/.buckconfig"}, sibling},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeTree(t, root, ".git", "BUILD.bazel", "defs.bzl", "pkg/defs.bzl", importer)
			writeTree(t, root, tc.markers...)
			if err := writeContent(root, importer, "load(\":defs.bzl\", \"x\")\n"); err != nil {
				t.Fatal(err)
			}
			idx := New(root)
			if err := idx.Add(importer); err != nil {
				t.Fatal(err)
			}
			g := idx.BuildLoadGraph()
			if got := g.AllLoads(importer); !slices.Equal(got, []string{tc.want}) {
				t.Errorf("AllLoads = %v, want [%s]", got, tc.want)
			}
			for _, label := range []string{outer, sibling} {
				var want []string
				if label == tc.want {
					want = []string{importer}
				}
				if got := g.LoadedBy(label); !slices.Equal(got, want) {
					t.Errorf("LoadedBy(%q) = %v, want %v", label, got, want)
				}
			}
		})
	}
}
