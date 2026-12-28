package buildtools

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

// kept is a cache that lives from one lint to the next, as in an editor.
type kept struct {
	files map[string]string
	cache *loadCache
}

func (k *kept) lint(t *testing.T, path, content string, cached bool) []string {
	t.Helper()
	l := readingWith(func(name string) ([]byte, error) {
		if content, ok := k.files[name]; ok {
			return []byte(content), nil
		}
		return nil, os.ErrNotExist
	})
	if cached {
		l.cache, l.limit = k.cache, linter.DefaultLoadCacheBytes
	}
	f, err := build.Parse(path, []byte(content))
	if err != nil {
		t.Fatalf("%v\n%s", err, content)
	}
	f.Pkg, f.Label = filepath.Dir(path), filepath.Base(path)
	found := []string{}
	for _, finding := range buildtoolsCheck("unnamed-macro", l)(f) {
		found = append(found, fmt.Sprintf("%d: %s", finding.Start.Line, finding.Message))
	}
	return found
}

// A later edit does not search the loaded files for macros again, and still sees
// each change of them.
func TestLoadedMacrosAreKept(t *testing.T) {
	k := &kept{cache: newLoadCache(), files: map[string]string{
		"lib/a.bzl": "load(\":b.bzl\", \"inner\")\n\ndef a(name):\n    inner(name)\n\ndef plain(name):\n    print(name)\n",
		"lib/b.bzl": "def inner(name):\n    native.genrule(name = name)\n",
	}}
	const content = "load(\"//lib:a.bzl\", \"a\", other = \"plain\")\n\ndef one():\n    a(\"x\")\n\ndef two():\n    other(\"x\")\n"
	lint := func(step string, want int, search bool) {
		t.Helper()
		before := stats.macros.Load()
		got := k.lint(t, "p/defs.bzl", content, true)
		if searched := stats.macros.Load() != before; searched != search {
			t.Errorf("%s: searched the loaded files: %v, want %v", step, searched, search)
		}
		if alone := k.lint(t, "p/defs.bzl", content, false); len(got) != want || !reflect.DeepEqual(got, alone) {
			t.Errorf("%s: got %q, want %d findings as in %q", step, got, want, alone)
		}
	}
	macro := k.files["lib/b.bzl"]
	for _, step := range []struct {
		inner string
		want  int
	}{{macro, 1}, {"def inner(name):\n    print(name)\n", 0}, {macro, 1}} {
		k.files["lib/b.bzl"] = step.inner
		for i, search := range []bool{true, true, false, false} {
			lint(fmt.Sprintf("%d findings, lint %d", step.want, i+1), step.want, search)
		}
	}
}

// Only a public function without a name can lack one, so nothing else needs to
// know what the loaded files hold.
func TestLoadedMacrosAreOnlySearchedWhenNeeded(t *testing.T) {
	const load = "load(\"//lib:a.bzl\", \"a\", \"b\")\n\n"
	for path, content := range map[string]string{
		"p/reexport.bzl": load + "x = a\n",
		"p/named.bzl":    load + "def one(name):\n    a(name)\n\ndef _two():\n    b()\n",
		"p/BUILD":        load + "a(name = \"x\")\n",
		"WORKSPACE":      load + "a()\n",
	} {
		k := &kept{cache: newLoadCache(), files: map[string]string{"lib/a.bzl": "load(\":b.bzl\", \"b\")\n\na = b\n"}}
		before := stats.reads.Load()
		for range 4 {
			if got := k.lint(t, path, content, true); len(got) != 0 {
				t.Errorf("%s: %q, want no findings", path, got)
			}
		}
		if got := stats.reads.Load() - before; got != 0 {
			t.Errorf("%s: %d reads of loaded files, want none", path, got)
		}
	}
}

// The files behind a loaded symbol are of interest only if the check asks for that
// symbol, whatever else the linted file loads from the same file.
func TestLoadedMacrosAreSearchedOneByOne(t *testing.T) {
	const content = "load(\"//lib:a.bzl\", \"cheap\", \"heavy\")\n\ndef one():\n    cheap(1)\n\ndef two(name):\n    heavy(name)\n"
	k := &kept{cache: newLoadCache(), files: map[string]string{
		"lib/a.bzl": "load(\":b.bzl\", \"b\")\n\ndef cheap(x):\n    print(x)\n\ndef heavy(name):\n    b(name)\n",
		"lib/b.bzl": "def b(name):\n    native.genrule(name = name)\n",
	}}
	loads := stats.loads.Load()
	for i := range 4 {
		reads := stats.reads.Load()
		if got := k.lint(t, "p/defs.bzl", content, true); len(got) != 0 {
			t.Errorf("lint %d: %q, want no findings", i+1, got)
		}
		if got := stats.reads.Load() - reads; got != 1 {
			t.Errorf("lint %d: %d reads, want 1", i+1, got)
		}
	}
	if got := stats.loads.Load() - loads; got != 1 {
		t.Errorf("%d parses of loaded files, want 1", got)
	}
}

