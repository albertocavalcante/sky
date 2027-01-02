package tester

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/repository"
)

// loadTree writes files, named by slash paths, below a new directory whose
// path has no symlinks, so that tests can compare it with resolved paths.
func loadTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	addFiles(t, dir, files)
	return dir
}

func addFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, path, body)
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks need a privilege on Windows: %v", err)
		}
		t.Fatal(err)
	}
}

func labelOptions(repos map[string]string) Options {
	opts := DefaultOptions()
	opts.Loads = LoadOptions{
		Markers:      repository.Markers("bazel"),
		PackageFiles: repository.PackageFiles("bazel"),
		Repos:        repos,
		RepoName:     repository.BazelName,
	}
	return opts
}

// loadIn runs a test at root/file that loads x from module and checks it.
func loadIn(root, file, module, want string, repos map[string]string) error {
	path := filepath.Join(root, filepath.FromSlash(file))
	src := fmt.Sprintf("load(%q, \"x\")\ndef test_x():\n    assert.eq(x, %q)\n", module, want)
	res, err := New(labelOptions(repos)).RunFile(path, []byte(src))
	if err != nil {
		return err
	}
	if len(res.Tests) != 1 || !res.Tests[0].Passed {
		return fmt.Errorf("tests = %+v", res.Tests)
	}
	return nil
}

func wantLoadError(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Error("the load succeeded, want an error")
		return
	}
	for _, part := range parts {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error = %v\nwant it to contain %q", err, part)
		}
	}
}

func TestLabelResolution(t *testing.T) {
	root := loadTree(t, map[string]string{
		"MODULE.bazel":        "module(name = \"own\")\n",
		"x.bzl":               "x = 'root'\n",
		"bom.bzl":             "\xef\xbb\xbfx = 'bom'\n",
		"pkg/BUILD":           "",
		"pkg/x.bzl":           "x = 'pkg'\n",
		"pkg/sub/x.bzl":       "x = 'sub'\n",
		"loose/x.bzl":         "x = 'loose'\n",
		"with space/ação.bzl": "x = 'unicode'\n",
		"dep/x.bzl":           "x = 'dep root'\n",
		"dep/p/y.bzl":         "load('//:x.bzl', _x = 'x')\nx = 'via ' + _x\n",
		"dep/p/main.bzl":      "load('@//:x.bzl', _x = 'x')\nx = 'main is ' + _x\n",
		"nested/WORKSPACE":    "",
		"nested/x.bzl":        "x = 'nested'\n",
	})
	repos := map[string]string{"dep": filepath.Join(root, "dep"), "dep+": filepath.Join(root, "dep")}
	for _, tc := range []struct{ file, module, want string }{
		{"t.star", "//:x.bzl", "root"},
		{"pkg/sub/t.star", "//:x.bzl", "root"},
		{"pkg/sub/t.star", "@//pkg:x.bzl", "pkg"},
		{"t.star", "@own//pkg:x.bzl", "pkg"},
		{"t.star", "//pkg:sub/x.bzl", "sub"},
		{"t.star", "//pkg/sub:x.bzl", "sub"},  // no BUILD file is needed
		{"pkg/sub/t.star", ":x.bzl", "pkg"},   // the package is pkg
		{"pkg/sub/t.star", "x.bzl", "sub"},    // a plain path is relative to the file
		{"pkg/sub/t.star", "../x.bzl", "pkg"}, // as before
		{"loose/t.star", ":x.bzl", "loose"},   // no BUILD file above
		{"t.star", "//with space:ação.bzl", "unicode"},
		{"t.star", "//:bom.bzl", "bom"},
		{"t.star", "@dep//:x.bzl", "dep root"},
		{"t.star", "@@dep+//:x.bzl", "dep root"},
		{"t.star", "@dep//p:y.bzl", "via dep root"},
		{"t.star", "@dep//p:main.bzl", "main is root"},
		{"nested/t.star", "//:x.bzl", "nested"}, // the nearest marker wins
	} {
		if err := loadIn(root, tc.file, tc.module, tc.want, repos); err != nil {
			t.Errorf("%s loads %s: %v", tc.file, tc.module, err)
		}
	}
	for _, tc := range []struct{ file, module, want string }{
		{"t.star", "//pkg/x.bzl", `write "//pkg:x.bzl"`},
		{"t.star", "//pkg:gone.bzl", filepath.Join(root, "pkg", "gone.bzl")},
		{"t.star", "//gone/deep:x.bzl", filepath.Join(root, "gone", "deep", "x.bzl")},
		{"t.star", "//pkg:sub", "not a regular file"},
		{"t.star", "@other//:x.bzl", "-repo other=DIR"},
		{"t.star", "@@own//:x.bzl", `repository "own"`}, // not a canonical name
		{"t.star", filepath.ToSlash(filepath.Join(root, "x.bzl")), "unsupported load path"},
	} {
		wantLoadError(t, loadIn(root, tc.file, tc.module, "", repos), tc.want)
	}
}

