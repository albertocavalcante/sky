package buildtools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bazel-contrib/buildtools/v10/build"
	"github.com/bazel-contrib/buildtools/v10/warn"
	"github.com/google/go-cmp/cmp"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

// lintWith runs the named buildtools rules on content through the real driver.
func lintWith(t *testing.T, path, content string, rules ...string) []linter.Finding {
	t.Helper()

	registry := linter.NewRegistry()
	byName := make(map[string]*linter.Rule, len(AllRules()))
	for _, r := range AllRules() {
		byName[r.Name] = r
	}

	for _, name := range rules {
		r, ok := byName[name]
		if !ok {
			t.Fatalf("unknown buildtools rule %q", name)
		}
		if err := registry.Register(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := registry.Enable(rules...); err != nil {
		t.Fatal(err)
	}

	findings, err := linter.NewDriver(registry).RunContent(path, []byte(content))
	if err != nil {
		t.Fatalf("RunContent: %v", err)
	}
	return findings
}

// fixOne applies the replacement of the only finding of rule.
func fixOne(t *testing.T, path, content, rule string) string {
	t.Helper()

	var fixes []*linter.Replacement
	for _, f := range lintWith(t, path, content, rule) {
		if f.Rule != rule {
			continue
		}
		if f.Replacement == nil {
			t.Fatalf("%s finding %q has no fix", rule, f.Message)
		}
		fixes = append(fixes, f.Replacement)
	}

	if len(fixes) != 1 {
		t.Fatalf("got %d %s fixes, want 1", len(fixes), rule)
	}

	fixed, applied, _ := linter.ApplyFixes([]byte(content), fixes)
	if applied != 1 {
		t.Fatalf("applied %d fixes, want 1", applied)
	}
	return string(fixed)
}

func assertBuildFormatted(t *testing.T, path, content string) {
	t.Helper()

	got, err := formatter.Format([]byte(content), path, filekind.KindBUILD)
	if err != nil {
		t.Fatalf("formatter failed on %s: %v", path, err)
	}
	if diff := cmp.Diff(content, string(got)); diff != "" {
		t.Fatalf("formatter changed %s (-want +got):\n%s", path, diff)
	}
}

func writeFixtureFile(t *testing.T, root, rel, content string) string {
	t.Helper()

	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadFixPreservesFormattedOrder(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "repository order",
			src: dedent(`
				load("@bazel_skylib//lib:paths.bzl", "paths")

				cc_library(
				    name = paths.basename("a/x"),
				)
			`),
		},
		{
			name: "double not",
			src: dedent(`
				load("@bazel_skylib//lib:paths.bzl", "paths")

				cc_library(
				    name = paths.basename("a/x"),
				    linkstatic = not not "é" in "é",
				)
			`),
		},
		{
			name: "comments and local load",
			src: dedent(`
				# preserve the paths load
				load("@bazel_skylib//lib:paths.bzl", "paths")
				load(":local.bzl", "local")  # preserve local

				cc_library(
				    name = paths.basename("a/x"),
				)
			`),
		},
	}

	const added = `load("@rules_cc//cc:cc_library.bzl", "cc_library")` + "\n"

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertBuildFormatted(t, "BUILD.bazel", tc.src)

			fixed := fixOne(t, "BUILD.bazel", tc.src, "native-cc-library")
			assertBuildFormatted(t, "BUILD.bazel", fixed)

			if diff := cmp.Diff(tc.src, strings.Replace(fixed, added, "", 1)); diff != "" {
				t.Fatalf("fix changed existing bytes (-want +got):\n%s", diff)
			}
		})
	}
}

func TestMultipleLoadFixesPreserveFormattedOrder(t *testing.T) {
	src := dedent(`
		load("@bazel_skylib//lib:paths.bzl", "paths")

		cc_binary(name = paths.basename("a/x"))

		cc_library(name = "y")
	`)

	var fixes []*linter.Replacement
	for _, f := range lintWith(t, "BUILD.bazel", src, "native-cc-binary", "native-cc-library") {
		if f.Replacement != nil {
			fixes = append(fixes, f.Replacement)
		}
	}

	fixed, applied, _ := linter.ApplyFixes([]byte(src), fixes)
	if applied != 2 {
		t.Fatalf("applied %d fixes, want 2", applied)
	}

	assertBuildFormatted(t, "BUILD.bazel", string(fixed))
}

// TestRuleWithLoadInsertionOnPlainBuildFile is the regression test for a nil
// pointer panic: buildtools' load insertion returns a placeholder slot whose
// old value is nil.
func TestRuleWithLoadInsertionOnPlainBuildFile(t *testing.T) {
	const src = `cc_library(name = "x")` + "\n"
	want := `load("@rules_cc//cc:cc_library.bzl", "cc_library")` + "\n\n" + src

	got := fixOne(t, "pkg/BUILD", src, "native-cc-library")
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("fixed mismatch (-want +got):\n%s", diff)
	}
}

