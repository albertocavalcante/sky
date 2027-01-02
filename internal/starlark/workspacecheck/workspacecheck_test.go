package workspacecheck

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/checker"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
}

func checkOne(t *testing.T, c *Checker, root, rel string) []checker.Diagnostic {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	src, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return c.CheckFile(p, src)
}

func codesOf(diags []checker.Diagnostic) []string {
	out := make([]string, len(diags))
	for i, d := range diags {
		out[i] = d.Code
	}
	return out
}

func TestC6a_LoadPrivateSymbol(t *testing.T) {
	t.Run("direct and aliased private symbols flagged", func(t *testing.T) {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{
			"MODULE.bazel":    `module(name = "demo")`,
			"BUILD.bazel":     "",
			"lib.bzl":         "_secret = 1\nPUBLIC = 2\n",
			"pkg/BUILD.bazel": "load(\"//:lib.bzl\", \"_secret\", pub = \"_other\", ok = \"PUBLIC\")\n",
		})
		c := New(Options{})
		diags := checkOne(t, c, root, "pkg/BUILD.bazel")
		if got := codesOf(diags); !slices.Equal(got, []string{CodeLoadPrivateSymbol, CodeLoadPrivateSymbol}) {
			t.Fatalf("codes = %v, want two %s (diags: %+v)", got, CodeLoadPrivateSymbol, diags)
		}
		if !strings.Contains(diags[0].Message, "_secret") || !strings.Contains(diags[1].Message, "_other") {
			t.Errorf("unexpected messages: %+v", diags)
		}
	})

	t.Run("private local alias of public symbol is allowed", func(t *testing.T) {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{
			"MODULE.bazel": `module(name = "demo")`,
			"BUILD.bazel":  "",
			"lib.bzl":      "PUBLIC = 1\n",
			"user.bzl":     "load(\":lib.bzl\", _pub = \"PUBLIC\")\nX = _pub\n",
		})
		c := New(Options{})
		if diags := checkOne(t, c, root, "user.bzl"); len(diags) != 0 {
			t.Fatalf("expected no diagnostics, got %+v", diags)
		}
	})

	t.Run("flagged even without repo root or for external repo", func(t *testing.T) {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{
			"standalone.bzl": "load(\"@ext//:defs.bzl\", \"_internal\")\n",
		})
		c := New(Options{})
		diags := checkOne(t, c, root, "standalone.bzl")
		if got := codesOf(diags); !slices.Equal(got, []string{CodeLoadPrivateSymbol}) {
			t.Fatalf("codes = %v, want [%s]", got, CodeLoadPrivateSymbol)
		}
	})

	t.Run("skipped in MODULE.bazel and non-Bazel files", func(t *testing.T) {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{
			"MODULE.bazel": "load(\":a.bzl\", \"_priv\")\n",
			"lib.star":     "load(\":a.bzl\", \"_priv\")\n",
			"BUCK":         "load(\":a.bzl\", \"_priv\")\n",
		})
		c := New(Options{})
		for _, f := range []string{"MODULE.bazel", "lib.star", "BUCK"} {
			if diags := checkOne(t, c, root, f); len(diags) != 0 {
				t.Errorf("%s: expected no diagnostics, got %+v", f, diags)
			}
		}
	})
}

