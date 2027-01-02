package resolver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseLabel(t *testing.T) {
	for module, want := range map[string]Label{
		":a.bzl":                  {Relative: true, File: "a.bzl"},
		":sub/a.bzl":              {Relative: true, File: "sub/a.bzl"},
		"//:a.bzl":                {File: "a.bzl"},
		"//p/q:a.bzl":             {Package: "p/q", File: "a.bzl"},
		"//p:sub/a.bzl":           {Package: "p", File: "sub/a.bzl"},
		"//with space/ação:é.bzl": {Package: "with space/ação", File: "é.bzl"},
		"//p..q:...bzl":           {Package: "p..q", File: "...bzl"},
		"@//p:a.bzl":              {Main: true, Package: "p", File: "a.bzl"},
		"@@//p:a.bzl":             {Main: true, Canonical: true, Package: "p", File: "a.bzl"},
		"@r//:a.bzl":              {Repo: "r", File: "a.bzl"},
		"@@r+//p:a.bzl":           {Repo: "r+", Canonical: true, Package: "p", File: "a.bzl"},

		// Short for "//:" and the name of the repository.
		"@toml.bzl":   {Repo: "toml.bzl", File: "toml.bzl"},
		"@@toml.bzl":  {Repo: "toml.bzl", Canonical: true, File: "toml.bzl"},
		"@@toml.bzl+": {Repo: "toml.bzl+", Canonical: true, File: "toml.bzl+"},
	} {
		if !IsLabel(module) {
			t.Errorf("IsLabel(%q) = false", module)
		}
		if got, err := ParseLabel(module); err != nil || got != want {
			t.Errorf("ParseLabel(%q) = %+v, %v; want %+v", module, got, err, want)
		}
	}
	for _, module := range []string{"a.bzl", "../a.bzl", "/a.bzl", "", "sub/a:b.bzl"} {
		if IsLabel(module) {
			t.Errorf("IsLabel(%q) = true", module)
		}
	}
}

func TestParseLabelRejects(t *testing.T) {
	for module, want := range map[string]string{
		"//p/a.bzl":         `write "//p:a.bzl"`,
		"//a.bzl":           `write "//:a.bzl"`,
		"@r//p/a.bzl":       `write "@r//p:a.bzl"`,
		"@r":                "names no file",
		"@r//":              "names no file",
		"@@r":               "names no file",
		"@":                 "names no file",
		"@@":                "names no file",
		"@toml.bzl//":       "names no file",
		"@toml.bzl/":        `write "@toml.bzl//pkg:file.bzl"`,
		"@toml.bzl:a.bzl":   `write "@toml.bzl//:a.bzl"`,
		"@..":               "repository",
		`@r\s.bzl`:          "repository",
		"@r\x00.bzl":        "repository",
		"@r/":               `write "@r//pkg:file.bzl"`,
		"@r:":               `write "@r//pkg:file.bzl"`,
		"@r:a.bzl":          `write "@r//:a.bzl"`,
		"@@r+:a.bzl":        `write "@@r+//:a.bzl"`,
		"@:a.bzl":           `write "@//:a.bzl"`,
		"@r/p/q:a.bzl":      `write "@r//p/q:a.bzl"`,
		"@r/p/a.bzl":        `write "@r//p:a.bzl"`,
		"//":                "names no file",
		"//p:":              "names no file",
		":":                 "names no file",
		"//p:a:b.bzl":       `more than one ":"`,
		":C:/a.bzl":         `more than one ":"`,
		"//../p:a.bzl":      "not allowed",
		"//p/../..:a.bzl":   "not allowed",
		"//p:../a.bzl":      "not allowed",
		":../a.bzl":         "not allowed",
		"//p:./a.bzl":       "not allowed",
		"//p//q:a.bzl":      "not allowed",
		"//p/:a.bzl":        "not allowed",
		"///p:a.bzl":        "not allowed",
		"//p:/etc/a.bzl":    "not allowed",
		"@r//..:a.bzl":      "not allowed",
		`//p:..\..\a.bzl`:   "only separator",
		`//p\..\..:a.bzl`:   "only separator",
		`:sub\a.bzl`:        "only separator",
		`:\\host\share\a`:   "only separator",
		"//p:a.bzl\x00.go":  "only separator",
		"@../evil//p:a.bzl": "repository",
		"@..//p:a.bzl":      "repository",
		"@.//p:a.bzl":       "repository",
		"@r/sub//p:a.bzl":   "repository",
		`@r\sub//p:a.bzl`:   "repository",
		"@r:sub//p:a.bzl":   "repository",
		"@@@r//p:a.bzl":     "repository",
		"@r\x00//p:a.bzl":   "repository",
	} {
		label, err := ParseLabel(module)
		if err == nil {
			t.Errorf("ParseLabel(%q) = %+v, want an error", module, label)
			continue
		}
		if !strings.Contains(err.Error(), want) {
			t.Errorf("ParseLabel(%q) error = %q, want it to contain %q", module, err, want)
		}
	}
}

// Whatever ParseLabel accepts stays below the directory it is joined to.
func FuzzParseLabel(f *testing.F) {
	for _, seed := range []string{"//p:a.bzl", ":a", "@r//p:a", "@@//:a", "//..:a", `//a\b:c`} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, module string) {
		label, err := ParseLabel(module)
		if err != nil {
			return
		}
		if label.Repo == "." || label.Repo == ".." || strings.ContainsAny(label.Repo, "/\\:@\x00") {
			t.Fatalf("ParseLabel(%q) = %+v has unsafe repo", module, label)
		}
		for _, sep := range []string{"/", "\\"} {
			for _, elem := range strings.Split(label.Package+sep+label.File, sep) {
				if elem == ".." {
					t.Fatalf("ParseLabel(%q) = %+v climbs", module, label)
				}
			}
		}
		path := filepath.Join(filepath.FromSlash(label.Package), filepath.FromSlash(label.File))
		if path == "." || filepath.IsAbs(path) || strings.HasPrefix(path, "..") && !strings.HasPrefix(label.Package+label.File, "..") {
			t.Fatalf("ParseLabel(%q) = %+v joins to %q", module, label, path)
		}
	})
}

func TestRepositoryRoot(t *testing.T) {
	top := t.TempDir()
	inner := filepath.Join(top, "a", "b")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	// A directory with the name of a marker is not one.
	if err := os.Mkdir(filepath.Join(inner, "MARK"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(top, "MARK"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(inner, "x.bzl")
	mid := filepath.Join(top, "a")
	if got := RepositoryRoot(file, []string{"MARK"}, nil); got != top {
		t.Errorf("by marker: %q, want %q", got, top)
	}
	if got := RepositoryRoot(file, []string{"MARK"}, func(dir string) bool { return dir == mid }); got != mid {
		t.Errorf("by predicate: %q, want %q", got, mid)
	}
	if got := RepositoryRoot(file, nil, nil); got != "" {
		t.Errorf("without markers: %q", got)
	}
	if got := RepositoryRoot("x.bzl", []string{"MARK"}, nil); got != "" {
		t.Errorf("relative file: %q", got)
	}
}