// TestChecksDoNotEditTheSharedTree checks that the tree seen by later rules
// is the one that was parsed: buildtools' load insertion adds a placeholder
// statement to the tree it checks.
func TestChecksDoNotEditTheSharedTree(t *testing.T) {
	src := []byte(dedent(`
		"""Doc."""

		cc_library(name = "x")

		cc_binary(name = "y")

		X = attr.label_list(non_empty = True, cfg = "data", allow_files = True)
	`))

	f, err := build.ParseBzl("defs.bzl", src)
	if err != nil {
		t.Fatal(err)
	}
	stmts := slices.Clone(f.Stmt)
	before := string(build.FormatWithoutRewriting(f))

	// The checks share a tree, as in a driver: attr-cfg damages its tree, so
	// attr-non-empty must get a fresh one.
	state := newFileState(f, src)
	for _, name := range []string{"native-cc-library", "native-cc-binary", "attr-cfg", "attr-non-empty"} {
		findings, err := runWarning(state, name, checkFor(t, name))
		if err != nil {
			t.Fatal(err)
		}
		if name == "attr-cfg" {
			continue
		}
		if len(findings) != 1 || findings[0].Replacement == nil {
			t.Fatalf("%s: findings = %+v, want one with a fix", name, findings)
		}
		if name == "attr-non-empty" {
			fixed := applyOne(string(src), findings[0].Replacement)
			wantLine := `X = attr.label_list(allow_empty = False, cfg = "data", allow_files = True)`
			if !strings.Contains(fixed, wantLine) {
				t.Errorf("attr-non-empty fix after attr-cfg:\n%s", fixed)
			}
		}
	}

	if len(f.Stmt) != len(stmts) {
		t.Fatalf("statement count changed from %d to %d", len(stmts), len(f.Stmt))
	}
	for i := range stmts {
		if f.Stmt[i] != stmts[i] {
			t.Errorf("statement %d changed: %#v", i, f.Stmt[i])
		}
	}
	if diff := cmp.Diff(before, string(build.FormatWithoutRewriting(f))); diff != "" {
		t.Errorf("tree changed (-want +got):\n%s", diff)
	}
}

