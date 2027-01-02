package skytest

import (
	"path/filepath"
	"strings"
	"testing"
)

// string.elems is a list in Bazel, and a value of its own in the Starlark spec. The
// nearest marker file decides.
func TestStringElemsFollowTheHost(t *testing.T) {
	const (
		list   = "list"
		opaque = "string.elems"
	)
	for name, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"Bazel":                {map[string]string{"MODULE.bazel": ""}, list},
		"Bazel with WORKSPACE": {map[string]string{"WORKSPACE": ""}, list},
		"Buck2":                {map[string]string{".buckconfig": ""}, opaque},
		"no host":              {nil, opaque},
		"both hosts":           {map[string]string{"MODULE.bazel": "", ".buckconfig": ""}, opaque},
		"Bazel inside Buck2":   {map[string]string{".buckconfig": "", "pkg/MODULE.bazel": ""}, list},
		"Buck2 inside Bazel":   {map[string]string{"MODULE.bazel": "", "pkg/.buckconfig": ""}, opaque},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{
				"pkg/lib.bzl": "kind = type(\"ab\".elems())\ndef kind_now():\n    return type(\"ab\".elems())\n",
				"pkg/x_test.star": strings.ReplaceAll(`load("lib.bzl", "kind", "kind_now")
top = type("ab".elems())
def test_kind():
    assert.eq([top, kind, kind_now(), type("ab".elems())], ["KIND"] * 4)
`, "KIND", tc.want),
			}
			for file, src := range tc.files {
				files[file] = src
			}
			dir := writeTree(t, files)
			t.Chdir(dir)
			mustPassSkytest(t, filepath.Join("pkg", "x_test.star"))
		})
	}
}

// Each of these runs on a thread of its own.
func TestBazelElemsCanBeSlicedEverywhere(t *testing.T) {
	const slice = "\"abc\".elems()[:2]"
	dir := writeTree(t, map[string]string{
		"MODULE.bazel":  "",
		"stubs.star":    "stubbed = " + slice + "\n",
		"prelude.star":  "prepared = " + slice + "\n",
		"conftest.star": "conf = " + slice + "\ndef fixture_early():\n    return conf + " + slice + "\n",
		"inner.bzl":     "inner = " + slice + "\n",
		"lib.bzl":       "load(\"//:inner.bzl\", _inner = \"inner\")\nouter = _inner + " + slice + "\ndef first(s):\n    return s.elems()[:1]\n",
		"x_test.star": `load("//:lib.bzl", "first", "outer")
def setup():
    first("s")
def teardown():
    first("t")
def test_slices(early):
    ab = ["a", "b"]
    assert.eq([stubbed, prepared, early, outer, first("xy")], [ab, ab, ab + ab, ab + ab, ["x"]])
`,
	})
	mustPassSkytest(t, "-stubs", filepath.Join(dir, "stubs.star"), "-prelude", filepath.Join(dir, "prelude.star"), dir)
}