func TestC5_LoadUnresolvedTarget(t *testing.T) {
	t.Run("missing target file", func(t *testing.T) {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{
			"MODULE.bazel":    `module(name = "demo")`,
			"BUILD.bazel":     "",
			"pkg/BUILD.bazel": "load(\"//:nope.bzl\", \"X\")\nload(\":missing.bzl\", \"Y\")\nload(\"@//pkg:missing2.bzl\", \"Z\")\n",
		})
		c := New(Options{})
		diags := checkOne(t, c, root, "pkg/BUILD.bazel")
		want := []string{CodeLoadUnresolvedTarget, CodeLoadUnresolvedTarget, CodeLoadUnresolvedTarget}
		if got := codesOf(diags); !slices.Equal(got, want) {
			t.Fatalf("codes = %v, want %v (diags: %+v)", got, want, diags)
		}
	})

	t.Run("self repo name resolves intra-repo", func(t *testing.T) {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{
			"MODULE.bazel":    `module(name = "demo", repo_name = "my_demo")`,
			"BUILD.bazel":     "",
			"ok.bzl":          "X = 1\n",
			"pkg/BUILD.bazel": "load(\"@my_demo//:ok.bzl\", \"X\")\nload(\"@my_demo//:missing.bzl\", \"Y\")\nload(\"@demo//:missing2.bzl\", \"Z\")\n",
		})
		c := New(Options{})
		diags := checkOne(t, c, root, "pkg/BUILD.bazel")
		want := []string{CodeLoadUnresolvedTarget, CodeLoadUnresolvedTarget}
		if got := codesOf(diags); !slices.Equal(got, want) {
			t.Fatalf("codes = %v, want %v (diags: %+v)", got, want, diags)
		}
	})

	t.Run("target package lacks BUILD file", func(t *testing.T) {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{
			"MODULE.bazel":    `module(name = "demo")`,
			"nopkg/lib.bzl":   "X = 1\n",
			"pkg/BUILD.bazel": "load(\"//nopkg:lib.bzl\", \"X\")\n",
		})
		c := New(Options{})
		diags := checkOne(t, c, root, "pkg/BUILD.bazel")
		if got := codesOf(diags); !slices.Equal(got, []string{CodeLoadUnresolvedTarget}) {
			t.Fatalf("codes = %v, want [%s] (diags: %+v)", got, CodeLoadUnresolvedTarget, diags)
		}
		if !strings.Contains(diags[0].Message, "BUILD") {
			t.Errorf("expected missing BUILD message, got %q", diags[0].Message)
		}
	})

	t.Run("crosses nested subpackage boundary", func(t *testing.T) {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{
			"MODULE.bazel":    `module(name = "demo")`,
			"a/BUILD.bazel":   "",
			"a/b/BUILD.bazel": "",
			"a/b/c.bzl":       "X = 1\n",
			"pkg/BUILD.bazel": "load(\"//a:b/c.bzl\", \"X\")\n",
		})
		c := New(Options{})
		diags := checkOne(t, c, root, "pkg/BUILD.bazel")
		if got := codesOf(diags); !slices.Equal(got, []string{CodeLoadUnresolvedTarget}) {
			t.Fatalf("codes = %v, want [%s] (diags: %+v)", got, CodeLoadUnresolvedTarget, diags)
		}
		if !strings.Contains(diags[0].Message, "//a/b:c.bzl") {
			t.Errorf("expected suggested label //a/b:c.bzl, got %q", diags[0].Message)
		}
	})

	t.Run("subdirectory without BUILD is allowed inside parent package", func(t *testing.T) {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{
			"MODULE.bazel":    `module(name = "demo")`,
			"a/BUILD.bazel":   "",
			"a/sub/c.bzl":     "X = 1\n",
			"pkg/BUILD.bazel": "load(\"//a:sub/c.bzl\", \"X\")\n",
		})
		c := New(Options{})
		if diags := checkOne(t, c, root, "pkg/BUILD.bazel"); len(diags) != 0 {
			t.Fatalf("expected no diagnostics, got %+v", diags)
		}
	})

	t.Run("FP guardrails: external repos, no repo root, .bazelignore, overlay BUILD, nested workspace", func(t *testing.T) {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{
			"MODULE.bazel":              `module(name = "outer")`,
			".bazelignore":              "# comment\nignored_dir\n",
			"BUILD.bazel":               "load(\"@rules_go//go:def.bzl\", \"go_library\")\nload(\"//ignored_dir:missing.bzl\", \"X\")\n",
			"ignored_dir/BUILD.bazel":   "load(\"//:does_not_exist.bzl\", \"X\")\n",
			"third_party/zlib.BUILD":    "load(\"//:external_only.bzl\", \"X\")\n",
			"subws/MODULE.bazel":        `module(name = "inner")`,
			"subws/BUILD.bazel":         "",
			"subws/defs.bzl":            "OK = 1\n",
			"subws/app/BUILD.bazel":     "load(\"//:defs.bzl\", \"OK\")\n",
			"subws/app/bad/BUILD.bazel": "load(\"//:nope.bzl\", \"NO\")\n",
		})
		c := New(Options{})
		for _, clean := range []string{"BUILD.bazel", "ignored_dir/BUILD.bazel", "third_party/zlib.BUILD", "subws/app/BUILD.bazel"} {
			if diags := checkOne(t, c, root, clean); len(diags) != 0 {
				t.Errorf("%s: expected 0 diagnostics, got %+v", clean, diags)
			}
		}
		// Nested workspace still catches unresolved loads relative to its own root.
		if diags := checkOne(t, c, root, "subws/app/bad/BUILD.bazel"); !slices.Equal(codesOf(diags), []string{CodeLoadUnresolvedTarget}) {
			t.Errorf("subws/app/bad/BUILD.bazel: got %+v, want [%s]", diags, CodeLoadUnresolvedTarget)
		}

		// No repo root -> skip C5.
		noRoot := t.TempDir()
		writeFiles(t, noRoot, map[string]string{
			"BUILD.bazel": "load(\"//:missing.bzl\", \"X\")\n",
		})
		if diags := checkOne(t, c, noRoot, "BUILD.bazel"); len(diags) != 0 {
			t.Errorf("no repo root: expected 0 diagnostics, got %+v", diags)
		}
	})
}