// TestFixesRestorePrintedTrees checks that printing, which edits a tree for a
// moment, leaves no trace in the shared tree or in the check's own tree.
func TestFixesRestorePrintedTrees(t *testing.T) {
	// Keep CRLF inside the triple-quoted string literal so the printer's
	// CRLF handling is exercised alongside non-ASCII and double-not rewrites.
	src := dedent(`
		load("a.bzl", "é")

		def f(a, b):
		    s = 'é'
		    if not not a in b:
		        return PACKAGE_NAME
		    return PACKAGE_NAME

	`) + "x = not not a in '''b\r\n'''\n"
	const rule = "package-name"

	parsed := func() *build.File {
		f, err := build.Parse("defs.bzl", []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		return f
	}

	tree, s, found := synthFor(t, "defs.bzl", src, rule, checkFor(t, rule))
	if len(found) != 2 {
		t.Fatalf("got %d findings, want 2", len(found))
	}

	for _, lf := range found {
		if s.replacement(lf.Replacement) == nil {
			t.Errorf("no fix for %q", lf.Message)
		}
		if _, status := s.fullEdit(lf.Replacement); status != editReady {
			t.Errorf("full edit status %d for %q", status, lf.Message)
		}
	}

	if !reflect.DeepEqual(tree, parsed()) {
		t.Error("the check's tree changed")
	}
	if !reflect.DeepEqual(s.facts.pristine, parsed()) {
		t.Error("the shared tree changed")
	}

	// A check that changes nothing leaves its tree to the next one.
	state := newFileState(parsed(), []byte(src))
	before := opCounts()
	for range 2 {
		if _, err := runWarning(state, rule, checkFor(t, rule)); err != nil {
			t.Fatal(err)
		}
	}
	if n := opCounts().minus(before).parses; n != 1 {
		t.Errorf("parsed %d times, want 1", n)
	}
}

// synthFor parses src twice (the check's tree and the shared one) and
// returns a fix synthesizer for the check's tree after running check.
func synthFor(t *testing.T, path, src, rule string, check func(*build.File) []*warn.LinterFinding) (*build.File, *fixSynthesizer, []*warn.LinterFinding) {
	t.Helper()

	tree, err := build.Parse(path, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	pristine, _ := build.Parse(path, []byte(src))
	orig := slices.Clone(tree.Stmt)

	var found []*warn.LinterFinding
	if check != nil {
		found = check(tree)
	}

	facts := newFileFacts(newFileState(pristine, []byte(src)), rule)
	return tree, newFixSynthesizer(tree, facts, orig, tree.Stmt), found
}

// fixCases are fixes made of several tree edits, or of edits that insert,
// delete or move statements. Applying only the first edit changed meaning or
// produced invalid code.
var fixCases = []struct {
	name string
	rule string
	path string
	src  string
	want string
	// upstreamPanics marks sources that crash the upstream printer.
	upstreamPanics bool
}{
	{
		name: "non_empty is renamed and negated",
		rule: "attr-non-empty",
		path: "defs.bzl",
		src:  `x = attr.label_list(non_empty = True)` + "\n",
		want: `x = attr.label_list(allow_empty = False)` + "\n",
	},
	{
		name: "single_file keeps the allow_files filter",
		rule: "attr-single-file",
		path: "defs.bzl",
		src:  `x = attr.label(allow_files = [".txt"], single_file = True)` + "\n",
		want: `x = attr.label(allow_single_file = [".txt"])` + "\n",
	},
	{
		name: "add with join_with becomes a valid add_joined",
		rule: "ctx-args",
		path: "defs.bzl",
		src: dedent(`
			def _impl(ctx):
			    args = ctx.actions.args()
			    args.add(ctx.files.srcs, before_each = "-I", join_with = ",")
		`),
		want: dedent(`
			def _impl(ctx):
			    args = ctx.actions.args()
			    args.add_joined(ctx.files.srcs, format_each = "-I" + "%s", join_with = ",")
		`),
	},
	{
		name: "nested multi-line fix keeps indentation",
		rule: "attr-single-file",
		path: "defs.bzl",
		src: dedent(`
			my_rule = rule(
			    attrs = {
			        "src": attr.label(
			            allow_files = [".txt"],
			            single_file = True,
			        ),
			    },
			)
		`),
		want: dedent(`
			my_rule = rule(
			    attrs = {
			        "src": attr.label(
			            allow_single_file = [".txt"],
			        ),
			    },
			)
		`),
	},
	{
		name: "CRLF line endings are kept",
		rule: "attr-single-file",
		path: "defs.bzl",
		src: "my_rule = rule(\r\n" +
			"    attrs = {\r\n" +
			"        \"src\": attr.label(\r\n" +
			"            allow_files = [\".txt\"],\r\n" +
			"            single_file = True,\r\n" +
			"        ),\r\n" +
			"    },\r\n" +
			")\r\n",
		want: "my_rule = rule(\r\n" +
			"    attrs = {\r\n" +
			"        \"src\": attr.label(\r\n" +
			"            allow_single_file = [\".txt\"],\r\n" +
			"        ),\r\n" +
			"    },\r\n" +
			")\r\n",
	},
	{
		name: "CRLF inside a multi-line string is not doubled",
		rule: "attr-non-empty",
		path: "defs.bzl",
		src: "x = rule(\r\n" +
			"    doc = \"\"\"a\r\nb\"\"\",\r\n" +
			"    attrs = {\"a\": attr.label_list(non_empty = True)},\r\n" +
			")\r\n",
		want: "x = rule(\r\n" +
			"    doc = \"\"\"a\r\nb\"\"\",\r\n" +
			"    attrs = {\"a\": attr.label_list(allow_empty = False)},\r\n" +
			")\r\n",
	},
	{
		name: "load inserted after docstring and leading comment",
		rule: "native-cc-library",
		path: "BUILD",
		src: dedent(`
			"""Package doc."""

			# A comment about the library.
			cc_library(
			    name = "x",
			)
		`),
		want: dedent(`
			"""Package doc."""

			load("@rules_cc//cc:cc_library.bzl", "cc_library")

			# A comment about the library.
			cc_library(
			    name = "x",
			)
		`),
	},
	{
		name: "unused symbol removed from load",
		rule: "load",
		path: "BUILD",
		src: dedent(`
			load(":defs.bzl", "a", "b")

			b(name = "x")
		`),
		want: dedent(`
			load(":defs.bzl", "b")

			b(name = "x")
		`),
	},
	{
		name: "fully unused load statement deleted",
		rule: "load",
		path: "BUILD",
		src: dedent(`
			load(":defs.bzl", "a")

			filegroup(name = "x")
		`),
		want: `filegroup(name = "x")` + "\n",
	},
	{
		name: "statements reordered by package-on-top",
		rule: "package-on-top",
		path: "BUILD",
		src: dedent(`
			filegroup(name = "x")

			package(default_visibility = ["//visibility:public"])
		`),
		want: dedent(`
			package(default_visibility = ["//visibility:public"])

			filegroup(name = "x")
		`),
	},
	{
		// The statement with the fix is rewritten in buildifier's layout,
		// including the blank line after a def; the rest is untouched.
		name: "unformatted source",
		rule: "attr-non-empty",
		path: "defs.bzl",
		src: dedent(`
			x  =  1
			def f():
			  return attr.label_list(non_empty=True)
			y  =  2
		`),
		want: dedent(`
			x  =  1
			def f():
			    return attr.label_list(allow_empty = False)

			y  =  2
		`),
	},
	{
		// Trimming the edit to the changed bytes never splits a character.
		name: "multi-byte characters around the edit",
		rule: "attr-non-empty",
		path: "defs.bzl",
		src:  `x = attr.label_list(doc = "é", non_empty = True)  # ü` + "\n",
		want: `x = attr.label_list(doc = "é", allow_empty = False)  # ü` + "\n",
	},
	{
		name: "native rule in a macro is renamed and loaded",
		rule: "native-cc-library",
		path: "defs.bzl",
		src: dedent(`
			"""Macros."""

			def m():
			    native.cc_library(name = "x")
		`),
		want: dedent(`
			"""Macros."""

			load("@rules_cc//cc:cc_library.bzl", "cc_library")

			def m():
			    cc_library(name = "x")
		`),
	},
	// Issue #386: buildtools escapes non-ASCII text and carriage returns when it
	// requotes a string, and Starlark cannot load the escapes.
	{
		name: "requoted strings keep two-, three- and four-byte characters",
		rule: "package-name",
		path: "defs.bzl",
		src: dedent(`
			def f():
			    s = 'é€😀'
			    return PACKAGE_NAME, s
		`),
		want: dedent(`
			def f():
			    s = "é€😀"
			    return native.package_name(), s
		`),
	},
	// The upstream printer panics on a backslash before a character above U+00FF.
	// The string holds a backslash, which the output escapes.
	{
		name: "backslash before a non-Latin character",
		rule: "package-name",
		path: "defs.bzl",
		src:  "def f():\n    s = \"\\€\"\n    return PACKAGE_NAME, s\n",
		want: "def f():\n    s = \"\\\\€\"\n    return native.package_name(), s\n",

		upstreamPanics: true,
	},
	{
		name: "requoted multi-line string keeps CRLF",
		rule: "package-name",
		path: "defs.bzl",
		src:  "def f():\r\n    s = '''a\r\nb'''\r\n    return PACKAGE_NAME, s\r\n",
		want: "def f():\r\n    s = \"\"\"a\r\nb\"\"\"\r\n    return native.package_name(), s\r\n",
	},
	{
		name: "requoted multi-line string keeps CRLF in an LF file",
		rule: "package-name",
		path: "defs.bzl",
		src:  "def f():\n    s = '''a\r\nb'''\n    return PACKAGE_NAME, s\n",
		want: "def f():\n    s = \"\"\"a\r\nb\"\"\"\n    return native.package_name(), s\n",
	},
	{
		name: "requoted multi-line string keeps continued CRLF line",
		rule: "package-name",
		path: "defs.bzl",
		src:  "def f():\r\n    s = '''é\\\r\nb'''\r\n    return PACKAGE_NAME, s\r\n",
		want: "def f():\r\n    s = \"\"\"é\\\r\nb\"\"\"\r\n    return native.package_name(), s\r\n",
	},
	{
		name: "load keeps non-ASCII symbol",
		rule: "load",
		path: "BUILD",
		src: dedent(`
			load(":defs.bzl", "a", "é")

			é(name = "x")
		`),
		want: dedent(`
			load(":defs.bzl", "é")

			é(name = "x")
		`),
	},
	// Issue #413: buildtools reads "not not a in b" as "(not (not a)) in b" and
	// adds parentheses that change the meaning.
	{
		name: "double not in the statement around the fix",
		rule: "package-name",
		path: "defs.bzl",
		src: dedent(`
			def f(a, b):
			    if not not a in b:
			        return PACKAGE_NAME
		`),
		want: dedent(`
			def f(a, b):
			    if not not a in b:
			        return native.package_name()
		`),
	},
	{
		name: "double not in an argument of the fixed call",
		rule: "attr-non-empty",
		path: "defs.bzl",
		src:  `x = attr.label_list(non_empty = True, default = not not a in b)` + "\n",
		want: `x = attr.label_list(allow_empty = False, default = not not a in b)` + "\n",
	},
	{
		name: "double not around the fixed name",
		rule: "package-name",
		path: "defs.bzl",
		src:  `x = not not a + PACKAGE_NAME in b` + "\n",
		want: `x = not not a + native.package_name() in b` + "\n",
	},
}

// TestFixAppliesAllReplacements checks the fixed source of every case, that
// it parses, and that the finding is gone.
func TestFixAppliesAllReplacements(t *testing.T) {
	for _, tt := range fixCases {
		t.Run(tt.name, func(t *testing.T) {
			got := fixOne(t, tt.path, tt.src, tt.rule)
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("fixed mismatch (-want +got):\n%s", diff)
			}
			if _, err := build.ParseDefault(tt.path, []byte(got)); err != nil {
				t.Errorf("fixed source does not parse: %v", err)
			}
			for _, f := range lintWith(t, tt.path, got, tt.rule) {
				t.Errorf("finding remains after fix: %s", f.Message)
			}
		})
	}
}

// oracleCorpus holds buildifier-formatted sources with fixable findings. For
// such sources buildifier's own suggestion mode (warn.ModeSuggest) yields
// text replacements, an independent oracle for the synthesized fixes.
var oracleCorpus = []struct {
	rule string
	path string
	src  string
}{
	{
		rule: "package-name",
		path: "defs.bzl",
		src: dedent(`
			x = PACKAGE_NAME

			y = [PACKAGE_NAME]
		`),
	},
	{
		rule: "native-build",
		path: "BUILD",
		src: dedent(`
			filegroup(
			    name = "x",
			    srcs = native.glob(["*.txt"]),
			)
		`),
	},
	{
		rule: "unsorted-dict-items",
		path: "defs.bzl",
		src: dedent(`
			x = {
			    "b": 1,
			    "a": 2,
			}
		`),
	},
	{
		rule: "output-group",
		path: "defs.bzl",
		src: dedent(`
			def _impl(ctx):
			    return ctx.attr.dep.output_group("x")
		`),
	},
	{
		rule: "skylark-comment",
		path: "defs.bzl",
		src: dedent(`
			# Skylark rules.
			x = 1
		`),
	},
	{
		rule: "native-cc-library",
		path: "BUILD",
		src: dedent(`
			cc_library(name = "x")

			cc_library(name = "y")
		`),
	},
}

// checkFor returns the buildtools check named rule, with no file reader.
func checkFor(t *testing.T, rule string) func(*build.File) []*warn.LinterFinding {
	t.Helper()

	if fn, ok := warn.FileWarningMap[rule]; ok {
		return fn
	}
	if fn, ok := warn.MultiFileWarningMap[rule]; ok {
		return func(f *build.File) []*warn.LinterFinding { return fn(f, nil) }
	}

	t.Fatalf("unknown buildtools check %q", rule)
	return nil
}

// applyEach applies each replacement on its own to src.
func applyEach(src string, repls []*linter.Replacement) []string {
	var out []string
	for _, r := range repls {
		out = append(out, applyOne(src, r))
	}
	slices.Sort(out)
	return out
}

// TestFixMatchesBuildifierSuggestion compares the fixes with buildifier's
// suggestions on formatted sources: the corpus and the formatted fix cases.
func TestFixMatchesBuildifierSuggestion(t *testing.T) {
	type oracleCase struct {
		name            string
		rule            string
		path            string
		src             string
		mustBeFormatted bool
	}

	var cases []oracleCase
	for _, c := range oracleCorpus {
		cases = append(cases, oracleCase{
			name:            c.rule + "/" + c.path,
			rule:            c.rule,
			path:            c.path,
			src:             c.src,
			mustBeFormatted: true,
		})
	}
	for _, c := range fixCases {
		if c.upstreamPanics {
			continue
		}
		cases = append(cases, oracleCase{
			name: c.rule + "/" + c.name,
			rule: c.rule,
			path: c.path,
			src:  c.src,
		})
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, err := build.Parse(c.path, []byte(c.src))
			if err != nil {
				t.Fatal(err)
			}
			if string(build.Format(f)) != c.src || strings.Contains(c.src, "\r") {
				if c.mustBeFormatted {
					t.Fatalf("corpus source is not buildifier-formatted:\n%s", build.Format(f))
				}
				t.Skip("source is not buildifier-formatted; no oracle")
			}

			f, _ = build.Parse(c.path, []byte(c.src))
			var want []*linter.Replacement
			for _, w := range warn.FileWarnings(f, []string{c.rule}, nil, warn.ModeSuggest, nil) {
				if w.Replacement != nil {
					want = append(want, &linter.Replacement{
						Start:   w.Replacement.Start,
						End:     w.Replacement.End,
						Content: w.Replacement.Content,
					})
				}
			}
			if len(want) == 0 {
				t.Fatalf("buildifier suggests no fix; the case tests nothing")
			}

			var got []*linter.Replacement
			for _, finding := range lintWith(t, c.path, c.src, c.rule) {
				if finding.Replacement == nil {
					t.Errorf("finding %q has no fix", finding.Message)
					continue
				}
				got = append(got, finding.Replacement)
			}

			if diff := cmp.Diff(applyEach(c.src, want), applyEach(c.src, got)); diff != "" {
				t.Errorf("fixed sources differ from buildifier's (-want +got):\n%s", diff)
			}
		})
	}
}

