package skycheck

import (
	"slices"
	"testing"
)

// skytest binds assert, struct and json in the files it runs (#394). Files
// it does not run by default keep the plain Starlark names.
func TestRun_SkytestFiles(t *testing.T) {
	const src = "def test_a():\n    assert.eq(json.encode(struct(a = 1)), \"{}\")\n"
	files := map[string]string{
		"o_test.star":       src,
		"sub/test_o.star":   src,
		"conftest.star":     src,
		"typo_test.star":    "def test_a():\n    asert.eq(1, 1)\n",
		"lib.star":          "def f():\n    assert.eq(1, 1)\n",
		"defs_test.bzl":     "def f():\n    assert.eq(1, 1)\n",
		"o_test.star.BUILD": "x = assert\n",
	}
	code, got := runJSON(t, files)
	want := []string{
		"defs_test.bzl:2:rejected-syntax",
		"defs_test.bzl:2:unknown-name",
		"lib.star:2:undefined",
		"o_test.star.BUILD:1:rejected-syntax",
		"o_test.star.BUILD:1:undefined",
		"typo_test.star:2:undefined",
	}
	if code != exitError || !slices.Equal(findingStrings(got), want) {
		t.Errorf("exit code %d, diagnostics %v; want 1 and %v", code, findingStrings(got), want)
	}
}

// assert is an ordinary name in go.starlark.net, not a reserved word, so a
// helper file that a test loads can be checked with --predeclared=assert.
func TestRun_PredeclaredFlagAcceptsAssert(t *testing.T) {
	code, got := runJSON(t, map[string]string{"helpers.star": "def f():\n    assert.eq(1, 1)\n"}, "--predeclared=assert")
	if code != exitOK || len(got) != 0 {
		t.Errorf("exit code %d, diagnostics %v; want 0 and none", code, findingStrings(got))
	}
}

// sky's own config files see the names that sky binds when it runs them.
func TestRun_ConfigFiles(t *testing.T) {
	const src = "def configure():\n    ci = getenv(\"CI\", \"\") != \"\"\n    x = struct(t = duration(\"5s\"), os = host_os, arch = host_arch)\n    return {\"test\": x if ci else {}}\n"
	const other = "def configure():\n    return getenv(\"CI\")\n"
	code, got := runJSON(t, map[string]string{
		"config.sky":     src,
		"sub/sky.star":   src,
		"typo/sky.star":  "def configure():\n    return getenvv(\"CI\")\n",
		"my.config.sky":  other,
		"other/sky.bzl":  other,
		"other/lib.star": other,
	})
	want := []string{"my.config.sky:2:undefined", "other/lib.star:2:undefined", "other/sky.bzl:2:unknown-name", "typo/sky.star:2:undefined"}
	if code != exitError || !slices.Equal(findingStrings(got), want) {
		t.Errorf("exit code %d, diagnostics %v; want 1 and %v", code, findingStrings(got), want)
	}
}