func TestC6_LoadMissingSymbolAndReexportSemantics(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"MODULE.bazel": `module(name = "demo")`,
		"BUILD.bazel":  "",
		"a.bzl": `def helper(x: int) -> int:
    return x

VALUE = 1
A, B = 2, 3
[C, D] = [4, 5]
_PRIVATE = 9
`,
		// Plain load and aliased load do NOT re-export in Bazel 9.4.0.
		"b_plain.bzl":    "load(\":a.bzl\", \"VALUE\")\n",
		"b_alias.bzl":    "load(\":a.bzl\", VALUE = \"VALUE\", RENAMED = \"VALUE\")\n",
		"b_reassign.bzl": "load(\":a.bzl\", _VALUE = \"VALUE\")\nVALUE = _VALUE\n",
		"broken.bzl":     "def broken(\n",
		"user_ok.bzl": `load(":a.bzl", "helper", "VALUE", "A", "B", "C", "D")
load(":b_reassign.bzl", "VALUE")
load(":broken.bzl", "anything")
`,
		"user_bad.bzl": `load(":a.bzl", "helpr")
load(":b_plain.bzl", "VALUE")
load(":b_alias.bzl", "VALUE", "RENAMED")
`,
	})

	c := New(Options{})
	if diags := checkOne(t, c, root, "user_ok.bzl"); len(diags) != 0 {
		t.Fatalf("user_ok.bzl: expected 0 diagnostics, got %+v", diags)
	}

	diags := checkOne(t, c, root, "user_bad.bzl")
	want := []string{
		CodeLoadMissingSymbol,
		CodeLoadMissingSymbol,
		CodeLoadMissingSymbol,
		CodeLoadMissingSymbol,
	}
	if got := codesOf(diags); !slices.Equal(got, want) {
		t.Fatalf("user_bad.bzl: codes = %v, want %v\ndiags = %+v", got, want, diags)
	}
	if !strings.Contains(diags[0].Message, `did you mean "helper"?`) {
		t.Errorf("expected suggestion for helpr, got %q", diags[0].Message)
	}
}

func TestC6b_BzlLoadVisibilityViolation(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"MODULE.bazel":          `module(name = "demo")`,
		"BUILD.bazel":           "load(\"//pkg:root_only.bzl\", \"X\")\nload(\"//pkg:other_only.bzl\", \"X\")\n",
		"pkg/BUILD.bazel":       "load(\":priv.bzl\", \"X\")\nload(\":other_only.bzl\", \"X\")\nload(\":empty_vis.bzl\", \"X\")\n",
		"pkg/priv.bzl":          "visibility(\"private\")\nX = 1\n",
		"pkg/pub.bzl":           "visibility(\"public\")\nX = 1\n",
		"pkg/root_only.bzl":     "visibility([\"//\"])\nX = 1\n",
		"pkg/other_only.bzl":    "visibility([\"//other\"])\nX = 1\n",
		"pkg/other_tree.bzl":    "visibility([\"//other/...\"])\nX = 1\n",
		"pkg/empty_vis.bzl":     "visibility([])\nX = 1\n",
		"pkg/dynamic_vis.bzl":   "VIS = [\"//other\"]\nvisibility(VIS)\nX = 1\n",
		"pkg/self_repo_vis.bzl": "visibility([\"@demo//other\"])\nX = 1\n",
		// Subpackage of pkg is NOT allowed by visibility("private") (verified in Bazel 9.4.0).
		"pkg/sub/BUILD.bazel": "load(\"//pkg:priv.bzl\", \"X\")\nload(\"//pkg:pub.bzl\", \"X\")\nload(\"//pkg:dynamic_vis.bzl\", \"X\")\n",
		// Exact //other matches other, NOT other/sub.
		"other/BUILD.bazel":     "load(\"//pkg:other_only.bzl\", \"X\")\nload(\"//pkg:other_tree.bzl\", \"X\")\nload(\"//pkg:self_repo_vis.bzl\", \"X\")\n",
		"other/sub/BUILD.bazel": "load(\"//pkg:other_only.bzl\", \"X\")\nload(\"//pkg:other_tree.bzl\", \"X\")\nload(\"//pkg:empty_vis.bzl\", \"X\")\n",
	})

	c := New(Options{})

	// Same package always allowed, even for private/empty/other_only.
	if diags := checkOne(t, c, root, "pkg/BUILD.bazel"); len(diags) != 0 {
		t.Errorf("pkg/BUILD.bazel: expected 0 diagnostics, got %+v", diags)
	}
	// Exact //other, //other/..., and @demo//other allowed from //other.
	if diags := checkOne(t, c, root, "other/BUILD.bazel"); len(diags) != 0 {
		t.Errorf("other/BUILD.bazel: expected 0 diagnostics, got %+v", diags)
	}

	// Root BUILD: // allowed for root_only, NOT allowed for other_only.
	if diags := checkOne(t, c, root, "BUILD.bazel"); !slices.Equal(codesOf(diags), []string{CodeBzlLoadVisibilityViolation}) {
		t.Errorf("BUILD.bazel: got %+v, want single %s", diags, CodeBzlLoadVisibilityViolation)
	}

	// pkg/sub: priv.bzl denied, pub.bzl allowed, dynamic_vis.bzl skipped.
	if diags := checkOne(t, c, root, "pkg/sub/BUILD.bazel"); !slices.Equal(codesOf(diags), []string{CodeBzlLoadVisibilityViolation}) {
		t.Errorf("pkg/sub/BUILD.bazel: got %+v, want single %s", diags, CodeBzlLoadVisibilityViolation)
	}

	// other/sub: other_only denied, other_tree allowed, empty_vis denied.
	want := []string{CodeBzlLoadVisibilityViolation, CodeBzlLoadVisibilityViolation}
	if diags := checkOne(t, c, root, "other/sub/BUILD.bazel"); !slices.Equal(codesOf(diags), want) {
		t.Errorf("other/sub/BUILD.bazel: got %+v, want %v", diags, want)
	}
}