// TestLocalAndFullEditsAgree checks that the local way of finding the changed
// statements is used for every case and agrees with the full way.
func TestLocalAndFullEditsAgree(t *testing.T) {
	type editCase struct {
		name string
		rule string
		path string
		src  string
	}

	var cases []editCase
	for _, c := range oracleCorpus {
		cases = append(cases, editCase{
			name: c.rule + "/" + c.path,
			rule: c.rule,
			path: c.path,
			src:  c.src,
		})
	}
	for _, c := range fixCases {
		cases = append(cases, editCase{
			name: c.rule + "/" + c.name,
			rule: c.rule,
			path: c.path,
			src:  c.src,
		})
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, s, found := synthFor(t, c.path, c.src, c.rule, checkFor(t, c.rule))
			for _, lf := range found {
				if len(lf.Replacement) == 0 {
					continue
				}
				s.index()

				local, status := s.localEdit(lf.Replacement)
				if status != editReady {
					t.Errorf("%q: local edit status %d", lf.Message, status)
					continue
				}

				full, status := s.fullEdit(lf.Replacement)
				if status != editReady {
					t.Errorf("%q: full edit not found", lf.Message)
					continue
				}

				ls, le, lt := trimCommon([]byte(c.src), local.start, local.end, local.text)
				fs, fe, ft := trimCommon([]byte(c.src), full.start, full.end, full.text)
				if ls != fs || le != fe || lt != ft {
					t.Errorf("%q: local edit [%d,%d) %q, full edit [%d,%d) %q", lf.Message, ls, le, lt, fs, fe, ft)
				}
			}
		})
	}
}