// The linted file is not saved yet, so a library that loads it back must see the
// text of the editor through it, or the last one on disk, as without a cache.
func TestLoadedMacroThatLeadsBack(t *testing.T) {
	const load = "load(\"//lib:a.bzl\", \"a\")\n\ndef one():\n    a()\n\n"
	const back = "load(\"//p:defs.bzl\", \"back\")\n\ndef a():\n    back()\n"
	k := &kept{cache: newLoadCache(), files: map[string]string{
		"lib/a.bzl":  back,
		"p/defs.bzl": load,
	}}
	for i, content := range []string{"", "", "def back():\n    print()\n", "def back():\n    native.alias()\n", "def back():\n    print()\n", "back = rule()\n"} {
		want := k.lint(t, "p/defs.bzl", load+content, false)
		if got := k.lint(t, "p/defs.bzl", load+content, true); !reflect.DeepEqual(got, want) {
			t.Errorf("edit %d: got %q, want %q", i, got, want)
		}
	}
}

// A load can ask for a name that is no identifier. Another symbol still counts.
func TestLoadedMacroWithOddName(t *testing.T) {
	k := &kept{cache: newLoadCache(), files: map[string]string{
		"lib/b.bzl": "x = rule()\n",
	}}
	for _, name := range []string{"a-b", "if", "", "x = rule()\\ny"} {
		content := fmt.Sprintf("load(\"//lib:b.bzl\", y = \"%s\", z = \"x\")\n\ndef one():\n    y()\n\ndef two():\n    z()\n", name)
		for i := range 3 {
			want := k.lint(t, "p/defs.bzl", content, false)
			if got := k.lint(t, "p/defs.bzl", content, true); len(got) != 1 || !reflect.DeepEqual(got, want) {
				t.Errorf("%q, edit %d: got %q, want %q", name, i, got, want)
			}
		}
	}
}

// Any sequence of edits, of the linted file and of the files that it loads, gives
// the findings that a lint without a cache gives. The files can load each other and
// the linted file.
func TestLoadedMacrosMatchUncachedLint(t *testing.T) {
	const files, funcs = 5, 3
	random := rand.New(rand.NewPCG(1, 2))
	source := func(self int) string {
		var loads, body strings.Builder
		names := []string{"print", "native.glob", "native.genrule"}
		for other := range files {
			if other == self || random.IntN(2) == 0 {
				continue
			}
			name := fmt.Sprintf("l%d", other)
			label := []string{"//p:d%d.bzl", ":d%d.bzl"}[random.IntN(2)]
			fmt.Fprintf(&loads, "load(\""+label+"\", %s = \"f%d\")\n", other, name, random.IntN(funcs))
			names = append(names, name, name)
		}
		for i := range funcs {
			switch random.IntN(8) {
			case 0:
				fmt.Fprintf(&body, "f%d = rule()\n", i)
			case 1:
				if name := names[len(names)-1]; !strings.Contains(name, ".") {
					fmt.Fprintf(&body, "f%d = %s\n", i, name)
				}
			default:
				fmt.Fprintf(&body, "def f%d(x):\n    %s(x)\n    %s(x)\n", i, names[random.IntN(len(names))], names[random.IntN(len(names))])
			}
		}
		return loads.String() + "\n" + body.String()
	}
	searches, lints := int64(0), int64(0)
	for round := range 200 {
		k := &kept{cache: newLoadCache(), files: map[string]string{}}
		for i := range files {
			k.files[fmt.Sprintf("p/d%d.bzl", i)] = source(i)
		}
		// Every other linted file is one that no library loads.
		path := []string{"p/d0.bzl", "p/main.bzl"}[round%2]
		content := source(0)
		for edit := range 12 {
			switch random.IntN(4) {
			case 0:
				i := random.IntN(files)
				k.files[fmt.Sprintf("p/d%d.bzl", i)] = source(i)
			case 1:
				content = source(0)
			}
			want := k.lint(t, path, content, false)
			before := stats.macros.Load()
			got := k.lint(t, path, content, true)
			searches, lints = searches+stats.macros.Load()-before, lints+1
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("round %d, edit %d:\ngot  %q\nwant %q\n%s\n%v", round, edit, got, want, content, k.files)
			}
		}
	}
	if searches == 0 || searches >= lints {
		t.Errorf("%d searches in %d lints: the kept answers were not tested", searches, lints)
	}
}