func TestC7_LoadCycle(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"MODULE.bazel": `module(name = "demo")`,
		"BUILD.bazel":  "load(\":a.bzl\", \"A\")\n",
		"self.bzl":     "load(\":self.bzl\", \"S\")\nS = 1\n",
		"a.bzl":        "load(\":b.bzl\", \"B\")\nA = B\n",
		"b.bzl":        "load(\":c.bzl\", \"C\")\nB = C\n",
		"c.bzl":        "load(\":a.bzl\", \"A\")\nC = A\n",
		// Leaf file loads into a cycle, but is not itself part of the cycle.
		"entry.bzl": "load(\":a.bzl\", \"A\")\nE = A\n",
		// Acyclic DAG (diamond) must NOT report a cycle.
		"d_top.bzl":   "load(\":d_left.bzl\", \"L\")\nload(\":d_right.bzl\", \"R\")\nT = L + R\n",
		"d_left.bzl":  "load(\":d_base.bzl\", \"X\")\nL = X\n",
		"d_right.bzl": "load(\":d_base.bzl\", \"X\")\nR = X\n",
		"d_base.bzl":  "X = 1\n",
	})

	c := New(Options{})

	for _, cyclic := range []string{"self.bzl", "a.bzl", "b.bzl", "c.bzl"} {
		diags := checkOne(t, c, root, cyclic)
		if got := codesOf(diags); !slices.Equal(got, []string{CodeLoadCycle}) {
			t.Errorf("%s: codes = %v, want [%s] (diags: %+v)", cyclic, got, CodeLoadCycle, diags)
		}
	}

	// BUILD, non-cyclic entry, and diamond DAG must not report load-cycle.
	for _, clean := range []string{"BUILD.bazel", "entry.bzl", "d_top.bzl", "d_left.bzl", "d_right.bzl", "d_base.bzl"} {
		if diags := checkOne(t, c, root, clean); len(diags) != 0 {
			t.Errorf("%s: expected 0 diagnostics, got %+v", clean, diags)
		}
	}
}

func TestC3_BzlmodRepoNameMismatch(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"MODULE.bazel": `module(name = "demo")

bazel_dep(name = "rules_foo", version = "1.0.0", repo_name = "my_foo")
bazel_dep(name = "rules_bar", version = "1.0.0", repo_name = "my_bar")

# rules_bar is also explicitly bound via use_repo, so @rules_bar is valid!
ext = use_extension("@my_foo//:ext.bzl", "ext")
use_repo(ext, "rules_bar")

include("//:extra.MODULE.bazel")
`,
		"extra.MODULE.bazel": `bazel_dep(name = "rules_inc", version = "1.0.0", repo_name = "my_inc")
`,
		"BUILD.bazel": `load("@rules_foo//:defs.bzl", "a")
load("@my_foo//:defs.bzl", "b")
load("@rules_bar//:defs.bzl", "c")
load("@@rules_foo//:defs.bzl", "d")
load("@rules_inc//:defs.bzl", "e")
`,
	})

	c := New(Options{})
	diags := checkOne(t, c, root, "BUILD.bazel")
	want := []string{CodeBzlmodRepoNameMismatch, CodeBzlmodRepoNameMismatch}
	if got := codesOf(diags); !slices.Equal(got, want) {
		t.Fatalf("codes = %v, want %v (diags: %+v)", got, want, diags)
	}
	if !strings.Contains(diags[0].Message, "@my_foo//...") {
		t.Errorf("expected @my_foo suggestion, got %q", diags[0].Message)
	}
	if !strings.Contains(diags[1].Message, "@my_inc//...") {
		t.Errorf("expected @my_inc suggestion, got %q", diags[1].Message)
	}
}

// "@name.bzl" is short for "@name.bzl//:name.bzl", so C1 and C3 apply to it.
func TestBzlmodRulesRepositoryShorthand(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"MODULE.bazel": `module(name = "demo")

bazel_dep(name = "toml.bzl", version = "1.0.0", dev_dependency = True)
bazel_dep(name = "r.bzl", version = "1.0.0", repo_name = "renamed")
bazel_dep(name = "ok.bzl", version = "1.0.0")
`,
		"BUILD.bazel": "",
		"a.bzl": `load("@toml.bzl", "a")
load("@r.bzl", "b")
load("@ok.bzl", "c")
`,
	})

	diags := checkOne(t, New(Options{}), root, "a.bzl")
	want := []string{CodeBzlmodDevDepLeak, CodeBzlmodRepoNameMismatch}
	if got := codesOf(diags); !slices.Equal(got, want) {
		t.Fatalf("codes = %v, want %v (diags: %+v)", got, want, diags)
	}
}