// A mapped directory is a repository root without any marker, under the path
// the user gave and under its real path.
func TestMappedDirectoryIsARoot(t *testing.T) {
	top := loadTree(t, map[string]string{
		"ws/MODULE.bazel": "",
		"dep/x.bzl":       "x = 'dep root'\n",
		"dep/p/y.bzl":     "load('//:x.bzl', _x = 'x')\nx = _x\n",
	})
	link := filepath.Join(top, "link")
	symlink(t, filepath.Join(top, "dep"), link)
	repos := map[string]string{"dep": link}
	if err := loadIn(filepath.Join(top, "ws"), "t.star", "@dep//p:y.bzl", "dep root", repos); err != nil {
		t.Errorf("loaded file: %v", err)
	}
	if err := loadIn(link, "p/t.star", "//:x.bzl", "dep root", repos); err != nil {
		t.Errorf("test file: %v", err)
	}
}

// A prelude in another repository loads from there.
func TestPreludeLoadsFromItsOwnRepository(t *testing.T) {
	top := loadTree(t, map[string]string{
		"ws/MODULE.bazel":       "",
		"shared/WORKSPACE":      "",
		"shared/p/prelude.star": "load('//:h.star', _h = 'h')\nshared = _h\n",
		"shared/h.star":         "h = 7\n",
	})
	opts := labelOptions(nil)
	opts.Preludes = []string{filepath.Join(top, "shared", "p", "prelude.star")}
	res := runSrc(t, filepath.Join(top, "ws", "t.star"), "def test_x():\n    assert.eq(shared, 7)\n", opts)
	if !res.Tests[0].Passed {
		t.Error(res.Tests[0].Error)
	}
}

func TestLabelNeedsARepositoryRoot(t *testing.T) {
	dir := loadTree(t, map[string]string{"x.bzl": "x = 'here'\n", "sub/keep": ""})
	wantLoadError(t, loadIn(dir, "t.star", "//:x.bzl", "", nil), "no repository root above", "MODULE.bazel")
	// The forms that need no root work without one.
	for _, tc := range [][2]string{{"t.star", ":x.bzl"}, {"t.star", "x.bzl"}, {"sub/t.star", "../x.bzl"}} {
		if err := loadIn(dir, tc[0], tc[1], "here", nil); err != nil {
			t.Errorf("%s: %v", tc[1], err)
		}
	}
}

