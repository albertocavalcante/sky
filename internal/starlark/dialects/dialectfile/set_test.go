package dialectfile

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func parse(t *testing.T, path, text string) *File {
	t.Helper()
	f, err := Parse(path, []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// memberNames returns the names that a path such as "os.path" leads to.
func memberNames(t *testing.T, d *Dialect, path string) []string {
	t.Helper()
	names := d.Names
	for part := range strings.SplitSeq(path, ".") {
		i := slices.IndexFunc(names, func(n Name) bool { return n.Name == part })
		if i < 0 || names[i].Of == nil {
			t.Fatalf("%s: no type for %s", path, part)
		}
		names = names[i].Of.Names
	}
	return nameList(names)
}

func nameList(names []Name) []string {
	var list []string
	for _, n := range names {
		list = append(list, n.Name)
	}
	return list
}

func TestSetInherits(t *testing.T) {
	base := parse(t, "base", `dialect(name = "base", files = ["*.b"], syntax = ["while"])
a: int
ns: Ns
class Ns:
    old: int
    up: Ns
deep: Deep
class Deep:
    er: Er
    ...
class Er:
    x: int
`)
	child := parse(t, "child", `dialect(name = "child", extends = "base", files = ["*.c", "B*.b"], syntax = ["global_reassign"])
class Ns:
    new: int
c: Er
own: Ns
a: Any
`)
	set, err := NewSet([]*File{child, base}, []string{"bazel"})
	if err != nil {
		t.Fatal(err)
	}
	d := set.Dialect("child")
	if got := nameList(d.Names); !slices.Equal(got, []string{"c", "own", "a", "ns", "deep"}) {
		t.Errorf("names %q", got)
	}
	if d.Names[2].Type != "Any" || !slices.Equal(d.Syntax, []string{"global_reassign", "while"}) || d.More || d.NoSet {
		t.Errorf("got %+v", d)
	}
	// A class that the child describes again changes the names of the child only.
	for path, want := range map[string]string{"own": "new", "ns": "old up", "ns.up.up": "old up", "c": "x", "deep.er": "x"} {
		if got := strings.Join(memberNames(t, d, path), " "); got != want {
			t.Errorf("%s has %q, want %q", path, got, want)
		}
	}
	if !d.Names[4].Of.More || d.Names[3].Of.More {
		t.Error("wrong type is open")
	}
	if got := nameList(set.Dialect("base").Names); !slices.Equal(got, []string{"a", "ns", "deep"}) {
		t.Errorf("the child changed its base: %q", got)
	}
	for name, want := range map[string]string{"x.c": "child", "x.b": "base", "Bx.b": "child", "x.d": ""} {
		if got := set.ForFile(name); got != want {
			t.Errorf("ForFile(%s) = %q, want %q", name, got, want)
		}
	}
	if set.Dialect("bazel") != nil {
		t.Error("an unknown dialect is known")
	}
	if !slices.Equal(set.Names(), []string{"child", "base"}) {
		t.Errorf("names = %v", set.Names())
	}
}

func TestSetWithMoreNames(t *testing.T) {
	base := parse(t, "a", "dialect(name = \"a\")\n...")
	child := parse(t, "b", "dialect(name = \"b\", extends = \"a\")")
	closed := parse(t, "c", "dialect(name = \"c\")")
	opens := parse(t, "d", "dialect(name = \"d\", extends = \"c\")\n...")
	set, err := NewSet([]*File{base, child, opens, closed}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range set.Names() {
		if d := set.Dialect(name); d.More != (name != "c") {
			t.Errorf("%s: more names %v", name, d.More)
		}
	}
}

func TestEmptySet(t *testing.T) {
	var set *Set
	if set.Dialect("a") != nil || set.File("a") != nil || set.ForFile("a") != "" || set.Names() != nil || set.Warnings() != nil {
		t.Error("nil set is not empty")
	}
}

// Files that NewSet refuses still say which files are theirs.
func TestUnchecked(t *testing.T) {
	set := Unchecked([]*File{parse(t, "a", `dialect(name = "a", extends = "gone", files = ["*.a"])`)})
	if set.ForFile("x.a") != "a" || set.File("a") == nil || set.Dialect("a") != nil {
		t.Errorf("got %+v", set)
	}
}

// A class that nothing uses is probably meant as a namespace.
func TestUnusedClassWarnings(t *testing.T) {
	set, err := newSet(t, `dialect(name = "base")
class OnlyInChild: ...
class Env:
    parent: Env
class Result: ...
class Param: ...
class Quoted: ...
class Item: ...
class Default: ...
def f(p: list[Param], q: "Quoted" = Default) -> Result | None: ...
def g(*args: Item): ...
`, "dialect(name = \"child\", extends = \"base\")\nx: OnlyInChild")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"f:3:7: class Env is a type that nothing uses. For a global name, add a line such as env: Env",
		"f:9:7: class Default is a type that nothing uses. For a global name, add a line such as default: Default",
	}
	if got := set.Warnings(); !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

func TestSetErrors(t *testing.T) {
	chain := func(n int) []string {
		texts := []string{`dialect(name = "d0")`}
		for i := 1; i < n; i++ {
			texts = append(texts, fmt.Sprintf(`dialect(name = "d%d", extends = "d%d")`, i, i-1))
		}
		return texts
	}
	many := func(n int) []string {
		var texts []string
		for i := range n {
			texts = append(texts, fmt.Sprintf(`dialect(name = "d%d")`, i))
		}
		return texts
	}
	for _, tt := range []struct {
		texts []string
		want  string
	}{
		{[]string{`dialect(name = "bazel")`}, `f0:1:1: the name "bazel" belongs to a dialect that is part of Sky`},
		{[]string{`dialect(name = "starlark")`}, `belongs to a dialect that is part of Sky`},
		{[]string{`dialect(name = "a")`, "\n" + `dialect(name = "a")`}, `f1:2:1: dialect "a" is already described in f0`},
		{[]string{`dialect(name = "a", files = ["x"])`, `dialect(name = "b", files = ["x"])`}, `f1:1:1: file pattern "x" already belongs to dialect "a"`},
		{[]string{`dialect(name = "a", extends = "b")`}, `f0:1:1: extends "b", which no dialect file describes (known: starlark, a)`},
		{[]string{`dialect(name = "a", extends = "bazel")`}, `a dialect file cannot extend "bazel", only "starlark" or another dialect file`},
		{[]string{`dialect(name = "a", extends = "../a.pyi")`}, `extends "../a.pyi", which no dialect file describes`},
		{[]string{`dialect(name = "a", extends = "a")`}, `dialect "a" extends itself`},
		{[]string{`dialect(name = "a", extends = "b")`, `dialect(name = "b", extends = "c")`, `dialect(name = "c", extends = "b")`}, `dialect "b" extends itself through "c"`},
		{[]string{"dialect(name = \"a\")\nx: list[int | Evn]\nclass Env: ..."}, `f0:2:15: unknown type Evn: describe it with class Evn, or write Any (known without a class: Any, Callable, Iterable, None,`},
		{[]string{"dialect(name = \"a\")\nclass Env:\n  x: function"}, `f0:3:6: unknown type function`},
		// A class of a dialect that extends this one is not known here.
		{[]string{"dialect(name = \"a\")\nx: C", "dialect(name = \"b\", extends = \"a\")\nclass C: ..."}, `f0:2:4: unknown type C`},
		// Types of parameters and results are only shown.
		{[]string{"dialect(name = \"a\")\ndef f(x: Gone) -> Gone.too: ..."}, ``},
		{chain(9), `more than 8 dialects extend each other`},
		{many(33), `more than 32 dialect files`},
		{chain(8), ``},
		{many(32), ``},
	} {
		var files []*File
		for i, text := range tt.texts {
			files = append(files, parse(t, fmt.Sprintf("f%d", i), text))
		}
		_, err := NewSet(files, []string{"bazel", "starlark"})
		if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%.60s:\ngot  %v\nwant %s", tt.texts, err, tt.want)
		}
	}
}

func TestReadProject(t *testing.T) {
	outside := t.TempDir()
	dir := t.TempDir()
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "sub", "a.pyi"), `dialect(name = "a")`)
	write(filepath.Join(dir, "bad.pyi"), "\n\nx")
	write(filepath.Join(dir, "big.pyi"), strings.Repeat("#", maxSize+1))
	write(filepath.Join(dir, "large.pyi"), "dialect(name = \"l\")\n"+strings.Repeat("#", maxSize-100))
	write(filepath.Join(outside, "secret"), "password")
	links := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(dir, "link.pyi")) == nil
	if links {
		if err := os.Symlink(outside, filepath.Join(dir, "linkdir")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("sub/a.pyi", filepath.Join(dir, "inside.pyi")); err != nil {
			t.Fatal(err)
		}
	}

	files, err := ReadProject(dir, []string{"sub/a.pyi"})
	if err != nil || len(files) != 1 || files[0].Name != "a" || files[0].Path != filepath.Join(dir, "sub", "a.pyi") {
		t.Fatalf("got %+v, %v", files, err)
	}
	if files, err := ReadProject(filepath.Join(dir, "missing"), nil); err != nil || files != nil {
		t.Errorf("without names: %v, %v", files, err)
	}
	tests := []struct {
		names []string
		want  string
	}{
		{[]string{"../" + filepath.Base(outside) + "/secret"}, "must be a path below the directory of the config file"},
		{[]string{"sub/../../x"}, "must be a path below"},
		{[]string{filepath.ToSlash(filepath.Join(outside, "secret"))}, "must be a path below"},
		{[]string{""}, "must be a path below"},
		{[]string{"missing.pyi"}, "missing.pyi: "},
		{[]string{"sub"}, "not a regular file"},
		{[]string{"bad.pyi"}, filepath.Join(dir, "bad.pyi") + ":3:1: a dialect file starts with"},
		{[]string{"big.pyi"}, "larger than 1048576 bytes"},
		{[]string{"large.pyi", "large.pyi", "large.pyi", "large.pyi", "large.pyi"}, "larger than 4194304 bytes together"},
		{make([]string, 33), "more than 32 dialect files"},
	}
	if links {
		tests = append(tests,
			struct {
				names []string
				want  string
			}{[]string{"link.pyi"}, "path escapes from parent"},
			struct {
				names []string
				want  string
			}{[]string{"linkdir/secret"}, "path escapes from parent"})
		if _, err := ReadProject(dir, []string{"inside.pyi"}); err != nil {
			t.Errorf("a link that stays inside: %v", err)
		}
	}
	if files, err := ReadProject(dir, []string{"bad.pyi", "sub/a.pyi"}); err == nil || len(files) != 1 || files[0].Name != "a" {
		t.Errorf("a good file after a bad one: %+v, %v", files, err)
	}
	// The limit for patterns is one for the whole project. Files up to it are returned,
	// because skyfmt goes on with them.
	var full []string
	for i := range 3 {
		name := fmt.Sprintf("p%d.pyi", i)
		write(filepath.Join(dir, name), fmt.Sprintf("dialect(name = \"p%d\", files = [%s])", i, patterns(maxPatterns)))
		full = append(full, name)
	}
	if files, err := ReadProject(dir, full[:2]); err != nil || len(files) != 2 {
		t.Errorf("patterns at the limit: %d files, %v", len(files), err)
	}
	if files, err := ReadProject(dir, full); err == nil || len(files) != 2 || !strings.Contains(err.Error(), "p2.pyi:1:1: the dialect files have more than 200 file patterns together") {
		t.Errorf("too many patterns: %d files, %v", len(files), err)
	}
	for _, tt := range tests {
		_, err := ReadProject(dir, tt.names)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%.80q: got %v, want %s", tt.names, err, tt.want)
		} else if strings.Contains(err.Error(), "password") {
			t.Errorf("the error shows a file from outside: %v", err)
		}
	}
}

func TestReadNamedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.pyi")
	if err := os.WriteFile(path, []byte(`dialect(name = "a")`), 0o644); err != nil {
		t.Fatal(err)
	}
	if f, err := Read(path); err != nil || f.Name != "a" {
		t.Errorf("got %+v, %v", f, err)
	}
	if _, err := Read(filepath.Dir(path)); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("directory: %v", err)
	}
	if _, err := Read(path + "x"); err == nil || strings.Count(err.Error(), path) != 1 {
		t.Errorf("missing file: %v", err)
	}
}

func TestLoadFunctionsInheritance(t *testing.T) {
	set, err := NewSet([]*File{
		parse(t, "base.pyi", `dialect(name = "base", load_functions = ["run", "_include2"])`),
		parse(t, "child.pyi", `dialect(name = "child", extends = "base")`),
		parse(t, "override.pyi", `dialect(name = "override", extends = "base", load_functions = ["other"])`),
	}, []string{"starlark"})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]string{"base": {"run", "_include2"}, "child": {"run", "_include2"}, "override": {"other"}} {
		if got := set.Dialect(name).LoadFunctions; !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

func TestRootFilesInheritance(t *testing.T) {
	set, err := NewSet([]*File{
		parse(t, "base.pyi", `dialect(name = "base", root_files = ["ROOT", "ROOT.old"])`),
		parse(t, "child.pyi", `dialect(name = "child", extends = "base")`),
		parse(t, "override.pyi", `dialect(name = "override", extends = "base", root_files = ["OTHER"])`),
	}, []string{"starlark"})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]string{"base": {"ROOT", "ROOT.old"}, "child": {"ROOT", "ROOT.old"}, "override": {"OTHER"}} {
		if got := set.Dialect(name).RootFiles; !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

func TestLoadSuffixInheritance(t *testing.T) {
	base := parse(t, "base.pyi", `dialect(name = "base", load_suffix = ".ext")`)
	child := parse(t, "child.pyi", `dialect(name = "child", extends = "base")`)
	override := parse(t, "override.pyi", `dialect(name = "override", extends = "base", load_suffix = ".other")`)

	set, err := NewSet([]*File{base, child, override}, []string{"bazel", "starlark"})
	if err != nil {
		t.Fatal(err)
	}
	if got := set.Dialect("base").LoadSuffix; got != ".ext" {
		t.Errorf("base.LoadSuffix = %q, want .ext", got)
	}
	if got := set.Dialect("child").LoadSuffix; got != ".ext" {
		t.Errorf("child.LoadSuffix = %q, want .ext", got)
	}
	if got := set.Dialect("override").LoadSuffix; got != ".other" {
		t.Errorf("override.LoadSuffix = %q, want .other", got)
	}
}

// 500 names is several times the largest host that Sky has data for.
func BenchmarkRead500Names(b *testing.B) {
	var text strings.Builder
	text.WriteString("dialect(name = \"big\", files = [\"*.big\"])\n")
	for i := range 50 {
		fmt.Fprintf(&text, "ns%d: Ns%[1]d\nclass Ns%[1]d:\n", i)
		for j := range 9 {
			fmt.Fprintf(&text, "    def f%d(name: str, deps: list[str] = [], mode: str | None = None, **kwargs) -> Thing:\n        \"\"\"Do the thing number %d.\"\"\"\n", j, j)
		}
	}
	path := filepath.Join(b.TempDir(), "big.pyi")
	if err := os.WriteFile(path, []byte(text.String()), 0o644); err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(text.Len()))
	b.ReportAllocs()
	for b.Loop() {
		files, err := ReadProject(filepath.Dir(path), []string{"big.pyi"})
		if err != nil {
			b.Fatal(err)
		}
		set, err := NewSet(files, nil)
		if err != nil {
			b.Fatal(err)
		}
		if set.Dialect("big") == nil {
			b.Fatal("no dialect")
		}
	}
}

func TestFormatStyleInheritance(t *testing.T) {
	files := []*File{
		parse(t, "base.pyi", `dialect(name = "base", format_style = "lucicfg")`),
		parse(t, "child.pyi", `dialect(name = "child", extends = "base")`),
		parse(t, "plain.pyi", `dialect(name = "plain")`),
	}
	checked, err := NewSet(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	loop := Unchecked([]*File{
		parse(t, "a.pyi", `dialect(name = "a", extends = "b")`),
		parse(t, "b.pyi", `dialect(name = "b", extends = "a")`),
	})
	misnamed := Unchecked([]*File{
		parse(t, "starlark.pyi", `dialect(name = "starlark", format_style = "lucicfg")`),
		parse(t, "plain.pyi", `dialect(name = "plain")`),
	})
	for _, tc := range []struct {
		set  *Set
		name string
		want bool
	}{
		{checked, "base", true},
		{checked, "child", true},
		{checked, "plain", false},
		{checked, "other", false},
		{Unchecked(files), "child", true},
		{loop, "a", false},
		{misnamed, "starlark", false},
		{misnamed, "plain", false},
		{nil, "base", false},
	} {
		if got := tc.set.Style(tc.name).TightClosing; got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