func TestC1_BzlmodDevDepLeak(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"MODULE.bazel": `module(name = "my_rules")

bazel_dep(name = "dev_only_dep", version = "1.0.0", dev_dependency = True)
bazel_dep(name = "dual_dep", version = "1.0.0", dev_dependency = True)
bazel_dep(name = "dual_dep", version = "1.0.0")

dev_ext = use_extension("@dual_dep//:ext.bzl", "ext", dev_dependency = True)
use_repo(dev_ext, "dev_ext_repo", dev_alias = "orig_ext_repo")

prod_ext = use_extension("@dual_dep//:ext.bzl", "ext")
use_repo(prod_ext, "prod_and_dev_repo")

dev_ext2 = use_extension("@dual_dep//:ext.bzl", "ext2", dev_dependency = True)
use_repo(dev_ext2, "prod_and_dev_repo")

http_archive = use_repo_rule("@bazel_tools//tools/build_defs/repo:http.bzl", "http_archive")
http_archive(name = "dev_http", dev_dependency = True, urls = ["https://example.com/a.tar.gz"])
`,
		// Non-dev .bzl/.scl files in a named module: MUST flag dev-only repos,
		// must NOT flag dual/prod repos.
		"pkg/defs.bzl": `load("@dev_only_dep//:defs.bzl", "a")
load("@dev_ext_repo//:defs.bzl", "b")
load("@dev_alias//:defs.bzl", "c")
load("@dev_http//:defs.bzl", "d")
load("@dual_dep//:defs.bzl", "e")
load("@prod_and_dev_repo//:defs.bzl", "f")
`,
		"pkg/cfg.scl": "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",

		// BUILD / BUILD.bazel files routinely load dev tools in Bzlmod: MUST NOT flag.
		"BUILD.bazel":     "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"pkg/BUILD.bazel": "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"pkg/BUILD":       "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",

		// Excluded paths and filenames (strict FP guardrails): MUST NOT flag!
		"tests/lib.bzl":               "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"test/lib.bzl":                "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"testing/lib.bzl":             "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"integration_test/lib.bzl":    "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"integration_tests/lib.bzl":   "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"javatests/lib.bzl":           "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"examples/demo/lib.bzl":       "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"example/lib.bzl":             "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"e2e/smoke/lib.bzl":           "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"benchmarks/lib.bzl":          "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"benchmarking/lib.bzl":        "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"docs/lib.bzl":                "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"doc/lib.bzl":                 "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"docgen/lib.bzl":              "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"tools/lint/lib.bzl":          "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"hack/lib.bzl":                "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"scripts/lib.bzl":             "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"dev/lib.bzl":                 "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"hooks/lib.bzl":               "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"ci/lib.bzl":                  "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"pkg/testdata/lib.bzl":        "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"third_party/foo/lib.bzl":     "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"pkg/foo_test.bzl":            "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"pkg/foo_test.scl":            "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"pkg/foo_tests.bzl":           "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"pkg/foo_test_suite.bzl":      "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"pkg/foo_dev.bzl":             "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"pkg/foo_dev_deps.bzl":        "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"pkg/foo_dev_setup.bzl":       "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"pkg/internal_dev_deps.bzl":   "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"pkg/non_module_dev_deps.bzl": "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"pkg/deps.bzl":                "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"pkg/repositories.bzl":        "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"pkg/repositories_extra.bzl":  "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"pkg/stardoc_helpers.bzl":     "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"pkg/docgen_rules.bzl":        "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
		"WORKSPACE.bazel":             "load(\"@dev_only_dep//:defs.bzl\", \"a\")\n",
	})

	c := New(Options{})

	diags := checkOne(t, c, root, "pkg/defs.bzl")
	want := []string{CodeBzlmodDevDepLeak, CodeBzlmodDevDepLeak, CodeBzlmodDevDepLeak, CodeBzlmodDevDepLeak}
	if got := codesOf(diags); !slices.Equal(got, want) {
		t.Fatalf("pkg/defs.bzl: codes = %v, want %v (diags: %+v)", got, want, diags)
	}
	for _, d := range diags {
		if d.Severity != checker.SeverityWarning {
			t.Errorf("expected warning severity for C1, got %v", d.Severity)
		}
	}

	if got := codesOf(checkOne(t, c, root, "pkg/cfg.scl")); !slices.Equal(got, []string{CodeBzlmodDevDepLeak}) {
		t.Errorf("pkg/cfg.scl: codes = %v, want [%s]", got, CodeBzlmodDevDepLeak)
	}

	excluded := []string{
		"BUILD.bazel",
		"pkg/BUILD.bazel",
		"pkg/BUILD",
		"tests/lib.bzl",
		"test/lib.bzl",
		"testing/lib.bzl",
		"integration_test/lib.bzl",
		"integration_tests/lib.bzl",
		"javatests/lib.bzl",
		"examples/demo/lib.bzl",
		"example/lib.bzl",
		"e2e/smoke/lib.bzl",
		"benchmarks/lib.bzl",
		"benchmarking/lib.bzl",
		"docs/lib.bzl",
		"doc/lib.bzl",
		"docgen/lib.bzl",
		"tools/lint/lib.bzl",
		"hack/lib.bzl",
		"scripts/lib.bzl",
		"dev/lib.bzl",
		"hooks/lib.bzl",
		"ci/lib.bzl",
		"pkg/testdata/lib.bzl",
		"third_party/foo/lib.bzl",
		"pkg/foo_test.bzl",
		"pkg/foo_test.scl",
		"pkg/foo_tests.bzl",
		"pkg/foo_test_suite.bzl",
		"pkg/foo_dev.bzl",
		"pkg/foo_dev_deps.bzl",
		"pkg/foo_dev_setup.bzl",
		"pkg/internal_dev_deps.bzl",
		"pkg/non_module_dev_deps.bzl",
		"pkg/deps.bzl",
		"pkg/repositories.bzl",
		"pkg/repositories_extra.bzl",
		"pkg/stardoc_helpers.bzl",
		"pkg/docgen_rules.bzl",
		"WORKSPACE.bazel",
	}
	for _, rel := range excluded {
		if diags := checkOne(t, c, root, rel); len(diags) != 0 {
			t.Errorf("%s (excluded from C1): expected 0 diagnostics, got %+v", rel, diags)
		}
	}

	t.Run("nested sub-workspace inside e2e or examples is excluded", func(t *testing.T) {
		outer := t.TempDir()
		writeFiles(t, outer, map[string]string{
			"MODULE.bazel": `module(name = "outer_rules")`,
			"e2e/smoke/MODULE.bazel": `module(name = "smoke_e2e")
bazel_dep(name = "dev_only_dep", version = "1.0.0", dev_dependency = True)
`,
			"e2e/smoke/defs.bzl": `load("@dev_only_dep//:defs.bzl", "a")`,
			"examples/app/MODULE.bazel": `module(name = "example_app")
bazel_dep(name = "dev_only_dep", version = "1.0.0", dev_dependency = True)
`,
			"examples/app/defs.bzl": `load("@dev_only_dep//:defs.bzl", "a")`,
			"submod/MODULE.bazel": `module(name = "published_submod")
bazel_dep(name = "dev_only_dep", version = "1.0.0", dev_dependency = True)
`,
			"submod/defs.bzl": `load("@dev_only_dep//:defs.bzl", "a")`,
		})

		checker := New(Options{})
		for _, skipped := range []string{"e2e/smoke/defs.bzl", "examples/app/defs.bzl"} {
			if diags := checkOne(t, checker, outer, skipped); len(diags) != 0 {
				t.Errorf("%s: expected 0 diagnostics in excluded nested sub-workspace, got %+v", skipped, diags)
			}
		}
		if got := codesOf(checkOne(t, checker, outer, "submod/defs.bzl")); !slices.Equal(got, []string{CodeBzlmodDevDepLeak}) {
			t.Errorf("submod/defs.bzl: codes = %v, want [%s]", got, CodeBzlmodDevDepLeak)
		}
	})

	t.Run("unnamed module without module(name = ...) is excluded", func(t *testing.T) {
		unnamed := t.TempDir()
		writeFiles(t, unnamed, map[string]string{
			"MODULE.bazel": `bazel_dep(name = "dev_only_dep", version = "1.0.0", dev_dependency = True)
`,
			"defs.bzl": `load("@dev_only_dep//:defs.bzl", "a")`,
		})
		checker := New(Options{})
		if diags := checkOne(t, checker, unnamed, "defs.bzl"); len(diags) != 0 {
			t.Errorf("unnamed module defs.bzl: expected 0 diagnostics, got %+v", diags)
		}
	})
}