// TestFallbackToFullEdit uses an edit of a node created by an earlier edit,
// which the local way cannot place.
func TestFallbackToFullEdit(t *testing.T) {
	src := dedent(`
		x = 1

		y = 2
	`)
	want := dedent(`
		x = 1

		y = 3
	`)

	f, s, _ := synthFor(t, "defs.bzl", src, "test", nil)
	fresh := *f.Stmt[1].(*build.AssignExpr)
	repls := []warn.LinterReplacement{
		{Old: &f.Stmt[1], New: &fresh},
		{Old: &fresh.RHS, New: &build.LiteralExpr{Token: "3"}},
	}

	s.index()
	if _, status := s.localEdit(repls); status != editNotPlaced {
		t.Fatalf("local edit status %d for a slot outside the parsed tree", status)
	}

	r := s.replacement(repls)
	if r == nil {
		t.Fatal("no replacement")
	}

	if diff := cmp.Diff(want, applyOne(src, r)); diff != "" {
		t.Errorf("fixed mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(src, string(build.FormatWithoutRewriting(f))); diff != "" {
		t.Errorf("tree changed (-want +got):\n%s", diff)
	}
}

// TestEveryFixParses runs all buildtools rules together on every source of
// the test corpus and checks that each fix, applied alone, leaves a source
// that parses.
func TestEveryFixParses(t *testing.T) {
	driver := allRulesDriver(t)

	sources := map[string]string{}
	for _, c := range oracleCorpus {
		sources[c.path+":"+c.src] = c.path
	}
	for _, c := range fixCases {
		sources[c.path+":"+c.src] = c.path
	}

	checked := 0
	for key, path := range sources {
		src := strings.TrimPrefix(key, path+":")
		findings, err := driver.RunContent(path, []byte(src))
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		for _, f := range findings {
			if f.Replacement == nil {
				continue
			}
			checked++
			fixed, applied, _ := linter.ApplyFixes([]byte(src), []*linter.Replacement{f.Replacement})
			if applied != 1 {
				t.Errorf("%s %s: fix not applied", path, f.Rule)
				continue
			}
			if _, err := build.ParseDefault(path, fixed); err != nil {
				t.Errorf("%s %s: fixed source does not parse: %v\n%s", path, f.Rule, err, fixed)
			}
		}
	}

	t.Logf("checked %d fixes", checked)
	if checked < len(sources) {
		t.Errorf("checked %d fixes for %d sources; the corpus lost its fixable findings", checked, len(sources))
	}
}

func TestBuildifierDisableComment(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want int
	}{
		{
			name: "not disabled",
			src:  `print("x")` + "\n",
			want: 1,
		},
		{
			name: "same line",
			src:  `print("x")  # buildifier: disable=print` + "\n",
			want: 0,
		},
		{
			name: "line before",
			src: dedent(`
				# buildifier: disable=print
				print("x")
			`),
			want: 0,
		},
		{
			name: "buildozer form",
			src:  `print("x")  # buildozer: disable=print` + "\n",
			want: 0,
		},
		{
			name: "upper case",
			src:  `print("x")  # BUILDIFIER: DISABLE=PRINT` + "\n",
			want: 0,
		},
		{
			name: "other rule disabled",
			src:  `print("x")  # buildifier: disable=load` + "\n",
			want: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := len(lintWith(t, "defs.bzl", tt.src, "print")); got != tt.want {
				t.Errorf("findings = %d, want %d", got, tt.want)
			}
		})
	}
}