func TestLoadCannotLeaveTheRepositories(t *testing.T) {
	top := loadTree(t, map[string]string{
		"secret.bzl":      "x = 'secret'\n",
		"dir/secret.bzl":  "x = 'secret'\n",
		"ws/MODULE.bazel": "",
		"ws/inside.bzl":   "x = 'inside'\n",
		"ws/climb.bzl":    "load('../secret.bzl', _x = 'x')\nx = _x\n",
		"wsother/x.bzl":   "x = 'sibling with the same prefix'\n",
		"dep/x.bzl":       "x = 'dep'\n",
	})
	ws := filepath.Join(top, "ws")
	symlink(t, filepath.Join(top, "secret.bzl"), filepath.Join(ws, "link.bzl"))
	symlink(t, filepath.Join("..", "dir"), filepath.Join(ws, "linkdir"))
	symlink(t, filepath.Join(ws, "inside.bzl"), filepath.Join(ws, "ok.bzl"))
	symlink(t, filepath.Join(top, "dep", "x.bzl"), filepath.Join(ws, "todep.bzl"))
	symlink(t, filepath.Join(top, "secret.bzl"), filepath.Join(top, "dep", "link.bzl"))
	symlink(t, "loop.bzl", filepath.Join(ws, "loop.bzl"))
	symlink(t, filepath.Join(top, "dep"), filepath.Join(top, "deplink"))
	repos := map[string]string{"dep": filepath.Join(top, "deplink")}

	for _, module := range []string{
		"//:link.bzl", ":link.bzl", "link.bzl", "//linkdir:secret.bzl", "linkdir/secret.bzl",
		"../secret.bzl", "../wsother/x.bzl", "sub/../../secret.bzl", "//:climb.bzl", "@dep//:link.bzl",
	} {
		wantLoadError(t, loadIn(ws, "t.star", module, "secret", repos), "is outside")
	}
	wantLoadError(t, loadIn(ws, "t.star", "//:loop.bzl", "", repos), "loop.bzl")
	// A label is confined even when the importing file is in no repository.
	wantLoadError(t, loadIn(top, "t.star", "@dep//:link.bzl", "", repos), "is outside")

	// Links are fine while they stay inside, or point into a mapped directory.
	// A mapped directory may itself be a link, as in Bazel's external directory.
	for module, want := range map[string]string{"//:ok.bzl": "inside", "@dep//:x.bzl": "dep", "//:todep.bzl": "dep", "../dep/x.bzl": "dep"} {
		if err := loadIn(ws, "t.star", module, want, repos); err != nil {
			t.Errorf("%s: %v", module, err)
		}
	}
	wantLoadError(t, loadIn(ws, "t.star", "//:todep.bzl", "", nil), "is outside")
}

// Each module prints once when it runs, however it is spelled.
func TestOneFileIsOneModule(t *testing.T) {
	root := loadTree(t, map[string]string{
		"MODULE.bazel": "module(name = \"own\")\n",
		"lib/Once.bzl": "print('ran')\ndef x(): pass\n",
		"lib/via.bzl":  "load(':Once.bzl', _x = 'x')\nvia = _x\n",
	})
	lib := filepath.Join(root, "lib")
	spellings := []string{"//lib:Once.bzl", "lib/Once.bzl", "lib/../lib/Once.bzl", "@//lib:Once.bzl", "@own//lib:Once.bzl", "@a//:Once.bzl", "@b//:Once.bzl", "//:lib/Once.bzl"}
	if _, err := os.Stat(filepath.Join(lib, "ONCE.BZL")); err == nil {
		spellings = append(spellings, "//lib:ONCE.BZL", "//LIB:once.bzl")
	}
	if runtime.GOOS != "windows" {
		symlink(t, lib, filepath.Join(root, "link"))
		spellings = append(spellings, "//link:Once.bzl")
	}
	var src strings.Builder
	src.WriteString("load('//lib:via.bzl', 'via')\n")
	for i, s := range spellings {
		fmt.Fprintf(&src, "load(%q, x%d = 'x')\n", s, i)
	}
	src.WriteString("def test_same():\n")
	for i := range spellings {
		fmt.Fprintf(&src, "    assert.eq(x%d, via)\n", i)
	}
	opts := labelOptions(map[string]string{"a": lib, "b": filepath.Join(root, "lib", ".")})
	res := runSrc(t, filepath.Join(root, "t.star"), src.String(), opts)
	if len(res.Tests) != 1 || !res.Tests[0].Passed {
		t.Errorf("tests = %+v", res.Tests)
	}
	if n := strings.Count(res.Output, "ran"); n != 1 {
		t.Errorf("the module ran %d times, want 1", n)
	}
}

// "@toml.bzl" is short for "@toml.bzl//:toml.bzl".
func TestRepositoryShorthand(t *testing.T) {
	root := loadTree(t, map[string]string{
		"MODULE.bazel":     "module(name = 'own.bzl')\n",
		"own.bzl":          "x = 'own'\n",
		"dep/MODULE.bazel": "module(name = 'toml.bzl')\n",
		"dep/toml.bzl":     "x = 'dep'\n",
	})
	repos := map[string]string{"toml.bzl": filepath.Join(root, "dep")}
	for module, want := range map[string]string{"@toml.bzl": "dep", "@@toml.bzl": "dep", "@own.bzl": "own"} {
		if err := loadIn(root, "t.star", module, want, repos); err != nil {
			t.Errorf("%s: %v", module, err)
		}
	}
	wantLoadError(t, loadIn(root, "t.star", "@none.bzl", "", repos), "-repo none.bzl=DIR")
	wantLoadError(t, loadIn(root, "t.star", "@other.bzl", "", map[string]string{"other.bzl": filepath.Join(root, "dep")}), "other.bzl")
}