func TestOverlayAndConcurrencyAndBOM(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"MODULE.bazel": `module(name = "demo")`,
		"BUILD.bazel":  "",
		"lib.bzl":      "OLD = 1\n",
	})

	libPath := filepath.Join(root, "lib.bzl")
	overlay := map[string][]byte{
		libPath: []byte("NEW = 1\n"),
	}
	var mu sync.RWMutex
	c := New(Options{
		ReadFile: func(path string) ([]byte, error) {
			mu.RLock()
			if data, ok := overlay[filepath.Clean(path)]; ok {
				mu.RUnlock()
				return data, nil
			}
			mu.RUnlock()
			return os.ReadFile(path)
		},
		FileExists: func(path string) bool {
			mu.RLock()
			_, ok := overlay[filepath.Clean(path)]
			mu.RUnlock()
			if ok {
				return true
			}
			info, err := os.Stat(path)
			return err == nil && info.Mode().IsRegular()
		},
	})

	// Relative filename with BOM is preserved and column is adjusted.
	t.Chdir(root)
	bomSrc := []byte("\ufeffload(\":lib.bzl\", \"OLD\")\n")
	diags := c.CheckFile("BUILD.bazel", bomSrc)
	if len(diags) != 1 || diags[0].Code != CodeLoadMissingSymbol {
		t.Fatalf("got %+v, want single %s", diags, CodeLoadMissingSymbol)
	}
	if diags[0].Pos.Filename() != "BUILD.bazel" {
		t.Errorf("filename = %q, want BUILD.bazel", diags[0].Pos.Filename())
	}
	if diags[0].Pos.Col != 20 { // "OLD" starts at col 19; BOM shifts col 19 -> 20
		t.Errorf("col = %d, want 20", diags[0].Pos.Col)
	}

	// After updating overlay and invalidating, NEW is missing and OLD is present.
	mu.Lock()
	overlay[libPath] = []byte("OLD = 1\n")
	mu.Unlock()
	c.Invalidate(libPath)

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := c.CheckFile("BUILD.bazel", bomSrc); len(got) != 0 {
				t.Errorf("concurrent check expected 0 diagnostics, got %+v", got)
			}
		}()
	}
	wg.Wait()
}

