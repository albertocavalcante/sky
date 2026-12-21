package buildtools

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/bazelbuild/buildtools/build"

	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

// fixableCorpus has a small source for every buildtools rule that offers
// fixes at the pinned buildtools version (the warn functions that build a
// LinterReplacement or call insertLoad), with one representative for each
// family of not-loaded checks. Every source carries a comment that the fixes
// must keep.
var fixableCorpus = []struct{ rule, path, src string }{
	{"attr-cfg", "defs.bzl", "# keep: attr-cfg\nX = attr.label(cfg = \"host\")\n"},
	{"attr-non-empty", "defs.bzl", "# keep: attr-non-empty\nX = attr.label_list(non_empty = True)\n"},
	{"attr-single-file", "defs.bzl", "# keep: attr-single-file\nX = attr.label(single_file = True)\n"},
	{"ctx-actions", "defs.bzl", "def _impl(ctx):\n    # keep: ctx-actions\n    ctx.new_file(\"x\")\n"},
	{"ctx-args", "defs.bzl", "def _impl(ctx):\n    args = ctx.actions.args()\n    args.add(ctx.files.srcs, join_with = \",\")  # keep: ctx-args\n"},
	{"depset-iteration", "defs.bzl", "def f():\n    d = depset()\n    for x in d:  # keep: depset-iteration\n        print(x)\n"},
	{"integer-division", "defs.bzl", "X = 5 / 2  # keep: integer-division\n"},
	{"keyword-positional-params", "defs.bzl", "X = len(x = [1])  # keep: keyword-positional-params\n"},
	{"list-append", "defs.bzl", "def f(x, y):\n    x += [y]  # keep: list-append\n"},
	{"output-group", "defs.bzl", "def _impl(ctx):\n    return ctx.attr.dep.output_group(\"x\")  # keep: output-group\n"},
	{"package-name", "defs.bzl", "def f():\n    return PACKAGE_NAME  # keep: package-name\n"},
	{"repository-name", "defs.bzl", "def f():\n    return REPOSITORY_NAME  # keep: repository-name\n"},
	{"skylark-comment", "defs.bzl", "# Skylark rules.\nX = 1\n"},
	{"skylark-docstring", "defs.bzl", "\"\"\"Skylark rules.\"\"\"\n\n# keep: docstring rule\nX = 1\n"},
	{"unsorted-dict-items", "defs.bzl", "X = {\n    \"b\": 1,  # keep: unsorted-dict-items\n    \"a\": 2,\n}\n"},
	{"native-cc-library", "defs.bzl", "def m():\n    # keep: native-cc-library\n    native.cc_library(name = \"x\")\n"},
	{"native-cc-info", "defs.bzl", "def _impl(ctx):\n    return ctx.attr.dep[CcInfo]  # keep: native-cc-info\n"},
	{"load", "BUILD", "# keep: load\nload(\":a.bzl\", \"a\", \"b\")\n\nb(name = \"x\")\n"},
	{"load", "defs.bzl", "\"\"\"D.\"\"\"\n\n# keep: about the load\nload(\"//x:y.bzl\", \"unused\")\nprint(1)\n"},
	{"package-on-top", "BUILD", "filegroup(name = \"x\")  # keep: package-on-top\n\npackage(default_visibility = [\"//visibility:public\"])\n"},
	{"native-build", "BUILD", "filegroup(\n    name = \"x\",\n    srcs = native.glob([\"*.txt\"]),  # keep: native-build\n)\n"},
	{"native-cc-binary", "BUILD", "# keep: native-cc-binary\ncc_binary(name = \"x\")\n"},
	{"native-java-library", "BUILD", "java_library(name = \"x\")  # keep: native-java-library\n"},
	{"native-py", "BUILD", "py_library(name = \"x\")  # keep: native-py\n"},
	{"native-sh-binary", "BUILD", "sh_binary(name = \"x\")  # keep: native-sh-binary\n"},
	{"native-proto", "BUILD", "proto_library(name = \"x\")  # keep: native-proto\n"},
	{"native-android", "BUILD", "android_library(name = \"x\")  # keep: native-android\n"},
	{"http-archive", "defs.bzl", "def deps():\n    http_archive(name = \"x\")  # keep: http-archive\n"},
	{"git-repository", "defs.bzl", "def deps():\n    git_repository(name = \"x\")  # keep: git-repository\n"},
}