// TestDisabledLinesMatchUpstream compares each line with the function that
// buildifier calls for each finding.
func TestDisabledLinesMatchUpstream(t *testing.T) {
	src := dedent(`
		# buildifier: disable=print

		# BUILDIFIER: Disable=Print
		f(
		    a,  # Buildozer: disable=print, load
		    [
		        b,
		        # buildifier: disable=load
		    ],
		)

		def g():
		    f()  # buildifier: disable=printed
		    f()
		    # buildifier: disable=load
		    # more

		# buildifier: disable=Load
		h()
		# buildifier: disable=print
		# the end
	`)

	file, err := build.ParseBzl("x.bzl", []byte(src))
	if err != nil {
		t.Fatal(err)
	}

	disabled := 0
	for _, rule := range []string{"print", "load", "Load", "filetype"} {
		facts := newFileFacts(newFileState(file, []byte(src)), rule)
		for line := range strings.Count(src, "\n") + 2 {
			got, want := facts.disabledAt(line), warn.DisabledWarning(file, line, rule)
			if got != want {
				t.Errorf("%s in line %d: disabled=%v, upstream says %v", rule, line, got, want)
			}
			if want {
				disabled++
			}
		}
	}

	if disabled < 10 {
		t.Errorf("only %d lines are disabled", disabled)
	}
}

func TestReplacementWithheld(t *testing.T) {
	const src = "x = 1\n"
	f, s, _ := synthFor(t, "defs.bzl", src, "test", nil)

	if r := s.replacement(nil); r != nil {
		t.Errorf("no edits: got %+v", r)
	}
	if r := s.replacement([]warn.LinterReplacement{{Old: nil, New: &build.Ident{Name: "y"}}}); r != nil {
		t.Errorf("nil slot: got %+v", r)
	}

	// An edit that formats identically changes nothing.
	same := *f.Stmt[0].(*build.AssignExpr)
	if r := s.replacement([]warn.LinterReplacement{{Old: &f.Stmt[0], New: &same}}); r != nil {
		t.Errorf("no-op edit: got %+v", r)
	}
	if got := string(build.FormatWithoutRewriting(f)); got != src {
		t.Errorf("tree changed: %q", got)
	}
}

func TestRuleCallsMatchesBuildtools(t *testing.T) {
	src := dedent(`
		foo(name = "a")
		[bar(name = n) for n in ["b"]]
		x = baz(name = "c")
		def f():
		    qux()
	`)

	f, err := build.ParseBuild("BUILD", []byte(src))
	if err != nil {
		t.Fatal(err)
	}

	var names []string
	for _, call := range ruleCalls(f) {
		names = append(names, build.FormatString(call.X))
	}
	if diff := cmp.Diff([]string{"foo", "bar"}, names); diff != "" {
		t.Errorf("rule calls mismatch (-want +got):\n%s", diff)
	}

	f.Type = build.TypeBzl
	if got := ruleCalls(f); len(got) != 0 {
		t.Errorf("rule calls in .bzl = %d, want 0", len(got))
	}
}