func TestBzlmodRepoNameMismatch_SkipsWorkspace(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"MODULE.bazel": `module(name = "rules_go", version = "0.66.0")
bazel_dep(name = "bazel_features", version = "1.0.0", repo_name = "io_bazel_rules_go_bazel_features")
`,
		"WORKSPACE": `load("@bazel_features//:deps.bzl", "bazel_features_deps")
`,
		"BUILD.bazel": `load("@bazel_features//:deps.bzl", "bazel_features_deps")
`,
	})

	c := New(Options{})
	wsPath := filepath.Join(root, "WORKSPACE")
	wsSrc, err := os.ReadFile(wsPath)
	if err != nil {
		t.Fatal(err)
	}
	if diags := c.CheckFile(wsPath, wsSrc); len(diags) != 0 {
		t.Fatalf("WORKSPACE should not trigger %s, got %+v", CodeBzlmodRepoNameMismatch, diags)
	}

	buildPath := filepath.Join(root, "BUILD.bazel")
	buildSrc, err := os.ReadFile(buildPath)
	if err != nil {
		t.Fatal(err)
	}
	diags := c.CheckFile(buildPath, buildSrc)
	if len(diags) != 1 || diags[0].Code != CodeBzlmodRepoNameMismatch {
		t.Fatalf("BUILD.bazel expected single %s, got %+v", CodeBzlmodRepoNameMismatch, diags)
	}
}

func TestInvalidationDuringMetadataRead(t *testing.T) {
	for _, target := range []string{"MODULE.bazel", "lib.bzl"} {
		for _, reset := range []bool{false, true} {
			name := "invalidate"
			if reset {
				name = "reset"
			}
			t.Run(target+"/"+name, func(t *testing.T) {
				root := t.TempDir()
				writeFiles(t, root, map[string]string{
					"MODULE.bazel": "module(name = \"demo\")\n",
					"BUILD.bazel":  "",
					"lib.bzl":      "VALUE = 1\n",
				})
				path := filepath.Join(root, target)
				var c *Checker
				interrupted := false
				c = New(Options{ReadFile: func(p string) ([]byte, error) {
					if p != path || interrupted {
						return os.ReadFile(p)
					}
					// The reader captured the old buffer. Deliver the edit before
					// it can return and publish the result to the shared cache.
					interrupted = true
					if reset {
						c.Reset()
					} else {
						c.Invalidate(path)
					}
					if target == "lib.bzl" {
						return []byte("OLD = 1\n"), nil
					}
					return []byte("module(name = \"demo\")\nbazel_dep(name = \"tool\", version = \"1.0.0\", dev_dependency = True)\n"), nil
				}})
				check := func() []checker.Diagnostic {
					return c.CheckFile(filepath.Join(root, "defs.bzl"), []byte("load(\"@tool//:tool.bzl\", \"T\")\nload(\":lib.bzl\", \"VALUE\")\n"))
				}
				_ = check()
				if !interrupted {
					t.Fatal("metadata was never read")
				}
				if got := check(); len(got) != 0 {
					t.Fatalf("a later check reused stale metadata: %v", codesOf(got))
				}
			})
		}
	}
}

func TestLibraryEdgesFollowRepositoryChanges(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"MODULE.bazel":    "module(name = \"demo\")\n",
		"BUILD.bazel":     "",
		"lib.bzl":         "load(\"//sub:other.bzl\", \"F\")\n",
		"sub/BUILD.bazel": "",
		"sub/other.bzl":   "F = 1\n",
	})
	c := New(Options{})
	lib := filepath.Join(root, "lib.bzl")
	old := c.newCheck().getRepoState(root)
	if len(c.newCheck().getBzlInfo(old, lib).intraLoads) != 1 {
		t.Fatal("missing original load edge")
	}
	writeFiles(t, root, map[string]string{".bazelignore": "sub\n"})
	c.Invalidate(filepath.Join(root, ".bazelignore"))
	// A check using the previous repository snapshot finishes late.
	_ = c.newCheck().getBzlInfo(old, lib)
	if got := c.newCheck().getBzlInfo(c.newCheck().getRepoState(root), lib).intraLoads; len(got) != 0 {
		t.Fatalf("ignored package still present in load edges: %v", got)
	}
}

func TestLoadedCallArguments(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"MODULE.bazel": `module(name = "demo")`,
		"BUILD.bazel":  "",
		"defs.bzl":     "def rule(name):\n    pass\n",
		"defs.scl":     "def action(name):\n    pass\n",
		"caller.bzl":   "load(\":defs.bzl\", alias = \"rule\")\nload(\":defs.scl\", \"action\")\nalias()\naction()\nalias(name = \"ok\")\ndef shadow(alias):\n    alias()\n",
	})
	c := New(Options{})
	diags := checkOne(t, c, root, "caller.bzl")
	if got := codesOf(diags); !slices.Equal(got, []string{"call-arguments", "call-arguments"}) {
		t.Fatalf("codes = %v, want two call-arguments diagnostics: %+v", got, diags)
	}
	for _, d := range diags {
		if d.Severity != checker.SeverityError {
			t.Errorf("severity = %v, want error", d.Severity)
		}
	}
}