// Hard links share content but not their place, so ":y.bzl" differs.
func TestHardLinksAreDifferentModules(t *testing.T) {
	root := loadTree(t, map[string]string{
		"MODULE.bazel": "",
		"a/x.bzl":      "load('y.bzl', _y = 'y')\nx = _y\n",
		"a/y.bzl":      "y = 'a'\ndef f(): pass\n",
		"b/y.bzl":      "y = 'b'\n",
	})
	if err := os.Link(filepath.Join(root, "a", "x.bzl"), filepath.Join(root, "b", "x.bzl")); err != nil {
		t.Skip(err)
	}
	if err := os.Link(filepath.Join(root, "a", "y.bzl"), filepath.Join(root, "a", "z.bzl")); err != nil {
		t.Skip(err)
	}
	src := "load('//a:x.bzl', a = 'x')\nload('//b:x.bzl', b = 'x')\nload('//a:z.bzl', zf = 'f')\nload('//a:y.bzl', 'f')\n" +
		"def test_x():\n    assert.eq([a, b], ['a', 'b'])\n    assert.ne(f, zf)\n"
	res := runSrc(t, filepath.Join(root, "t.star"), src, labelOptions(nil))
	if !res.Tests[0].Passed {
		t.Error(res.Tests[0].Error)
	}
}

func TestLoadErrorsNameTheChain(t *testing.T) {
	root := loadTree(t, map[string]string{
		"MODULE.bazel": "",
		"a.bzl":        "load('//p:b.bzl', 'b')\na = b\n",
		"p/b.bzl":      "load('@dep//:c.bzl', 'c')\nb = c\n",
		"dep/c.bzl":    "c = missing_name()\n",
		"loop1.bzl":    "load('//:loop2.bzl', _y = 'y')\nx = 1\n",
		"loop2.bzl":    "load('loop1.bzl', _x = 'x')\ny = 1\n",
		"enter.bzl":    "load('loop1.bzl', _x = 'x')\nx = 1\n",
		"self.bzl":     "load(':self.bzl', _x = 'x')\nx = 1\n",
	})
	at := func(name string) string { return filepath.Join(root, filepath.FromSlash(name)) }
	repos := map[string]string{"dep": at("dep")}

	_, err := New(labelOptions(repos)).RunFile(at("t.star"), []byte("load('//:a.bzl', 'a')\n"))
	wantLoadError(t, err, "cannot load //:a.bzl: cannot load //p:b.bzl: cannot load @dep//:c.bzl", at("dep/c.bzl")+":1:5: undefined: missing_name")
	trace := FormatError(err)
	for _, frame := range []string{at("t.star") + ":1:1", at("a.bzl") + ":1:1", at("p/b.bzl") + ":1:1"} {
		if !strings.Contains(trace, frame) {
			t.Errorf("trace does not name %s:\n%s", frame, trace)
		}
	}

	_, err = New(labelOptions(repos)).RunFile(at("t.star"), []byte("load('//:enter.bzl', 'x')\n"))
	wantLoadError(t, err, "load cycle: "+at("loop1.bzl")+" -> "+at("loop2.bzl")+" -> "+at("loop1.bzl"))
	_, err = New(labelOptions(repos)).RunFile(at("t.star"), []byte("load('//:self.bzl', 'x')\n"))
	wantLoadError(t, err, "load cycle: "+at("self.bzl")+" -> "+at("self.bzl"))
}