func TestTrimCommon(t *testing.T) {
	tests := []struct {
		name      string
		old       string
		text      string
		start     int
		end       int
		wantStart int
		wantEnd   int
		wantText  string
	}{
		{
			name:      "identical replacement",
			old:       "abc",
			text:      "abc",
			start:     0,
			end:       3,
			wantStart: 3,
			wantEnd:   3,
			wantText:  "",
		},
		{
			name:      "single byte interior change",
			old:       "aXc",
			text:      "aYc",
			start:     0,
			end:       3,
			wantStart: 1,
			wantEnd:   2,
			wantText:  "Y",
		},
		{
			// Same leading UTF-8 byte, different rune: must not split the rune.
			name:      "multi-byte runes sharing lead byte",
			old:       "é",
			text:      "è",
			start:     0,
			end:       2,
			wantStart: 0,
			wantEnd:   2,
			wantText:  "è",
		},
		{
			name:      "pure insertion",
			old:       "ab",
			text:      "aab",
			start:     0,
			end:       2,
			wantStart: 1,
			wantEnd:   1,
			wantText:  "a",
		},
		{
			// Invalid byte versus a valid UTF-8 rune sharing that lead byte.
			name:      "invalid lead byte vs utf8 rune",
			old:       "\xc3",
			text:      "é",
			start:     0,
			end:       1,
			wantStart: 0,
			wantEnd:   1,
			wantText:  "é",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, e, txt := trimCommon([]byte(tt.old), tt.start, tt.end, tt.text)
			if s != tt.wantStart || e != tt.wantEnd || txt != tt.wantText {
				t.Errorf(
					"trimCommon(%q, %q) = %d, %d, %q; want %d, %d, %q",
					tt.old,
					tt.text,
					s,
					e,
					txt,
					tt.wantStart,
					tt.wantEnd,
					tt.wantText,
				)
			}
		})
	}
}

func TestWorkspaceRelativeMultiFileAndVisibility(t *testing.T) {
	root := t.TempDir()

	writeFixtureFile(t, root, "MODULE.bazel", `module(name = "example")`+"\n")
	writeFixtureFile(t, root, "pkg/BUILD.bazel", "")
	writeFixtureFile(t, root, "pkg/helper.bzl", dedent(`
		def old():
		    """
		    Deprecated:
		        use new instead.
		    """
		    pass
	`))

	mainSrc := dedent(`
		load(":helper.bzl", "old")
		load("//other/internal:secret.bzl", "secret")
	`)
	mainPath := writeFixtureFile(t, root, "pkg/sub/main.bzl", mainSrc)

	findings, err := allRulesDriver(t).RunContent(mainPath, []byte(mainSrc))
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]bool{}
	for _, f := range findings {
		got[f.Rule] = true
	}
	if !got["deprecated-function"] || !got["bzl-visibility"] {
		t.Errorf("missing workspace findings: %+v", findings)
	}
}

