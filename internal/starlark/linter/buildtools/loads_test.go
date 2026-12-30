package buildtools

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"

	"github.com/bazel-contrib/buildtools/v10/build"
	"github.com/bazel-contrib/buildtools/v10/warn"

	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

const (
	deprecatedHelper = "def helper(name):\n    \"\"\"Makes a rule.\n\n    Deprecated:\n        use new instead.\n    \"\"\"\n    native.genrule(name = name)\n"
	currentHelper    = "def helper(name):\n    \"\"\"Makes a rule.\"\"\"\n    native.genrule(name = name)\n"
)

// readingWith gives a check its own reader of loaded files.
func readingWith(readFile func(string) ([]byte, error)) *loads {
	return &loads{readFile: readFile, cache: newLoadCache(), call: newLoadRun()}
}

// writeWorkspace writes files into a new Bazel workspace.
func writeWorkspace(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// sharedHelper is a workspace where n packages load the same file.
func sharedHelper(n int, helper string) map[string]string {
	files := map[string]string{
		"MODULE.bazel":     "",
		"tools/BUILD":      "",
		"tools/helper.bzl": helper,
	}
	for i := range n {
		files[fmt.Sprintf("p%d/BUILD", i)] = "load(\"//tools:helper.bzl\", \"helper\")\n\nhelper(\"x\")\n"
	}
	return files
}

// runWith lints paths and returns the findings and the parses of loaded files.
func runWith(t *testing.T, cacheBytes int64, paths ...string) ([]linter.Finding, int64) {
	t.Helper()
	d := allRulesDriver(t)
	d.LoadCacheBytes = cacheBytes
	before := stats.loads.Load()
	result, err := d.Run(context.Background(), paths)
	if err != nil || len(result.Errors) > 0 {
		t.Fatalf("err=%v errors=%v", err, result.Errors)
	}
	return result.Findings, stats.loads.Load() - before
}

func countRule(findings []linter.Finding, rule string) int {
	n := 0
	for _, f := range findings {
		if f.Rule == rule {
			n++
		}
	}
	return n
}

func TestLoadedFileIsParsedOncePerWorker(t *testing.T) {
	const packages = 6
	root := writeWorkspace(t, sharedHelper(packages, deprecatedHelper))
	procs := runtime.GOMAXPROCS(4)
	t.Cleanup(func() { runtime.GOMAXPROCS(procs) })
	many, manyLoads := runWith(t, linter.DefaultLoadCacheBytes, root)
	runtime.GOMAXPROCS(1)

	off, offLoads := runWith(t, 0, root)
	on, onLoads := runWith(t, linter.DefaultLoadCacheBytes, root)
	tiny, tinyLoads := runWith(t, 1, root)

	for _, rule := range []string{"deprecated-function", "positional-args"} {
		if got := countRule(on, rule); got != packages {
			t.Errorf("%s: %d findings, want %d", rule, got, packages)
		}
	}
	if !reflect.DeepEqual(on, off) || !reflect.DeepEqual(tiny, off) {
		t.Errorf("findings depend on the cache:\noff  %+v\non   %+v\ntiny %+v", off, on, tiny)
	}
	if !reflect.DeepEqual(many, on) {
		t.Errorf("findings depend on the number of workers:\n4 %+v\n1 %+v", many, on)
	}
	// One parse for each set of files that the rules ask for.
	if onLoads > 2 || manyLoads > 4*2 {
		t.Errorf("parses of one loaded file: %d with 1 worker, %d with 4; want at most 2 for each worker", onLoads, manyLoads)
	}
	if offLoads < 2*packages || tinyLoads != offLoads {
		t.Errorf("parses: off=%d tiny=%d, want the same number, at least %d", offLoads, tinyLoads, 2*packages)
	}
}

// Two workspaces of one run can have different files with the same label.
func TestLoadCacheKeepsWorkspacesApart(t *testing.T) {
	old := writeWorkspace(t, sharedHelper(1, deprecatedHelper))
	current := writeWorkspace(t, sharedHelper(1, currentHelper))
	for _, paths := range [][]string{{old, current}, {current, old}} {
		findings, _ := runWith(t, linter.DefaultLoadCacheBytes, paths...)
		if got := countRule(findings, "deprecated-function"); got != 1 {
			t.Errorf("%d deprecated-function findings, want only the one of the first workspace", got)
		}
	}
}

// Two labels can name one file and give it different packages. Its relative loads
// then mean different files, so the first label must not decide for the second.
func TestLoadCacheKeepsPackagesApart(t *testing.T) {
	const helper = "load(\":impl.bzl\", \"impl\")\n\ndef helper(name):\n    impl(name)\n"
	call := func(label string) string {
		return "load(\"" + label + "\", \"helper\")\n\nhelper(\"x\")\n"
	}
	via := func(label string) string {
		return "load(\"" + label + "\", inner = \"helper\")\n\ndef helper(name):\n    inner(name)\n"
	}
	for name, files := range map[string]map[string]string{
		"direct": {
			"a/BUILD": call("//:tools/helper.bzl"),
			"b/BUILD": call("//tools:helper.bzl"),
		},
		"both in one file": {
			"a/BUILD": "load(\"//:tools/helper.bzl\", other = \"helper\")\n" + call("//:tools/helper.bzl"),
			"b/BUILD": "load(\"//:tools/helper.bzl\", other = \"missing\")\nload(\"//via:two.bzl\", \"helper\")\n\nhelper(\"x\")\n",

			"via/BUILD":   "",
			"via/two.bzl": via("//tools:helper.bzl"),
		},
		"through another file": {
			"a/BUILD":     call("//via:one.bzl"),
			"b/BUILD":     call("//via:two.bzl"),
			"via/BUILD":   "",
			"via/one.bzl": via("//:tools/helper.bzl"),
			"via/two.bzl": via("//tools:helper.bzl"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			files["MODULE.bazel"] = ""
			files["tools/BUILD"] = ""
			files["tools/helper.bzl"] = helper
			files["tools/impl.bzl"] = "def impl(name):\n    native.genrule(name = name)\n"
			root := writeWorkspace(t, files)
			a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
			for _, paths := range [][]string{{a, b}, {b, a}, {a, b, a, b}} {
				off, _ := runWith(t, 0, paths...)
				on, _ := runWith(t, linter.DefaultLoadCacheBytes, paths...)
				if !reflect.DeepEqual(on, off) {
					t.Errorf("findings depend on the cache:\noff %+v\non  %+v", off, on)
				}
				if got := countRule(off, "positional-args"); got != 1 {
					t.Errorf("%d positional-args findings, want the one of b", got)
				}
			}
		})
	}
}

// An editor keeps its driver and lints a buffer again after another file changed.
func TestLoadCacheSeesChangesBetweenCalls(t *testing.T) {
	root := writeWorkspace(t, sharedHelper(1, currentHelper))
	path := filepath.Join(root, "p0", "BUILD")
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	d := allRulesDriver(t)
	for _, step := range []struct {
		helper string
		want   int
	}{{currentHelper, 0}, {deprecatedHelper, 1}, {currentHelper, 0}} {
		if err := os.WriteFile(filepath.Join(root, "tools", "helper.bzl"), []byte(step.helper), 0o644); err != nil {
			t.Fatal(err)
		}
		findings, err := d.RunContentInWorkspace(path, content, root)
		if err != nil {
			t.Fatal(err)
		}
		if got := countRule(findings, "deprecated-function"); got != step.want {
			t.Errorf("%d deprecated-function findings, want %d", got, step.want)
		}
	}
}

// The files of a run share the trees of the files that they load. If this fails
// after an update of buildtools, a check edits a loaded tree, and the next file
// would see the edit.
func TestLoadedTreesStayUnchanged(t *testing.T) {
	files := map[string]string{
		"tools/internal/helper.bzl": "load(\":more.bzl\", \"more\")\nvisibility([\"//tools\"])\n" + deprecatedHelper +
			"\ndef outer(name):\n    more(name)\n\nmy_rule = rule(implementation = outer)\n",
		"tools/internal/more.bzl": currentHelper + "\nmore = helper\n",
	}
	readFile := func(name string) ([]byte, error) {
		if content, ok := files[name]; ok {
			return []byte(content), nil
		}
		return nil, os.ErrNotExist
	}
	const main = "load(\"//tools/internal:helper.bzl\", \"helper\", \"my_rule\", \"outer\")\n\ndef macro():\n    outer(\"x\")\n    cc_library(name = \"y\")\n\nhelper(\"x\")\nmy_rule(\"z\")\n"

	shared := &loads{readFile: readFile, root: "r", cache: newLoadCache(), call: newLoadRun(), limit: linter.DefaultLoadCacheBytes}
	for _, name := range slices.Sorted(maps.Keys(warn.MultiFileWarningMap)) {
		for _, path := range []string{"p/BUILD", "p/defs.bzl"} {
			f, err := build.Parse(path, []byte(main))
			if err != nil {
				t.Fatal(err)
			}
			f.WorkspaceRoot, f.Pkg, f.Label = "/ws", "p", filepath.Base(path)
			buildtoolsCheck(name, shared)(f)
		}
	}

	seen := 0
	// A tree that no check read is parsed now, outside a check.
	shared.cache.readFile, shared.cache.run = readFile, shared.call
	for key, reader := range shared.cache.readers {
		for name, content := range files {
			before := stats.loads.Load()
			tree := reader.GetFile("tools/internal", filepath.Base(name))
			if tree == nil || stats.loads.Load() != before {
				continue // no check read it
			}
			want, err := build.Parse(name, []byte(content))
			if err != nil {
				t.Fatal(err)
			}
			want.Pkg, want.Label = tree.Pkg, tree.Label // set by the reader
			if seen++; !sameFile(tree, want) {
				t.Errorf("a check changed %s (%+v):\n%s", name, key, build.FormatWithoutRewriting(tree))
			}
		}
	}
	// helper.bzl in each of the three sets, and more.bzl through helper.bzl.
	if seen < 4 {
		t.Errorf("only %d loaded trees were compared, want 4", seen)
	}
}

func TestLoadCacheStaysNearItsLimit(t *testing.T) {
	const fileBytes, limit = 1000, 100_000
	readFile := func(string) ([]byte, error) { return make([]byte, fileBytes), nil }
	c := newLoadCache()
	for i := range 1000 {
		r := c.reader(readerKey{"r", allFiles}, &build.File{}, newLoadRun(), readFile, limit)
		r.GetFile("p", fmt.Sprint(i, ".bzl"))
		if most := int64(limit + fileBytes*treeBytesPerSourceByte + entryBytes); c.size > most {
			t.Fatalf("after %d files the cache has about %d bytes, want at most %d", i+1, c.size, most)
		}
	}
}