// TestFixProperties runs every corpus source, alone and in pairs of the same
// file kind, through repeated --fix passes with all buildtools rules. Each
// pass must parse and keep every comment, the passes must reach a fixed
// point, and the result must not depend on the run.
func TestFixProperties(t *testing.T) {
	const maxPasses = 8
	for _, c := range fixableCorpus {
		t.Run(c.rule, func(t *testing.T) {
			if _, err := build.Parse(c.path, []byte(c.src)); err != nil {
				t.Fatalf("corpus source does not parse: %v", err)
			}
			d := allRulesDriver(t)
			offered := false
			for _, r := range fixesOf(t, d, c.path, c.src, c.rule) {
				offered = offered || r != nil
			}
			if !offered {
				t.Errorf("%s offers no fix for its corpus source", c.rule)
			}
			checkFixChangesOnlyItsFinding(t, d, c.path, c.src, c.rule)
			first := fixToFixedPoint(t, d, c.path, c.src, maxPasses)
			for run := 1; run < 20; run++ {
				if got := fixToFixedPoint(t, allRulesDriver(t), c.path, c.src, maxPasses); got != first {
					t.Fatalf("run %d differs:\n%s\nfirst run:\n%s", run, got, first)
				}
			}
		})
	}
	for _, c := range sameStatementCorpus {
		t.Run(c.name, func(t *testing.T) {
			first := fixToFixedPoint(t, allRulesDriver(t), c.path, c.src, maxPasses)
			for run := 1; run < 5; run++ {
				if got := fixToFixedPoint(t, allRulesDriver(t), c.path, c.src, maxPasses); got != first {
					t.Fatalf("run %d differs:\n%s\nfirst run:\n%s", run, got, first)
				}
			}
			findings, err := allRulesDriver(t).RunContent(c.path, []byte(first))
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range findings {
				if slices.Contains(c.rules, f.Rule) {
					t.Errorf("fixed point still has %s: %s\n%s", f.Rule, f.Message, first)
				}
			}
		})
	}
	for i, a := range fixableCorpus {
		for _, b := range fixableCorpus[i+1:] {
			if a.path != b.path {
				continue
			}
			src := a.src + "\n" + b.src
			t.Run(fmt.Sprintf("%s+%s", a.rule, b.rule), func(t *testing.T) {
				first := fixToFixedPoint(t, allRulesDriver(t), a.path, src, maxPasses)
				if got := fixToFixedPoint(t, allRulesDriver(t), a.path, src, maxPasses); got != first {
					t.Fatalf("second run differs:\n%s\nfirst run:\n%s", got, first)
				}
			})
		}
	}
}

// sameStatementCorpus has sources where several rules' fixes edit the same
// statement. Repeated passes must fix every one of the listed rules.
var sameStatementCorpus = []struct {
	name, path, src string
	rules           []string
}{
	{
		name:  "attr-cfg+attr-non-empty+attr-single-file",
		path:  "defs.bzl",
		src:   "# keep: attr call\nX = attr.label_list(non_empty = True, single_file = True, cfg = \"host\")\n",
		rules: []string{"attr-cfg", "attr-non-empty", "attr-single-file"},
	},
	{
		name:  "attr-cfg+attr-single-file",
		path:  "defs.bzl",
		src:   "X = attr.label(cfg = \"host\", single_file = True)  # keep: attr call\n",
		rules: []string{"attr-cfg", "attr-single-file"},
	},
	{
		name:  "unsorted-dict-items+package-name+integer-division",
		path:  "defs.bzl",
		src:   "def f():\n    # keep: dict\n    return {\n        \"b\": PACKAGE_NAME,\n        \"a\": 5 / 2,\n    }\n",
		rules: []string{"unsorted-dict-items", "package-name", "integer-division"},
	},
	{
		name:  "native-cc-library+native-build",
		path:  "BUILD",
		src:   "# keep: library\ncc_library(\n    name = \"x\",\n    srcs = native.glob([\"*.cc\"]),\n)\n",
		rules: []string{"native-cc-library", "native-build"},
	},
}

// fixSideEffects lists rules whose findings a fix of another rule may
// legitimately remove, because the fix changes what the code does there.
var fixSideEffects = map[string][]string{
	// `x += [y]` assigns x; `x.append(y)` reads it.
	"list-append": {"unused-variable"},
	// buildtools counts a function as a macro when it calls native.<rule>;
	// after the fix it calls a loaded name it cannot resolve.
	"native-cc-library": {"unnamed-macro"},
}

// checkFixChangesOnlyItsFinding applies each fix of rule alone and checks
// that every other rule reports as many findings as before (a fix must not,
// for example, move a suppression comment onto another statement), and that
// rule reports fewer. Messages and positions may change, since a fix can
// move code or rename what a message cites.
func checkFixChangesOnlyItsFinding(t *testing.T, d *linter.Driver, path, src, rule string) {
	t.Helper()
	before := countByRule(t, d, path, src)
	for _, r := range fixesOf(t, d, path, src, rule) {
		if r == nil {
			continue
		}
		fixed := applyOne(src, r)
		after := countByRule(t, d, path, fixed)
		if after[rule] >= before[rule] {
			t.Errorf("fix did not reduce %s findings:\n%s", rule, fixed)
		}
		for other := range mergeKeys(before, after) {
			if other == rule || (slices.Contains(fixSideEffects[rule], other) && after[other] < before[other]) {
				continue
			}
			if before[other] != after[other] {
				t.Errorf("fix changed %s findings from %d to %d:\n%s", other, before[other], after[other], fixed)
			}
		}
	}
}

func countByRule(t *testing.T, d *linter.Driver, path, src string) map[string]int {
	t.Helper()
	findings, err := d.RunContent(path, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	counts := make(map[string]int)
	for _, f := range findings {
		counts[f.Rule]++
	}
	return counts
}

func mergeKeys(a, b map[string]int) map[string]bool {
	keys := make(map[string]bool, len(a)+len(b))
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	return keys
}

func TestFixContentMatchesRepeatedPasses(t *testing.T) {
	const cap = 10
	for i, a := range fixableCorpus {
		inputs := []string{a.src}
		for _, b := range fixableCorpus[i+1:] {
			if a.path == b.path {
				inputs = append(inputs, a.src+"\n"+b.src)
			}
		}
		for n, src := range inputs {
			want := fixToFixedPoint(t, allRulesDriver(t), a.path, src, cap)
			got, _, err := allRulesDriver(t).FixContent(context.Background(), a.path, []byte(src), cap)
			if err != nil || string(got.FixedContent) != want {
				t.Errorf("%s pair %d: err=%v\ngot:\n%s\nwant:\n%s", a.rule, n, err, got.FixedContent, want)
			}
		}
	}
}