func TestWorkspaceReaderRejectsEscapingSymlink(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	helperSrc := dedent(`
		def old():
		    """
		    Deprecated:
		        use new.
		    """
		    pass
	`)
	mainSrc := `load(":helper.bzl", "old")` + "\n"

	writeFixtureFile(t, root, "MODULE.bazel", "")
	writeFixtureFile(t, root, "BUILD", "")
	outsideHelper := writeFixtureFile(t, outside, "helper.bzl", helperSrc)
	if err := os.Symlink(outsideHelper, filepath.Join(root, "helper.bzl")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	mainPath := filepath.Join(root, "main.bzl")
	findings, err := allRulesDriver(t).RunContent(mainPath, []byte(mainSrc))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range findings {
		if f.Rule == "deprecated-function" {
			t.Error("read symlink target outside workspace")
		}
	}

	// A regular in-workspace copy must produce the warning, so the symlink
	// assertion cannot pass merely because the fixture is unrecognizable.
	if err := os.Remove(filepath.Join(root, "helper.bzl")); err != nil {
		t.Fatal(err)
	}
	writeFixtureFile(t, root, "helper.bzl", helperSrc)

	findings, err = allRulesDriver(t).RunContent(mainPath, []byte(mainSrc))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range findings {
		if f.Rule == "deprecated-function" {
			return
		}
	}
	t.Fatal("regular in-workspace fixture did not produce deprecated-function")
}

func TestRuleAutoFixMetadata(t *testing.T) {
	want := map[string]bool{
		"attr-cfg":          true,
		"native-cc-library": true,
		"print":             false,
		"bzl-visibility":    false,
		"unused-variable":   false,
	}

	rules := AllRules()
	if len(rules) != len(warningAutoFix) {
		t.Errorf("registered %d rules, metadata has %d", len(rules), len(warningAutoFix))
	}

	for _, rule := range rules {
		if _, ok := warningAutoFix[rule.Name]; !ok {
			t.Errorf("missing fixability metadata for %s", rule.Name)
		}
		if fixable, ok := want[rule.Name]; ok {
			if rule.AutoFix != fixable {
				t.Errorf("%s: AutoFix = %t, want %t", rule.Name, rule.AutoFix, fixable)
			}
			delete(want, rule.Name)
		}
	}

	if len(want) > 0 {
		t.Errorf("missing rules: %v", want)
	}
}

func TestRegistrationHonorsAllUpstreamDefaults(t *testing.T) {
	registry := linter.NewRegistry()
	if err := registry.Register(AllRules()...); err != nil {
		t.Fatal(err)
	}

	enabled, err := registry.EnabledRules()
	if err != nil {
		t.Fatal(err)
	}

	got := make(map[string]bool, len(enabled))
	for _, rule := range enabled {
		got[rule.Name] = true
	}

	expected := make(map[string]bool, len(warn.DefaultWarnings))
	for _, name := range warn.DefaultWarnings {
		expected[name] = true
	}

	for _, rule := range registry.AllRules() {
		if got[rule.Name] != expected[rule.Name] {
			t.Errorf("%s enabled=%v; upstream default=%v", rule.Name, got[rule.Name], expected[rule.Name])
		}
	}
	if got["unsorted-dict-items"] {
		t.Fatal("dictionary sorting is not opt-in")
	}

	if err := registry.Enable("unsorted-dict-items"); err != nil {
		t.Fatal(err)
	}
	enabled, err = registry.EnabledRules()
	if err != nil {
		t.Fatal(err)
	}

	found := false
	for _, rule := range enabled {
		if rule.Name == "unsorted-dict-items" {
			found = true
		}
	}
	if !found {
		t.Fatal("explicit opt-in not enabled")
	}
}

// Upstream names the first rule call it finds in map order. The message must
// name the first one in the source, on every run.
func TestUnnamedMacroMessageIsStable(t *testing.T) {
	src := dedent(`
		"""D."""

		load(":other.bzl", "helper")

		def _inner(x):
		    native.alias(name = x)

		def one():
		    helper()
		    native.glob(["*"])
		    [_inner(x) for x in "ab".elems()]
		    native.filegroup(name = "a")
		    native.genrule(name = "b")
		    native.alias(name = "c")
		    native.filegroup(name = "d")

		def two():
		    native.genrule(name = str(native.alias(name = "x")))
		    one()
	`)

	wantSubs := []string{
		`another macro "_inner" on line 11.`,
		`another macro "native.genrule" on line 18.`,
	}

	for range 30 {
		findings := lintWith(t, "defs.bzl", src, "unnamed-macro")
		if len(findings) != 2 {
			t.Fatalf("findings = %+v", findings)
		}
		for i, want := range wantSubs {
			if !strings.Contains(findings[i].Message, want) {
				t.Fatalf("message %q does not contain %q", findings[i].Message, want)
			}
		}
	}
}

func unnamedMacros(t *testing.T, src string) string {
	t.Helper()

	var got []string
	for _, f := range lintWith(t, "defs.bzl", src, "unnamed-macro") {
		name := strings.SplitN(f.Message, `"`, 3)[1]
		_, reason, _ := strings.Cut(f.Message, "another macro ")
		reason, _, _ = strings.Cut(reason, ".\n")
		got = append(got, name+": "+reason)
	}
	return strings.Join(got, "\n")
}

// A call of the function itself does not make it a macro.
func TestUnnamedMacroDoesNotNameRecursion(t *testing.T) {
	src := dedent(`
		def one(x):
		    one(x)
		    native.alias(name = x)
	`)
	const want = `one: "native.alias" on line 3`

	for range 30 {
		if diff := cmp.Diff(want, unnamedMacros(t, src)); diff != "" {
			t.Fatalf("unnamedMacros mismatch (-want +got):\n%s", diff)
		}
	}

	pureRecursion := dedent(`
		def one(x):
		    one(x)
	`)
	if got := unnamedMacros(t, pureRecursion); got != "" {
		t.Errorf("got %s, want no finding", got)
	}
}

// Upstream reads functions in map order and, when they call each other, can
// decide that one is not a macro before it has seen the rule it reaches.
func TestUnnamedMacroMutualRecursionIsStable(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "direct mutual recursion",
			src: dedent(`
				def one():
				    two()
				    native.alias(name = "x")

				def two():
				    one()
			`),
			want: strings.TrimSuffix(dedent(`
				one: "two" on line 2
				two: "one" on line 6
			`), "\n"),
		},
		{
			name: "through private functions which are never reported",
			src: dedent(`
				def _a():
				    _b()
				    native.alias(name = "x")

				def _b():
				    _a()

				def one():
				    _a()

				def two():
				    _b()

				def three():
				    print()
			`),
			want: strings.TrimSuffix(dedent(`
				one: "_a" on line 9
				two: "_b" on line 12
			`), "\n"),
		},
		{
			name: "alias, rule, and a cycle without any rule",
			src: dedent(`
				my_rule = rule()

				def one():
				    two()

				def two():
				    one()
				    two_alias()
				    my_rule()

				two_alias = two

				def a():
				    b()

				def b():
				    a()
			`),
			want: strings.TrimSuffix(dedent(`
				one: "two" on line 4
				two: "one" on line 7
			`), "\n"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for range 40 {
				if diff := cmp.Diff(tc.want, unnamedMacros(t, tc.src)); diff != "" {
					t.Fatalf("unnamedMacros mismatch (-want +got):\n%s", diff)
				}
			}
		})
	}
}

// Cancel at a known point inside the rule, before any fixes can be published.
func TestAttrCfgCancellationDuringCheck(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "no attr calls",
			src:  "x = 1\n",
		},
		{
			name: "deprecated host cfg",
			src:  `x = attr.label(cfg = "host")` + "\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, err := build.ParseBzl("defs.bzl", []byte(tc.src))
			if err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithCancel(t.Context())
			check := checkFor(t, "attr-cfg")
			got, err := runWarningContext(ctx, newFileState(f, []byte(tc.src)), "attr-cfg", func(tree *build.File) []*warn.LinterFinding {
				findings := check(tree)
				cancel()
				return findings
			})
			cancel()

			if !errors.Is(err, context.Canceled) || len(got) != 0 {
				t.Errorf("canceled check for %q returned %v, %v", tc.src, got, err)
			}
		})
	}
}