func TestManyLoads(t *testing.T) {
	const width, depth = 1500, 300
	files := map[string]string{"MODULE.bazel": "", "deep/m0.bzl": "x = 0\n"}
	var src strings.Builder
	for i := range width {
		// All files have one size, the worst case for finding other spellings.
		files[fmt.Sprintf("wide/m%04d.bzl", i)] = fmt.Sprintf("load('//deep:m0.bzl', _x = 'x')\nx = %4d + _x\n", i)
		fmt.Fprintf(&src, "load('//wide:m%04d.bzl', w%d = 'x')\n", i, i)
	}
	for i := 1; i <= depth; i++ {
		files[fmt.Sprintf("deep/m%d.bzl", i)] = fmt.Sprintf("load(':m%d.bzl', _x = 'x')\nx = _x + 1\n", i-1)
	}
	fmt.Fprintf(&src, "load('//deep:m%d.bzl', 'x')\ndef test_x():\n    assert.eq((x, w%d), (%d, %d))\n", depth, width-1, depth, width-1)
	root := loadTree(t, files)
	res := runSrc(t, filepath.Join(root, "t.star"), src.String(), labelOptions(nil))
	if len(res.Tests) != 1 || !res.Tests[0].Passed {
		t.Fatalf("tests = %+v", res.Tests)
	}
}