func TestLoadedCallArgumentsInvalidation(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"MODULE.bazel": `module(name = "demo")`,
		"BUILD.bazel":  "",
		"defs.bzl":     "def rule(name = None):\n    pass\n",
	})
	target := filepath.Join(root, "defs.bzl")
	interrupted := false
	var c *Checker
	c = New(Options{ReadFile: func(p string) ([]byte, error) {
		if p == target && !interrupted {
			interrupted = true
			c.Invalidate(target)
			return []byte("def rule(name):\n    pass\n"), nil
		}
		return os.ReadFile(p)
	}})
	check := func() []checker.Diagnostic {
		return c.CheckFile(filepath.Join(root, "BUILD.bazel"), []byte("load(\":defs.bzl\", \"rule\")\nrule()\n"))
	}
	if got := codesOf(check()); !slices.Equal(got, []string{"call-arguments"}) {
		t.Fatalf("original check = %v, want call-arguments", got)
	}
	if !interrupted {
		t.Fatal("target was not read")
	}
	if got := check(); len(got) != 0 {
		t.Fatalf("later check reused stale signature: %+v", got)
	}
}

func TestLoadedCallArgumentsSkipsUnknownTargets(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"MODULE.bazel": `module(name = "demo")`,
		"BUILD.bazel":  "",
		"defs.bzl":     "def rule(name):\n    pass\n",
		"bad.bzl":      "def broken(\n",
		"caller.bzl":   "load(\"@external//:defs.bzl\", ext = \"rule\")\nload(\":bad.bzl\", \"broken\")\nload(\":defs.bzl\", \"rule\")\next()\nbroken()\ndef f(rule):\n    rule()\n",
	})
	if got := checkOne(t, New(Options{}), root, "caller.bzl"); len(got) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", got)
	}
}

// Bazel accepts "\303" in a string, although go.starlark.net does not.
func TestOctalEscapes(t *testing.T) {
	const missing = "load(\"//:lib.bzl\", \"missing\")\n"
	for name, tc := range map[string]struct {
		lib, user string
		want      []string
	}{
		"in the file":        {"A = 1\n", missing + "O = \"\\303\\251\"\n", []string{CodeLoadMissingSymbol}},
		"in the loaded file": {"O = \"\\303\\251\"\n", missing, []string{CodeLoadMissingSymbol}},
		"in a label":         {"", "load(\"//:\\303\\251.bzl\", \"E\")\n", nil},
		"syntax error":       {"", missing + "O = \"\\303\" +\n", nil},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeFiles(t, root, map[string]string{
				"MODULE.bazel": "module(name = \"demo\")\n",
				"BUILD.bazel":  "",
				"lib.bzl":      tc.lib,
				"é.bzl":        "E = 1\n",
				"user.bzl":     tc.user,
			})
			if got := codesOf(checkOne(t, New(Options{}), root, "user.bzl")); !slices.Equal(got, tc.want) {
				t.Errorf("codes = %v, want %v", got, tc.want)
			}
		})
	}
}

// Bazel evaluates an extension that is only a dev dependency in the root module only.
func TestC1_DevOnlyExtension(t *testing.T) {
	const dev = ", dev_dependency = True"
	for name, tc := range map[string]struct {
		module string
		leak   bool
	}{
		"dev only":        {`x = use_extension("//ext:e.bzl", "x"` + dev + ")", false},
		"root label":      {`x = use_extension("@m//ext:e.bzl", "x"` + dev + ")", false},
		"keyword":         {`x = use_extension(extension_bzl_file = "//ext:e.bzl", extension_name = "x"` + dev + ")", false},
		"two extensions":  {`x = use_extension("//ext:e.bzl", "x"` + dev + ")\ny = " + `use_extension("//ext:e.bzl", "y"` + dev + ")", false},
		"also for others": {`x = use_extension("//ext:e.bzl", "x"` + dev + ")\ny = " + `use_extension("//ext:e.bzl", "y")`, true},
		"repository rule": {`x = use_extension("//ext:e.bzl", "x"` + dev + ")\nr = " + `use_repo_rule("//ext:e.bzl", "r")`, true},
		"chained":         {`x = use_extension("//ext:e.bzl", "x"` + dev + ")\n" + `use_extension("//ext:e.bzl", "y").tag()`, true},
		"not dev":         {`x = use_extension("//ext:e.bzl", "x")`, true},
		"another file":    {`x = use_extension("//ext:f.bzl", "x"` + dev + ")", true},
		"another module":  {`x = use_extension("@tool//ext:e.bzl", "x"` + dev + ")", true},
		"no extension":    {"", true},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeFiles(t, root, map[string]string{
				"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"tool\"" + dev + ")\n" + tc.module + "\n",
				"ext/BUILD":    "",
				"ext/e.bzl":    "load(\"@tool//:defs.bzl\", \"setup\")\n",
			})
			got := codesOf(checkOne(t, New(Options{}), root, "ext/e.bzl"))
			if leak := slices.Equal(got, []string{CodeBzlmodDevDepLeak}); leak != tc.leak || !leak && len(got) > 0 {
				t.Errorf("codes = %v, want a leak: %v", got, tc.leak)
			}
		})
	}
}