// Coverage and reports name a loaded file by its real path.
func TestLabelLoadsInCoverageAndReports(t *testing.T) {
	root := loadTree(t, map[string]string{
		"MODULE.bazel": "",
		"lib/a.bzl":    "def f(n):\n    if n:\n        return len([n])\n    fail('from lib')\ndef unused():\n    return len('')\n",
		"dep/b.bzl":    "def g():\n    return len([])\n",
	})
	opts := labelOptions(map[string]string{"dep": filepath.Join(root, "dep")})
	opts.Coverage = true
	r := New(opts)
	src := "load('//lib:a.bzl', 'f')\nload('@dep//:b.bzl', 'g')\ndef test_ok():\n    f(1)\n    g()\ndef test_bad():\n    f(0)\n"
	res, err := r.RunFile(filepath.Join(root, "t.star"), []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	lib := filepath.Join(root, "lib", "a.bzl")
	report := r.CoverageReport()
	if fc := report.Files[lib]; fc == nil || fc.Lines.Hits[3] == 0 {
		t.Fatalf("no coverage for %s: %+v", lib, fc)
	}
	if fc := report.Files[filepath.Join(root, "dep", "b.bzl")]; fc != nil {
		t.Errorf("coverage has a file of a mapped repository: %+v", fc)
	}
	if hits, ok := report.Files[lib].Lines.Hits[6]; !ok || hits != 0 {
		t.Errorf("a function that never ran must count as missing: %v", report.Files[lib].Lines.Hits)
	}
	run := &RunResult{Files: []FileResult{*res}}
	var js, junit bytes.Buffer
	if err := (&JSONReporter{}).ReportSummary(&js, run); err != nil {
		t.Fatal(err)
	}
	if err := (&JUnitReporter{}).ReportSummary(&junit, run); err != nil {
		t.Fatal(err)
	}
	if err := xml.Unmarshal(junit.Bytes(), new(struct{})); err != nil {
		t.Error(err)
	}
	for name, out := range map[string]string{"json": js.String(), "junit": junit.String()} {
		if !strings.Contains(filepath.ToSlash(strings.ReplaceAll(out, `\\`, `\`)), filepath.ToSlash(lib)+":4:") {
			t.Errorf("%s does not name the failing line of the loaded file:\n%s", name, out)
		}
	}
}

// Mapped repositories are dependencies: their files are not in coverage unless
// the caller names the repository or the test itself is in it.
func TestCoverageOfMappedRepositories(t *testing.T) {
	top := loadTree(t, map[string]string{
		"ws/MODULE.bazel":      "",
		"ws/own.bzl":           "own = len([])\n",
		"ws/nested/WORKSPACE":  "",
		"ws/nested/n.bzl":      "n = len([])\n",
		"ws/third_party/v.bzl": "v = len([])\n",
		"dep/d.bzl":            "d = len([])\n",
		"dep/nested/WORKSPACE": "",
		"dep/nested/e.bzl":     "e = len([])\n",
	})
	at := func(name string) string { return filepath.Join(top, filepath.FromSlash(name)) }
	symlink(t, at("dep"), at("deplink"))
	repos := map[string]string{"dep": at("deplink"), "alias": at("dep"), "vendored": at("ws/third_party"), "outer": top}
	src := "load('//:own.bzl', 'own')\nload('nested/n.bzl', 'n')\nload('@vendored//:v.bzl', 'v')\nload('@dep//:d.bzl', 'd')\nload('@dep//nested:e.bzl', 'e')\ndef test_x(): pass\n"
	depSrc := "load('//:d.bzl', 'd')\nx = len([])\n"
	run := func(r *Runner, file, src string) {
		t.Helper()
		writeFile(t, file, src)
		if _, err := r.RunFile(file, []byte(src)); err != nil {
			t.Fatal(err)
		}
	}
	check := func(name string, r *Runner, want ...string) {
		t.Helper()
		var got []string
		for path := range r.CoverageReport().Files {
			rel, _ := filepath.Rel(top, path)
			got = append(got, filepath.ToSlash(rel))
		}
		if !sameSet(got, want) {
			t.Errorf("%s: coverage has %v, want %v", name, got, want)
		}
	}
	opts := labelOptions(repos)
	opts.Coverage = true
	r := New(opts)
	run(r, at("ws/t.star"), src)
	check("default", r, "ws/t.star", "ws/own.bzl", "ws/nested/n.bzl")
	// The same runner then tests the mapped repository itself.
	run(r, at("dep/t.star"), depSrc)
	check("then dep", r, "ws/t.star", "ws/own.bzl", "ws/nested/n.bzl", "dep/t.star", "dep/d.bzl")

	r = New(opts)
	run(r, at("deplink/t.star"), depSrc)
	check("own repository through a link", r, "dep/t.star", "dep/d.bzl")

	// The innermost repository decides, so selecting an outer one adds nothing.
	opts.CoverageRepos = []string{"outer"}
	r = New(opts)
	run(r, at("ws/t.star"), src)
	check("outer", r, "ws/t.star", "ws/own.bzl", "ws/nested/n.bzl")

	// Any name of the directory selects it.
	for _, name := range []string{"dep", "alias"} {
		opts.CoverageRepos = []string{name}
		r = New(opts)
		run(r, at("ws/t.star"), src)
		check(name, r, "ws/t.star", "ws/own.bzl", "ws/nested/n.bzl", "dep/d.bzl", "dep/nested/e.bzl")
	}
}

// Where the file system ignores case, another spelling of a mapped directory
// is still that directory, with its own root.
func TestDirectoryInAnotherCase(t *testing.T) {
	top := loadTree(t, map[string]string{
		"ws/MODULE.bazel": "",
		"dep/a.bzl":       "load('//:b.bzl', _x = 'x')\nload('@d//:b.bzl', _y = 'x')\nx = _x if _x == _y else None\n",
		"dep/b.bzl":       "x = 'dep'\n",
		"dep/c.bzl":       "c = len([])\n",
	})
	if _, err := os.Stat(filepath.Join(top, "DEP")); err != nil {
		t.Skip("the file system is case-sensitive")
	}
	for _, dir := range []string{"dep", "Dep"} {
		repos := map[string]string{"d": filepath.Join(top, dir)}
		for _, module := range []string{"../Dep/a.bzl", "../dep/a.bzl", "../../" + strings.ToUpper(filepath.Base(top)) + "/dep/a.bzl", "../WS/../dep/a.bzl"} {
			if err := loadIn(filepath.Join(top, "ws"), "t.star", module, "dep", repos); err != nil {
				t.Errorf("-repo d=%s, load %s: %v", dir, module, err)
			}
		}
	}
	wantLoadError(t, loadIn(filepath.Join(top, "ws"), "t.star", "../Dep/a.bzl", "", nil), "is outside")

	// The same holds for the repository of the test and that of a prelude.
	addFiles(t, top, map[string]string{
		"ws/own.star": "x = 'own'\n", "pre/WORKSPACE": "", "pre/h.star": "", "pre/p.star": "load('../PRE/h.star', _h = 'h')\nload('../WS/own.star', _x = 'x')\n",
	})
	writeFile(t, filepath.Join(top, "pre", "h.star"), "h = 1\n")
	if err := loadIn(filepath.Join(top, "ws"), "t.star", "../WS/own.star", "own", nil); err != nil {
		t.Error(err)
	}
	preOpts := labelOptions(map[string]string{"other": filepath.Join(top, "dep")})
	preOpts.Preludes = []string{filepath.Join(top, "pre", "p.star")}
	if _, err := New(preOpts).RunFile(filepath.Join(top, "ws", "t.star"), nil); err != nil {
		t.Error(err)
	}
	paths := newLoadPaths(LoadOptions{}, filepath.Join(top, "t.star"))
	before := paths.canonicalDir(filepath.Join(top, "DEP"))
	paths.know(filepath.Join(top, "dep"))
	if after := paths.canonicalDir(filepath.Join(top, "DEP")); before == after || after != filepath.Join(top, "dep") {
		t.Errorf("canonicalDir = %s, then %s", before, after)
	}

	// The test's own repository counts in coverage, however -repo spells it.
	opts := labelOptions(map[string]string{"d": filepath.Join(top, "Dep")})
	opts.Coverage = true
	r := New(opts)
	if _, err := r.RunFile(filepath.Join(top, "dep", "t.star"), []byte("load('//:c.bzl', 'c')\nload('../dep/a.bzl', 'x')\n")); err != nil {
		t.Fatal(err)
	}
	if files := r.CoverageReport().Files; files[filepath.Join(top, "Dep", "c.bzl")] == nil {
		t.Errorf("coverage files = %v", files)
	}
}

func TestOutsideErrorListsDirectoriesInOrder(t *testing.T) {
	top := loadTree(t, map[string]string{"ws/MODULE.bazel": "", "x.bzl": ""})
	repos := map[string]string{}
	want := filepath.Join(top, "ws")
	for _, name := range []string{"a", "b", "c", "d", "e", "f"} {
		repos["r"+name] = filepath.Join(top, name)
		want += ", " + filepath.Join(top, name)
	}
	wantLoadError(t, loadIn(filepath.Join(top, "ws"), "t.star", "../x.bzl", "", repos), "is outside "+want+";")
}

// A missing file below the real path of a mapped link can appear later.
func TestMayBecomeUsesRealDirectories(t *testing.T) {
	top := loadTree(t, map[string]string{"ws/MODULE.bazel": "", "dep/keep": ""})
	symlink(t, filepath.Join(top, "dep"), filepath.Join(top, "link"))
	importer := filepath.Join(top, "ws", "t.star")
	paths := newLoadPaths(LoadOptions{Markers: []string{"MODULE.bazel"}, Repos: map[string]string{"dep": filepath.Join(top, "link")}}, importer)
	for name, want := range map[string]bool{"dep/later.bzl": true, "link/later.bzl": true, "ws/later.bzl": true, "later.bzl": false} {
		if got := paths.mayBecome(importer, "../"+name, filepath.Join(top, filepath.FromSlash(name))); got != want {
			t.Errorf("mayBecome(%s) = %v", name, got)
		}
	}
}

// A second spelling is remembered, so its file is read only once more.
func TestModuleCacheRemembersSpellings(t *testing.T) {
	top := loadTree(t, map[string]string{"dir/a.bzl": "x = 1\n"})
	symlink(t, filepath.Join(top, "dir"), filepath.Join(top, "link"))
	info, err := os.Stat(filepath.Join(top, "dir", "a.bzl"))
	if err != nil {
		t.Fatal(err)
	}
	cache := newModuleCache()
	first, found := cache.find(filepath.Join(top, "dir", "a.bzl"), info)
	other := filepath.Join(top, "link", "a.bzl")
	second, foundAgain := cache.find(other, info)
	if found || !foundAgain || first != second || cache.byPath[other] != first {
		t.Errorf("found = %v, %v; same module = %v; remembered = %v", found, foundAgain, first == second, cache.byPath[other] == first)
	}
}

func TestWatcherFollowsLabelLoads(t *testing.T) {
	top := loadTree(t, map[string]string{
		"outside.bzl":     "load('never.bzl', 'x')\n",
		"never.bzl":       "",
		"ws/MODULE.bazel": "module(name = \"own\")\n",
		"ws/t_test.star":  "load('//p:a.bzl', 'x')\nload('//p:later.bzl', 'y')\nload('//:out.bzl', 'z')\nload('../never.bzl', 'n')\n",
		"ws/p/BUILD":      "",
		"ws/p/a.bzl":      "load('@dep//q:b.bzl', 'x')\n",
		"dep/q/b.bzl":     "load('//:c.bzl', 'x')\nload(':sub/d.bzl', 'x')\n",
		"dep/c.bzl":       "load('@own//:unseen.bzl', 'x')\n",
		"dep/q/sub/d.bzl": "",
		"real/moved.bzl":  "load('next.bzl', 'x')\n",
	})
	ws := filepath.Join(top, "ws")
	at := func(name string) string { return filepath.Join(top, filepath.FromSlash(name)) }
	symlink(t, at("outside.bzl"), filepath.Join(ws, "out.bzl"))
	symlink(t, filepath.Join("..", "..", "real", "moved.bzl"), at("dep/q/moved.bzl"))
	addFiles(t, top, map[string]string{"dep/q/sub/d.bzl": "load('//q:moved.bzl', 'x')\n"})

	w := newDepsWatcher(t, ws, nil)
	test := filepath.Join(ws, "t_test.star")
	if err := w.Add(test); err != nil {
		t.Fatal(err)
	}
	if got := w.AffectedTestFiles(at("ws/p/a.bzl")); len(got) != 0 {
		t.Errorf("without load options: %v", got)
	}
	w.SetLoads(LoadOptions{
		Markers:      repository.Markers("bazel"),
		PackageFiles: repository.PackageFiles("bazel"),
		RepoName:     repository.BazelName,
		Repos:        map[string]string{"dep": at("dep"), "real": at("real")},
	})
	for _, name := range []string{"ws/p/a.bzl", "ws/p/later.bzl", "dep/q/b.bzl", "dep/c.bzl", "dep/q/sub/d.bzl", "dep/q/moved.bzl", "real/next.bzl", "ws/out.bzl"} {
		if got := w.AffectedTestFiles(at(name)); !sameSet(got, []string{test}) {
			t.Errorf("AffectedTestFiles(%s) = %v", name, got)
		}
	}
	for _, name := range []string{"never.bzl", "ws/never.bzl", "ws/unseen.bzl", "dep/q/next.bzl"} {
		if got := w.AffectedTestFiles(at(name)); len(got) != 0 {
			t.Errorf("AffectedTestFiles(%s) = %v, want none", name, got)
		}
	}
	// Creating the missing file reruns the test.
	writeFile(t, at("ws/p/later.bzl"), "y = 1\n")
	w.poll()
	if ev := recvEvent(t, w); ev.File != at("ws/p/later.bzl") || !sameSet(ev.AffectedTests, []string{test}) {
		t.Errorf("event = %+v", ev)
	}
}

func TestWatcherFollowsLoadsOfPreludesAndCycles(t *testing.T) {
	root := loadTree(t, map[string]string{
		"MODULE.bazel": "", "t_test.star": "x = 1\n",
		"p/prelude.star": "load('//:a.star', 'x')\n", "conftest.star": "load('//:c.star', 'x')\n",
		"a.star": "load('//:b.star', 'x')\n", "b.star": "load(':a.star', 'x')\n", "c.star": "",
	})
	w := newDepsWatcher(t, root, nil)
	w.SetLoads(LoadOptions{
		Markers:      repository.Markers("bazel"),
		PackageFiles: repository.PackageFiles("bazel"),
	})
	if err := w.SetPreludes([]string{filepath.Join(root, "p", "prelude.star")}); err != nil {
		t.Fatal(err)
	}
	test := filepath.Join(root, "t_test.star")
	if err := w.Add(test); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.star", "b.star", "c.star"} {
		if got := w.AffectedTestFiles(filepath.Join(root, name)); !sameSet(got, []string{test}) {
			t.Errorf("AffectedTestFiles(%s) = %v", name, got)
		}
	}
}

// Below a symlinked directory the watcher keeps the spelling of the test file,
// which events and other watched files use.
func TestWatcherKeepsSpellingBelowSymlink(t *testing.T) {
	top := loadTree(t, map[string]string{
		"real/MODULE.bazel": "", "real/a.star": "load('//:b.star', 'x')\n", "real/b.star": "x = 1\n",
		"real/t_test.star": "load('a.star', 'x')\n",
	})
	link := filepath.Join(top, "link")
	symlink(t, filepath.Join(top, "real"), link)
	w := newDepsWatcher(t, link, nil)
	w.SetLoads(LoadOptions{
		Markers:      repository.Markers("bazel"),
		PackageFiles: repository.PackageFiles("bazel"),
	})
	test := filepath.Join(link, "t_test.star")
	if err := w.Add(test); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.star", "b.star"} {
		if got := w.AffectedTestFiles(filepath.Join(link, name)); !sameSet(got, []string{test}) {
			t.Errorf("AffectedTestFiles(%s) = %v", name, got)
		}
	}
}
