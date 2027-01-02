package buildtools

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bazel-contrib/buildtools/v10/build"
	"github.com/bazel-contrib/buildtools/v10/warn"
	"github.com/google/go-cmp/cmp"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

// dedent strips common leading indentation from a multi-line raw string
// literal, removing one leading newline and whitespace on the closing line.
func dedent(s string) string {
	s = strings.TrimPrefix(s, "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines[len(lines)-1] = ""
	}

	prefix := ""
	havePrefix := false
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		ws := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		if !havePrefix {
			prefix = ws
			havePrefix = true
			continue
		}
		n := min(len(prefix), len(ws))
		i := 0
		for i < n && prefix[i] == ws[i] {
			i++
		}
		prefix = prefix[:i]
	}

	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			lines[i] = ""
			continue
		}
		lines[i] = strings.TrimPrefix(line, prefix)
	}
	return strings.Join(lines, "\n")
}

// allRulesDriver returns a driver with every buildtools rule enabled.
func allRulesDriver(t *testing.T) *linter.Driver {
	t.Helper()

	registry := linter.NewRegistry()
	if err := registry.Register(AllRules()...); err != nil {
		t.Fatal(err)
	}
	if err := registry.Enable("all"); err != nil {
		t.Fatal(err)
	}

	return linter.NewDriver(registry)
}

// fixesOf lints src and returns the fixes of rule's findings, in order.
func fixesOf(t *testing.T, d *linter.Driver, path, src, rule string) []*linter.Replacement {
	t.Helper()

	findings, err := d.RunContent(path, []byte(src))
	if err != nil {
		t.Fatal(err)
	}

	var out []*linter.Replacement
	for _, f := range findings {
		if f.Rule == rule {
			out = append(out, f.Replacement)
		}
	}
	return out
}

func applyOne(src string, r *linter.Replacement) string {
	fixed, _, _ := linter.ApplyFixes([]byte(src), []*linter.Replacement{r})
	return string(fixed)
}

// fixPass lints src and applies every fix that ApplyFixes accepts.
func fixPass(t *testing.T, d *linter.Driver, path, src string) (string, int) {
	t.Helper()

	findings, err := d.RunContent(path, []byte(src))
	if err != nil {
		t.Fatalf("lint %s: %v\n%s", path, err, src)
	}

	var repls []*linter.Replacement
	for _, f := range findings {
		if f.Replacement != nil {
			repls = append(repls, f.Replacement)
		}
	}

	fixed, applied, _ := linter.ApplyFixes([]byte(src), repls)
	return string(fixed), applied
}

var commentRE = regexp.MustCompile(`#[^\n]*`)

// fixToFixedPoint applies fix passes until none applies. Every intermediate
// source must parse and keep every comment of src (test sources have no "#"
// inside strings; the skylark-comment rule's rewording is normalized).
func fixToFixedPoint(t *testing.T, d *linter.Driver, path, src string, maxPasses int) string {
	t.Helper()

	norm := func(s string) string { return strings.ReplaceAll(s, "Skylark", "Starlark") }
	comments := commentRE.FindAllString(norm(src), -1)
	cur := src

	for pass := 0; pass < maxPasses; pass++ {
		next, applied := fixPass(t, d, path, cur)
		if applied == 0 {
			return cur
		}
		if _, err := build.ParseDefault(path, []byte(next)); err != nil {
			t.Fatalf("pass %d does not parse: %v\nbefore:\n%s\nafter:\n%s", pass+1, err, cur, next)
		}
		for _, c := range comments {
			if !strings.Contains(norm(next), strings.TrimRight(c, " \r")) {
				t.Fatalf("pass %d lost comment %q\nbefore:\n%s\nafter:\n%s", pass+1, c, cur, next)
			}
		}
		cur = next
	}

	t.Fatalf("no fixed point after %d passes:\n%s", maxPasses, cur)
	return ""
}

// In-place AST edits performed by one rule's check (such as attr-cfg shifting
// call arguments while inspecting cfg = "data") must never leak into another
// rule's fix on the shared tree.
func TestCheckDamageDoesNotReachOtherFixes(t *testing.T) {
	const src = `X = attr.label_list(non_empty = True, cfg = "data", allow_files = True)` + "\n"
	d := allRulesDriver(t)

	for i := range 30 {
		fixes := fixesOf(t, d, "defs.bzl", src, "attr-non-empty")
		if len(fixes) != 1 || fixes[0] == nil {
			t.Fatalf("run %d: attr-non-empty fixes = %v, want one", i, fixes)
		}

		got := applyOne(src, fixes[0])
		want := `X = attr.label_list(allow_empty = False, cfg = "data", allow_files = True)` + "\n"
		if got != want {
			t.Fatalf("run %d: attr-non-empty fix gave\n%s\nwant\n%s", i, got, want)
		}

		for _, r := range fixesOf(t, d, "defs.bzl", src, "attr-cfg") {
			if r == nil {
				t.Fatal("attr-cfg fix missing")
			}
			got := applyOne(src, r)
			want := `X = attr.label_list(non_empty = True, allow_files = True)` + "\n"
			if got != want {
				t.Fatalf("run %d: attr-cfg fix gave\n%s\nwant\n%s", i, got, want)
			}
		}
	}

	fixedPoint := fixToFixedPoint(t, d, "defs.bzl", src, 5)
	wantSuffix := `X = attr.label_list(allow_empty = False, allow_files = True)` + "\n"
	if !strings.HasSuffix(fixedPoint, wantSuffix) {
		t.Errorf("fixed point =\n%s\nwant suffix\n%s", fixedPoint, wantSuffix)
	}

	// With cfg last nothing shifts, and attr-cfg's own fix is still offered.
	last := `X = attr.label_list(allow_files = True, cfg = "data")` + "\n"
	fixes := fixesOf(t, d, "defs.bzl", last, "attr-cfg")
	if len(fixes) != 1 || fixes[0] == nil {
		t.Fatalf("attr-cfg fixes = %v, want one", fixes)
	}
	if got, want := applyOne(last, fixes[0]), "X = attr.label_list(allow_files = True)\n"; got != want {
		t.Errorf("attr-cfg fix =\n%s\nwant\n%s", got, want)
	}
}

func TestAttrCfgRepairsMultipleCalls(t *testing.T) {
	const src = `X = rule(attrs = {"a": attr.label(cfg = "data", mandatory = True), "b": attr.label(cfg = "data", allow_files = True)})` + "\n"

	got := fixToFixedPoint(t, allRulesDriver(t), "defs.bzl", src, 10)

	if strings.Contains(got, `cfg = "data"`) || !strings.Contains(got, "mandatory = True") || !strings.Contains(got, "allow_files = True") {
		t.Fatalf("fix lost arguments or retained cfg:\n%s", got)
	}
}

// Removing a cfg argument must preserve surrounding expressions and string
// values (issues #386 and #413).
func TestAttrCfgFixKeepsOtherArguments(t *testing.T) {
	const src = `x = attr.label(cfg = "data", default = not not a in b, doc = 'é')` + "\n"
	const want = `x = attr.label(default = not not a in b, doc = "é")` + "\n"

	if got := fixOne(t, "defs.bzl", src, "attr-cfg"); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// Removing an unused load or argument must preserve leading file comments and
// withhold fixes that would drop an inline comment or move a suppression
// directive onto the following statement.
func TestFixNeverDeletesComments(t *testing.T) {
	d := allRulesDriver(t)
	tests := []struct {
		name string
		path string
		src  string
		rule string
		want string
	}{
		{
			name: "licence header above an unused load",
			path: "BUILD",
			src: dedent(`
				# Copyright 2026 Example Authors
				# SPDX-License-Identifier: Apache-2.0
				load("//x:y.bzl", "unused")

				X = 1
			`),
			rule: "load",
			want: dedent(`
				# Copyright 2026 Example Authors
				# SPDX-License-Identifier: Apache-2.0

				X = 1
			`),
		},
		{
			// Kept above the next statement, the directive could change what
			// is suppressed there, so the fix is withheld.
			name: "suppression comment for another rule above an unused load",
			path: "BUILD",
			src: dedent(`
				# skylint: disable=print
				load("//x:y.bzl", "unused")

				X = 1
			`),
			rule: "load",
			want: "", // withheld
		},
		{
			name: "comment on an argument the fix removes",
			path: "defs.bzl",
			src: dedent(`
				x = attr.label(
				    allow_files = [".txt"],  # TODO: more types
				    single_file = True,
				)
			`),
			rule: "attr-single-file",
			want: "", // withheld
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fixes := fixesOf(t, d, tt.path, tt.src, tt.rule)
			if len(fixes) != 1 {
				t.Fatalf("%s findings = %d, want 1", tt.rule, len(fixes))
			}

			if tt.want == "" {
				if fixes[0] != nil {
					t.Fatalf("fix offered, want it withheld; result:\n%s", applyOne(tt.src, fixes[0]))
				}
				return
			}
			if fixes[0] == nil {
				t.Fatal("no fix")
			}

			got := applyOne(tt.src, fixes[0])
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("fixed mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// Multiple findings needing the same load must insert it only once, and
// distinct load insertions at the same offset must merge in sorted order on
// the first pass (#178).
func TestSharedLoadInsertedOnce(t *testing.T) {
	src := dedent(`
		cc_library(name = "a")

		cc_library(name = "b")

		cc_library(name = "c")

		cc_test(name = "t1")

		cc_test(name = "t2")
	`)
	d := allRulesDriver(t)

	got := fixToFixedPoint(t, d, "BUILD", src, 5)
	for _, load := range []string{
		`load("@rules_cc//cc:cc_library.bzl", "cc_library")`,
		`load("@rules_cc//cc:cc_test.bzl", "cc_test")`,
	} {
		if n := strings.Count(got, load); n != 1 {
			t.Errorf("%s appears %d times in\n%s", load, n, got)
		}
	}

	// Distinct load insertions at one offset are merged in sorted order on the
	// first pass, leaving no further edits for a second pass.
	first, applied := fixPass(t, d, "BUILD", src)
	want := dedent(`
		load("@rules_cc//cc:cc_library.bzl", "cc_library")
		load("@rules_cc//cc:cc_test.bzl", "cc_test")

	`) + src
	if applied != 2 {
		t.Errorf("first pass applied %d fixes, want 2", applied)
	}
	if diff := cmp.Diff(want, first); diff != "" {
		t.Errorf("first pass mismatch (-want +got):\n%s", diff)
	}

	formatted, err := formatter.Format([]byte(first), "BUILD", filekind.KindBUILD)
	if err != nil {
		t.Fatalf("formatter failed on fixed result: %v", err)
	}
	if diff := cmp.Diff(first, string(formatted)); diff != "" {
		t.Errorf("formatter changed fixed result (-fixed +formatted):\n%s", diff)
	}

	if second, applied := fixPass(t, d, "BUILD", first); applied != 0 {
		t.Errorf("second pass applied %d fixes:\n%s", applied, second)
	}
}

// Deleting a statement keeps its leading comments, which then precede the next
// statement. A suppression directive among them would start suppressing that
// statement, so such a fix is withheld; ordinary comments are kept and
// separated from the next statement by a blank line.
func TestDeletionDoesNotMoveCommentsOntoNextStatement(t *testing.T) {
	d := allRulesDriver(t)
	directives := []string{
		"# skylint: disable=print",
		"# buildifier: disable=print",
		"# buildozer: disable=print",
	}

	for _, directive := range directives {
		src := fmt.Sprintf(dedent(`
			"""D."""

			%s
			load("//x:y.bzl", "unused")
			print(1)
		`), directive)

		fixes := fixesOf(t, d, "defs.bzl", src, "load")
		if len(fixes) != 1 || fixes[0] != nil {
			t.Errorf("%s: load fixes = %v, want one withheld", directive, fixes)
		}
		if len(fixesOf(t, d, "defs.bzl", src, "print")) != 1 {
			t.Errorf("%s: print is not reported", directive)
		}
	}

	src := dedent(`
		"""D."""

		# About the load.
		load("//x:y.bzl", "unused")
		print(1)
	`)
	want := dedent(`
		"""D."""

		# About the load.

		print(1)
	`)

	fixes := fixesOf(t, d, "defs.bzl", src, "load")
	if len(fixes) != 1 || fixes[0] == nil {
		t.Fatalf("load fixes = %v, want one", fixes)
	}

	got := applyOne(src, fixes[0])
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("fixed mismatch (-want +got):\n%s", diff)
	}
}

// An unused-load removal and a native.* rewrite that starts using the same
// symbol must not be applied in one pass, or a single --fix run leaves
// cc_library undefined.
func TestLoadRemovalKeptWhenNativeRewriteNeedsIt(t *testing.T) {
	src := dedent(`
		"""Macros."""

		load("@rules_cc//cc:cc_library.bzl", "cc_library")

		def m(name):
		    native.cc_library(name = name)
	`)
	want := dedent(`
		"""Macros."""

		load("@rules_cc//cc:cc_library.bzl", "cc_library")

		def m(name):
		    cc_library(name = name)
	`)
	const load = `load("@rules_cc//cc:cc_library.bzl", "cc_library")`
	d := allRulesDriver(t)

	once, _ := fixPass(t, d, "defs.bzl", src)
	if !strings.Contains(once, "native.cc_library") && !strings.Contains(once, load) {
		t.Errorf("one --fix pass leaves cc_library undefined:\n%s", once)
	}

	got := fixToFixedPoint(t, d, "defs.bzl", src, 5)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("fixed point mismatch (-want +got):\n%s", diff)
	}
}

// Repeated --fix runs on the same input must produce identical output,
// independent of map iteration order across rules and conflict resolution.
func TestFixOutputIsDeterministic(t *testing.T) {
	src := dedent(`
		load(":b.bzl", "b", "unused_b")

		x = attr.label_list(non_empty = True, cfg = "data", single_file = True)

		y = {"b": 1, "a": 2}

		z = 5 / 2
	`)

	var first string
	for i := range 50 {
		got := fixToFixedPoint(t, allRulesDriver(t), "defs.bzl", src, 6)
		if i == 0 {
			first = got
			continue
		}
		if diff := cmp.Diff(first, got); diff != "" {
			t.Fatalf("run %d differs (-first +run):\n%s", i, diff)
		}
	}
}

// A native.* fix in a macro that inserts a load and rewrites a call must not
// merge them into one edit span that reformats untouched statements between.
func TestFixDoesNotReformatStatementsBetweenChanges(t *testing.T) {
	src := dedent(`
		"""Macros."""

		load("//x:y.bzl",   "z")

		A = [1,2,   3]

		def m():
		    z()
		    native.cc_library(name = "x")
	`)
	d := allRulesDriver(t)

	for _, r := range fixesOf(t, d, "defs.bzl", src, "native-cc-library") {
		if r == nil {
			continue
		}
		got := applyOne(src, r)
		for _, keep := range []string{`load("//x:y.bzl",   "z")`, "A = [1,2,   3]"} {
			if !strings.Contains(got, keep) {
				t.Errorf("fix reformatted %q:\n%s", keep, got)
			}
		}
	}
}

// Linting and fix synthesis must scale linearly with the number of findings.
// Work is checked by counting parses and fix computations, which do not depend
// on the machine, and by comparing the scaling of many small inputs against one
// large input of the same total size. Both sides share any host load, so a busy
// machine does not trip a fixed wall-clock limit while a quadratic regression
// still stands out.
func TestManyFindingsStayFast(t *testing.T) {
	buildInput := func(n int) []byte {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, `cc_library(name = "l%d")`+"\n\n", i)
		}
		return []byte(b.String())
	}

	rules := AllRules()
	registry := linter.NewRegistry()
	if err := registry.Register(rules...); err != nil {
		t.Fatal(err)
	}
	d := linter.NewDriver(registry)

	before := opCounts()
	findings, err := d.RunContent("BUILD", buildInput(5000))
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) < 5000 {
		t.Errorf("findings = %d, want at least 5000", len(findings))
	}

	ops := opCounts().minus(before)
	// One parse for the file; a check that changed its tree forces another.
	if ops.parses > 5 {
		t.Errorf("%d parses for %d rules, want the tree reused", ops.parses, len(rules))
	}
	// The 5,000 findings share one load insertion.
	if ops.fixes > 5 {
		t.Errorf("%d fix computations for 5,000 findings with one shared fix", ops.fixes)
	}
	if testing.Short() {
		return
	}

	checkLinearLint(t, 200, func(n int) func() {
		src := buildInput(n)
		return func() {
			got, err := d.RunContent("BUILD", src)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) < n {
				t.Fatalf("findings = %d, want at least %d", len(got), n)
			}
		}
	})
}

// checkLinearLint compares running factor small inputs against one input of
// size factor*small. Linear work takes roughly the same time on both sides
// (ratio ~1); quadratic work takes roughly factor times as long.
func checkLinearLint(t *testing.T, small int, prepare func(n int) func()) {
	t.Helper()

	const (
		factor    = 10
		maxRatio  = 4
		minRounds = 3
		maxRounds = 10
		budget    = 30 * time.Second
	)
	workSmall, workLarge := prepare(small), prepare(factor*small)
	smallTime, largeTime := time.Duration(math.MaxInt64), time.Duration(math.MaxInt64)
	var ratio float64
	begin := time.Now()

	for round := 1; round <= maxRounds; round++ {
		start := time.Now()
		for range factor {
			workSmall()
		}
		smallTime = min(smallTime, time.Since(start))

		start = time.Now()
		workLarge()
		largeTime = min(largeTime, time.Since(start))

		ratio = float64(largeTime) / float64(smallTime)
		if round < minRounds {
			continue
		}
		if ratio <= maxRatio {
			return
		}
		if time.Since(begin) > budget {
			break
		}
	}

	t.Errorf(
		"%d inputs of size %d took %v, one of size %d took %v: %.1f times as long, want at most %d",
		factor,
		small,
		smallTime,
		factor*small,
		largeTime,
		ratio,
		maxRatio,
	)
}

// A check that edits an AST identifier in place, without replacing an
// expression slot, must not leak the edit into a later check's findings.
func TestTreeReuseSeesInPlaceEdits(t *testing.T) {
	src := []byte(`cc_library(name = "x")` + "\n")
	f, err := build.ParseBuild("BUILD", src)
	if err != nil {
		t.Fatal(err)
	}

	state := newFileState(f, src)
	mutate := func(f *build.File) []*warn.LinterFinding {
		f.Stmt[0].(*build.CallExpr).X.(*build.Ident).Name = "mutated"
		return nil
	}
	report := func(f *build.File) []*warn.LinterFinding {
		name := f.Stmt[0].(*build.CallExpr).X.(*build.Ident).Name
		return []*warn.LinterFinding{{Message: name}}
	}

	if _, err := runWarning(state, "mutator", mutate); err != nil {
		t.Fatal(err)
	}
	findings, err := runWarning(state, "reporter", report)
	if err != nil {
		t.Fatal(err)
	}

	if len(findings) != 1 || findings[0].Message != "cc_library" {
		t.Errorf("later check saw %+v, want the parsed name cc_library", findings)
	}
}

// A fix must never edit a line where its rule is suppressed by a disable
// directive.
func TestFixDoesNotEditSuppressedLines(t *testing.T) {
	d := allRulesDriver(t)

	// The fix moves the filegroup, whose line suppresses package-on-top.
	src := dedent(`
		filegroup(name = "x")  # skylint: disable=package-on-top

		package(default_visibility = ["//visibility:public"])
	`)
	for _, r := range fixesOf(t, d, "BUILD", src, "package-on-top") {
		if r != nil {
			t.Errorf("package-on-top fix moves a suppressed line:\n%s", applyOne(src, r))
		}
	}

	for _, comment := range []string{"# skylint: disable=load", "# buildifier: disable=load"} {
		src := fmt.Sprintf(dedent(`
			load(
			    ":a.bzl",
			    "a",
			    "b",  %s
			)

			X = 1
		`), comment)
		for _, r := range fixesOf(t, d, "BUILD", src, "load") {
			if r != nil {
				t.Errorf("%s: fix offered over the suppressed line:\n%s", comment, applyOne(src, r))
			}
		}
	}
}

// Removing a load or rewriting a call inside a function must preserve spacing
// and existing docstring indentation.
func TestFixLayout(t *testing.T) {
	d := allRulesDriver(t)

	t.Run("removing last load preserves blank line before code", func(t *testing.T) {
		src := dedent(`
			load(":a.bzl", "a")
			load(":b.bzl", "unused")

			X = a()
		`)
		want := dedent(`
			load(":a.bzl", "a")

			X = a()
		`)

		fixes := fixesOf(t, d, "BUILD", src, "load")
		if len(fixes) != 1 || fixes[0] == nil {
			t.Fatalf("load fixes = %v", fixes)
		}

		got := applyOne(src, fixes[0])
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("removing the last load mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("rewriting body call preserves two-space docstring indentation", func(t *testing.T) {
		src := dedent(`
			def f():
			  """Doc.

			  More.
			  """
			  return attr.label_list(non_empty = True)
		`)

		for _, r := range fixesOf(t, d, "defs.bzl", src, "attr-non-empty") {
			if r == nil {
				continue
			}
			got := applyOne(src, r)
			if !strings.Contains(got, `  """Doc.`+"\n") || strings.Contains(got, `    """Doc.`) {
				t.Errorf("docstring re-indented only on its first line:\n%s", got)
			}
		}
	})
}

// typicalFiles have the size and content of common Bazel files. Default rules
// find nothing in them.
func typicalFiles() map[string]string {
	var bzl, pkg strings.Builder
	bzl.WriteString(dedent(`
		"""Rules for packages."""

		load("//lib:paths.bzl", "paths")
	`))
	pkg.WriteString(dedent(`
		load("//rules:pkg.bzl", "pkg_library")

		package(default_visibility = ["//visibility:public"])
	`))

	for i := range 20 {
		fmt.Fprintf(&bzl, `
def _pkg_%[1]d_impl(ctx):
    outs = []
    for src in ctx.files.srcs:
        name = paths.basename(src.path)
        if name.endswith(".txt"):
            outs.append(src)  # keep
    return [DefaultInfo(files = depset(outs))]

pkg_%[1]d = rule(
    implementation = _pkg_%[1]d_impl,
    attrs = {
        "deps": attr.label_list(),
        "srcs": attr.label_list(allow_files = True),
    },
)
`, i)
		fmt.Fprintf(&pkg, `
pkg_library(
    name = "lib%d",
    srcs = glob(["src/%d/*.txt"]),
    deps = [":other"],
)
`, i, i)
	}

	return map[string]string{
		"rules/pkg.bzl": bzl.String(),
		"lib/BUILD":     pkg.String(),
	}
}

func defaultRulesDriver(tb testing.TB) *linter.Driver {
	tb.Helper()

	registry := linter.NewRegistry()
	rules := slices.DeleteFunc(AllRules(), func(rule *linter.Rule) bool { return rule.DisabledByDefault })
	if err := registry.Register(rules...); err != nil {
		tb.Fatal(err)
	}

	return linter.NewDriver(registry)
}

// TestTypicalFileWork bounds the work that all rules together do on a file
// without findings. It does not depend on the clock.
func TestTypicalFileWork(t *testing.T) {
	d := defaultRulesDriver(t)

	for path, src := range typicalFiles() {
		before := opCounts()
		findings, err := d.RunContent(path, []byte(src))
		if err != nil || len(findings) > 0 {
			t.Fatalf("%s: findings=%+v err=%v", path, findings, err)
		}

		got := opCounts().minus(before)
		if got.checks > 25 || got.parses != 1 || got.fixes != 0 {
			t.Errorf("%s: %+v, want few checks, one parse and no fix", path, got)
		}
	}
}

func BenchmarkTypicalFile(b *testing.B) {
	d := defaultRulesDriver(b)

	for path, src := range typicalFiles() {
		b.Run(strings.ReplaceAll(path, "/", "_"), func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(src)))
			for b.Loop() {
				if _, err := d.RunContent(path, []byte(src)); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkManyFindings lints BUILD files of n cc_library calls with the
// default rules; every call has a native-cc-library finding with a fix.
// Time should grow linearly with n.
func BenchmarkManyFindings(b *testing.B) {
	for _, n := range []int{625, 1250, 2500, 5000} {
		var src strings.Builder
		for i := range n {
			fmt.Fprintf(&src, `cc_library(name = "l%d")`+"\n\n", i)
		}

		registry := linter.NewRegistry()
		if err := registry.Register(AllRules()...); err != nil {
			b.Fatal(err)
		}
		d := linter.NewDriver(registry)
		content := []byte(src.String())

		b.Run(fmt.Sprint(n), func(b *testing.B) {
			for b.Loop() {
				if _, err := d.RunContent("BUILD", content); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// TestRulesConcurrentUse lints different files at the same time with one rule
// set, and compares with serial results.
func TestRulesConcurrentUse(t *testing.T) {
	d := allRulesDriver(t)
	var sources []string
	for _, c := range fixableCorpus {
		if c.path == "defs.bzl" {
			sources = append(sources, c.src)
		}
	}

	want := make([]string, len(sources))
	for i, src := range sources {
		want[i], _ = fixPass(t, d, "defs.bzl", src)
	}

	var wg sync.WaitGroup
	got := make([]string, len(sources)*4)
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			findings, err := d.RunContent("defs.bzl", []byte(sources[i%len(sources)]))
			if err != nil {
				t.Error(err)
				return
			}
			var repls []*linter.Replacement
			for _, f := range findings {
				if f.Replacement != nil {
					repls = append(repls, f.Replacement)
				}
			}
			fixed, _, _ := linter.ApplyFixes([]byte(sources[i%len(sources)]), repls)
			got[i] = string(fixed)
		}()
	}
	wg.Wait()

	for i, g := range got {
		if diff := cmp.Diff(want[i%len(sources)], g); diff != "" {
			t.Errorf("concurrent result %d mismatch (-want +got):\n%s", i, diff)
		}
	}
}

type ops struct{ checks, parses, compares, fixes int64 }

func opCounts() ops {
	return ops{
		checks:   stats.checks.Load(),
		parses:   stats.parses.Load(),
		compares: stats.compares.Load(),
		fixes:    stats.fixes.Load(),
	}
}

func (a ops) minus(b ops) ops {
	return ops{
		checks:   a.checks - b.checks,
		parses:   a.parses - b.parses,
		compares: a.compares - b.compares,
		fixes:    a.fixes - b.fixes,
	}
}

func TestTrimCommonKeepsCRLFBoundaries(t *testing.T) {
	tests := []struct {
		old         string
		replacement string
	}{
		{old: "a\r\nb", replacement: "a\rX\nb"},
		{old: "a\r\nb", replacement: "aX\nb"},
		{old: "a\r\nb", replacement: "a\rXb"},
	}

	for _, tc := range tests {
		src := []byte(tc.old)
		start, end, text := trimCommon(src, 0, len(src), tc.replacement)

		for _, pos := range []int{start, end} {
			if pos > 0 && pos < len(src) && src[pos-1] == '\r' && src[pos] == '\n' {
				t.Errorf("split CRLF at %d for %q", pos, tc.replacement)
			}
		}
		if got := string(src[:start]) + text + string(src[end:]); got != tc.replacement {
			t.Errorf("got %q, want %q", got, tc.replacement)
		}
	}
}

func TestFixInsertionDoesNotEditSuppressedLine(t *testing.T) {
	src := []byte(dedent(`
		load("//x:y.bzl", "x")  # skylint: disable=synthetic

		x
	`))
	original, err := build.ParseDefault("x.bzl", src)
	if err != nil {
		t.Fatal(err)
	}

	check := func(tree *build.File) []*warn.LinterFinding {
		updated := []byte(`load("//x:y.bzl", "x", "y")  # skylint: disable=synthetic` + "\n")
		replacement, err := build.ParseDefault("x.bzl", updated)
		if err != nil {
			t.Fatal(err)
		}
		return []*warn.LinterFinding{
			{
				Message: "test",
				Start:   build.Position{Line: 3, LineRune: 1},
				Replacement: []warn.LinterReplacement{
					{
						Old: &tree.Stmt[0],
						New: replacement.Stmt[0],
					},
				},
			},
		}
	}

	findings, err := runWarning(newFileState(original, src), "synthetic", check)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Replacement != nil {
		t.Errorf("insertion should be withheld: %+v", findings)
	}
}

func TestUnsafeAttributeFixesAreWithheld(t *testing.T) {
	tests := []struct {
		name string
		rule string
		src  string
	}{
		{
			name: "variable non_empty",
			rule: "attr-non-empty",
			src:  "X = attr.label_list(non_empty = required)\n",
		},
		{
			name: "conditional non_empty",
			rule: "attr-non-empty",
			src:  "X = attr.label_list(non_empty = a if c else b)\n",
		},
		{
			name: "variable single_file",
			rule: "attr-single-file",
			src:  `X = attr.label(allow_files = [".txt"], single_file = flag)` + "\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fixes := fixesOf(t, allRulesDriver(t), "defs.bzl", tc.src, tc.rule)
			if len(fixes) != 1 || fixes[0] != nil {
				t.Fatalf("expected one finding without a fix; got %v", fixes)
			}
		})
	}
}

func TestSkylarkTextUnsafeFixesAreWithheld(t *testing.T) {
	tests := []struct {
		name string
		rule string
		src  string
	}{
		{
			name: "multiple casings in comment",
			rule: "skylark-comment",
			src: dedent(`
				# Skylark is Skylark, not SKYLARK skylark.
				x = 1
			`),
		},
		{
			name: "url containing skylark",
			rule: "skylark-comment",
			src: dedent(`
				# see github.com/bazel-skylark/foo
				x = 1
			`),
		},
		{
			name: "multiple occurrences in docstring",
			rule: "skylark-docstring",
			src: dedent(`
				"""The Skylark API. Skylark rules; Skylark macros."""
				x = 1
			`),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fixes := fixesOf(t, allRulesDriver(t), "defs.bzl", tc.src, tc.rule)
			if len(fixes) == 0 {
				t.Fatal("expected a finding")
			}
			for _, fix := range fixes {
				if fix != nil {
					t.Fatalf("unsafe fix: %+v", fix)
				}
			}
		})
	}
}

func TestNativeRuleBindingCollisionWithholdsFix(t *testing.T) {
	tests := []struct {
		name string
		src  string
	}{
		{
			name: "wrapper macro with same name",
			src: dedent(`
				def cc_library(name, **kwargs):
				    native.cc_library(name = name, **kwargs)
			`),
		},
		{
			name: "parameter shadows native",
			src: dedent(`
				def f(native):
				    native.cc_library(name = "x")
			`),
		},
		{
			name: "global variable shadows native",
			src: dedent(`
				native = x
				native.cc_library(name = "x")
			`),
		},
		{
			name: "loaded alias shadows native",
			src: dedent(`
				load("//my:cc.bzl", native = "obj")
				native.cc_library(name = "x")
			`),
		},
		{
			name: "function shadows native",
			src: dedent(`
				def native():
				    pass
				native.cc_library(name = "x")
			`),
		},
		{
			name: "load from different file binds rule name",
			src: dedent(`
				load("//my:cc.bzl", "cc_library")

				native.cc_library(name = "x")
			`),
		},
		{
			name: "global variable binds rule name",
			src: dedent(`
				cc_library = 1
				native.cc_library(name = "x")
			`),
		},
		{
			name: "parameter binds rule name",
			src: dedent(`
				def f(cc_library):
				    native.cc_library(name = "x")
			`),
		},
	}

	missingFile := readingWith(func(string) ([]byte, error) {
		return nil, fmt.Errorf("not found")
	})

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			file, err := build.ParseBzl("defs.bzl", []byte(tc.src))
			if err != nil {
				t.Fatal(err)
			}

			check := buildtoolsCheck("native-cc-library", missingFile)
			findings, err := runWarning(newFileState(file, []byte(tc.src)), "native-cc-library", check)
			if err != nil {
				t.Fatal(err)
			}
			if len(findings) == 0 {
				t.Fatalf("missing warning for:\n%s", tc.src)
			}
			for _, f := range findings {
				if f.Replacement != nil {
					t.Fatalf("unsafe fix for:\n%s\nfix: %+v", tc.src, f.Replacement)
				}
			}
		})
	}
}

func TestProviderKeywordIsNotAUse(t *testing.T) {
	tests := []struct {
		rule string
		src  string
	}{
		{
			rule: "native-cc-info",
			src: dedent(`
				def f(**kw):
				    return kw
				X = f(CcInfo = 1)
			`),
		},
		{
			rule: "native-java-info",
			src: dedent(`
				def f(ctx):
				    return struct(JavaInfo = ctx.attr.dep[MyInfo])
			`),
		},
	}

	missingFile := readingWith(func(string) ([]byte, error) {
		return nil, fmt.Errorf("not found")
	})

	for _, tc := range tests {
		t.Run(tc.rule, func(t *testing.T) {
			file, err := build.ParseBzl("defs.bzl", []byte(tc.src))
			if err != nil {
				t.Fatal(err)
			}

			check := buildtoolsCheck(tc.rule, missingFile)
			findings, err := runWarning(newFileState(file, []byte(tc.src)), tc.rule, check)
			if err != nil || len(findings) != 0 {
				t.Fatalf("%s: findings=%+v err=%v", tc.rule, findings, err)
			}
		})
	}
}

func TestUnprovenTypeAndCalleeFixesAreWithheld(t *testing.T) {
	tests := []struct {
		rule string
		src  string
	}{
		{
			rule: "depset-iteration",
			src: dedent(`
				def f(files):
				    files = depset(files)
				    files = files.to_list()
				    return [x for x in files]
			`),
		},
		{
			rule: "list-append",
			src: dedent(`
				def f():
				    deps = select({"//conditions:default": []})
				    deps += ["//b"]
				    return deps
			`),
		},
		{
			rule: "keyword-positional-params",
			src: dedent(`
				def dir(root, x):
				    return root + x
				X = dir(x = 1, root = 2)
			`),
		},
	}

	for _, tc := range tests {
		t.Run(tc.rule, func(t *testing.T) {
			fixes := fixesOf(t, allRulesDriver(t), "defs.bzl", tc.src, tc.rule)
			if len(fixes) == 0 {
				t.Fatal("expected a finding")
			}
			for _, fix := range fixes {
				if fix != nil {
					t.Fatalf("unsafe fix: %+v", fix)
				}
			}
		})
	}
}

func TestNativeRuleUsesCurrentWorkspaceModuleMapping(t *testing.T) {
	module := []byte(`bazel_dep(name = "rules_cc", version = "0.1", repo_name = "my_cc")` + "\n")
	reader := func(path string) ([]byte, error) {
		if path == "MODULE.bazel" {
			return module, nil
		}
		return nil, os.ErrNotExist
	}

	check := func(want string) {
		t.Helper()

		src := `cc_library(name = "x")` + "\n"
		file, err := build.ParseBuild("BUILD", []byte(src))
		if err != nil {
			t.Fatal(err)
		}

		ruleCheck := buildtoolsCheck("native-cc-library", readingWith(reader))
		findings, err := runWarning(newFileState(file, []byte(src)), "native-cc-library", ruleCheck)
		if err != nil || len(findings) != 1 || findings[0].Replacement == nil {
			t.Fatalf("findings=%+v err=%v", findings, err)
		}

		fixed := applyOne(src, findings[0].Replacement)
		if !strings.Contains(fixed, want) || !strings.Contains(findings[0].Message, want) {
			t.Fatalf("fixed=%s message=%s, want %s", fixed, findings[0].Message, want)
		}
	}

	check("@my_cc//")
	module = []byte(`bazel_dep(name = "rules_cc", version = "0.1")` + "\n")
	check("@rules_cc//")
	module = []byte(`bazel_dep(name = "rules_cc", version = "0.1", repo_name = "new_cc")` + "\n")
	check("@new_cc//")
}

func TestNativeRuleModuleReadFailureWithholdsFix(t *testing.T) {
	const src = `cc_library(name = "x")` + "\n"
	readers := []func(string) ([]byte, error){
		func(string) ([]byte, error) { return nil, os.ErrPermission },
		func(string) ([]byte, error) { return []byte("invalid("), nil },
	}

	for _, readFile := range readers {
		file, err := build.ParseBuild("BUILD", []byte(src))
		if err != nil {
			t.Fatal(err)
		}

		check := buildtoolsCheck("native-cc-library", readingWith(readFile))
		findings, err := runWarning(newFileState(file, []byte(src)), "native-cc-library", check)
		if err != nil || len(findings) != 1 || findings[0].Replacement != nil {
			t.Fatalf("findings=%+v err=%v", findings, err)
		}
	}
}

func TestNativeRuleDoesNotDuplicateMappedLoad(t *testing.T) {
	readFile := func(string) ([]byte, error) {
		return []byte(`bazel_dep(name = "rules_cc", repo_name = "my_cc")` + "\n"), nil
	}

	tests := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "existing mapped load is reused",
			src: dedent(`
				load("@my_cc//cc:cc_library.bzl", "cc_library")

				def f():
				    native.cc_library(name = "x")
			`),
			want: dedent(`
				load("@my_cc//cc:cc_library.bzl", "cc_library")

				def f():
				    cc_library(name = "x")
			`),
		},
		{
			name: "different symbol loaded from mapped file withholds fix",
			src: dedent(`
				load("@my_cc//cc:cc_library.bzl", "other")

				def f():
				    native.cc_library(name = "x")
			`),
			want: "", // the symbol is not loaded yet
		},
		{
			name: "alias collides with rule name",
			src: dedent(`
				load("@my_cc//cc:cc_library.bzl", cc_library = "other")

				def f():
				    native.cc_library(name = "x")
			`),
			want: "",
		},
		{
			name: "rule loaded under different alias",
			src: dedent(`
				load("@my_cc//cc:cc_library.bzl", my_library = "cc_library")

				def f():
				    native.cc_library(name = "x")
			`),
			want: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			file, err := build.ParseBzl("defs.bzl", []byte(tc.src))
			if err != nil {
				t.Fatal(err)
			}

			check := buildtoolsCheck("native-cc-library", readingWith(readFile))
			findings, err := runWarning(newFileState(file, []byte(tc.src)), "native-cc-library", check)
			if err != nil || len(findings) != 1 {
				t.Fatalf("findings=%+v err=%v", findings, err)
			}

			got := ""
			if findings[0].Replacement != nil {
				got = applyOne(tc.src, findings[0].Replacement)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("fixed mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestProviderKeywordDoesNotContaminateRealUseFix(t *testing.T) {
	src := dedent(`
		def f(**kw):
		    return kw
		X = f(CcInfo = 1)
		Y = CcInfo
	`)
	file, err := build.ParseBzl("defs.bzl", []byte(src))
	if err != nil {
		t.Fatal(err)
	}

	read := func(string) ([]byte, error) { return nil, os.ErrNotExist }
	check := buildtoolsCheck("native-cc-info", readingWith(read))
	findings, err := runWarning(newFileState(file, []byte(src)), "native-cc-info", check)
	if err != nil || len(findings) != 1 || findings[0].Replacement != nil {
		t.Fatalf("findings=%+v err=%v", findings, err)
	}
}

func TestNativeRuleUsesEachWorkspaceInEitherOrder(t *testing.T) {
	base := t.TempDir()
	workspaces := []struct {
		dir    string
		module string
	}{
		{
			dir:    "a",
			module: `bazel_dep(name = "rules_cc", version = "1", repo_name = "my_cc")` + "\n",
		},
		{
			dir:    "b",
			module: `bazel_dep(name = "rules_cc", version = "1")` + "\n",
		},
	}

	paths := make([]string, len(workspaces))
	for i, tc := range workspaces {
		root := filepath.Join(base, tc.dir)
		if err := os.MkdirAll(root, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "MODULE.bazel"), []byte(tc.module), 0644); err != nil {
			t.Fatal(err)
		}
		paths[i] = filepath.Join(root, "BUILD")
	}

	const src = `cc_library(name = "x")` + "\n"
	wants := []string{"@my_cc//", "@rules_cc//"}

	for _, order := range [][]int{{0, 1}, {1, 0}} {
		d := allRulesDriver(t)
		for _, i := range order {
			fixes := fixesOf(t, d, paths[i], src, "native-cc-library")
			if len(fixes) != 1 || fixes[0] == nil {
				t.Fatalf("order %v: fixes=%+v", order, fixes)
			}
			if got := applyOne(src, fixes[0]); !strings.Contains(got, wants[i]) {
				t.Fatalf("order %v file %s: got %s, want %s", order, paths[i], got, wants[i])
			}
		}
	}
}

// checkUnfixed checks that rule reports want findings in src, none with a fix.
func checkUnfixed(t *testing.T, path, src, rule string, want int) {
	t.Helper()

	fixes := fixesOf(t, allRulesDriver(t), path, src, rule)
	if len(fixes) != want {
		t.Errorf("%s: %d findings, want %d in:\n%s", rule, len(fixes), want, src)
	}

	for _, fix := range fixes {
		if fix != nil {
			t.Errorf("%s: unsafe fix of:\n%s\n%s", rule, src, applyOne(src, fix))
		}
	}
}

// In Bazel, as in every Starlark, "/" is float division and "//" is not a
// replacement for it.
func TestIntegerDivisionHasNoFix(t *testing.T) {
	const rule = "integer-division"
	sources := []string{
		"X = 1 / 2\n",
		dedent(`
			x = 1
			x /= 2
		`),
	}

	for _, src := range sources {
		checkUnfixed(t, "defs.bzl", src, rule, 1)
		for _, f := range lintWith(t, "defs.bzl", src, rule) {
			if strings.Contains(f.Message, "deprecated") || !strings.Contains(f.Message, "float") {
				t.Errorf("message = %q", f.Message)
			}
		}
	}

	for _, r := range AllRules() {
		if r.Name == rule && r.AutoFix {
			t.Error("AutoFix = true")
		}
	}
}

func TestRepositoryRuleBindingCollisionWithholdsFix(t *testing.T) {
	collisions := []struct {
		name string
		rule string
		src  string
	}{
		{
			name: "http_archive wrapper macro",
			rule: "http-archive",
			src: dedent(`
				def http_archive(name, **kwargs):
				    native.http_archive(name = name, **kwargs)
			`),
		},
		{
			name: "parameter shadows native",
			rule: "http-archive",
			src: dedent(`
				def f(native):
				    native.http_archive(name = "x")
			`),
		},
		{
			name: "git_repository loaded from third_party",
			rule: "git-repository",
			src: dedent(`
				load("//third_party:repo.bzl", "git_repository")

				def f():
				    git_repository(name = "x")
				    native.git_repository(name = "y")
			`),
		},
		{
			name: "http_archive aliased to http_file",
			rule: "http-archive",
			src: dedent(`
				load("@bazel_tools//tools/build_defs/repo:http.bzl", http_archive = "http_file")

				def f():
				    native.http_archive(name = "x")
			`),
		},
		{
			name: "parameter shadows loaded http_archive",
			rule: "http-archive",
			src: dedent(`
				load("@bazel_tools//tools/build_defs/repo:http.bzl", "http_archive")

				def f(http_archive):
				    native.http_archive(name = "x")
			`),
		},
		{
			name: "git_repository wrapper macro",
			rule: "git-repository",
			src: dedent(`
				def git_repository(name):
				    native.git_repository(name = name)
			`),
		},
	}

	for _, tc := range collisions {
		t.Run(tc.name, func(t *testing.T) {
			checkUnfixed(t, "defs.bzl", tc.src, tc.rule, 1)
		})
	}

	safe := dedent(`
		def f():
		    native.http_archive(name = "x")
	`)
	if fixes := fixesOf(t, allRulesDriver(t), "defs.bzl", safe, "http-archive"); len(fixes) != 1 || fixes[0] == nil {
		t.Errorf("safe fix withheld: %v", fixes)
	}
}

// The name a load takes from another file, and the name of a keyword
// argument, do not use the global of that name.
func TestLoadedAndKeywordNamesAreNotUses(t *testing.T) {
	tests := []struct {
		rule string
		src  string
		want int
	}{
		{
			rule: "native-cc-info",
			src: dedent(`
				load("@rules_cc//cc/common:cc_info.bzl", MyInfo = "CcInfo")

				X = MyInfo
			`),
			want: 0,
		},
		{
			rule: "native-java-info",
			src: dedent(`
				load(":x.bzl", MyInfo = "JavaInfo")

				X = MyInfo
			`),
			want: 0,
		},
		{
			rule: "native-cc-common",
			src: dedent(`
				load(":x.bzl", my_common = "cc_common")

				X = my_common
			`),
			want: 0,
		},
		{
			rule: "native-java-common",
			src: dedent(`
				load(":x.bzl", my_common = "java_common")

				X = my_common
			`),
			want: 0,
		},
		{
			rule: "package-name",
			src: dedent(`
				load(":x.bzl", _P = "PACKAGE_NAME")

				X = _P
			`),
			want: 0,
		},
		{
			rule: "repository-name",
			src: dedent(`
				load(":x.bzl", _R = "REPOSITORY_NAME")

				X = _R
			`),
			want: 0,
		},
		{
			rule: "package-name",
			src:  "X = f(PACKAGE_NAME = 2)\n",
			want: 0,
		},
		{
			rule: "repository-name",
			src:  "X = f(REPOSITORY_NAME = 2)\n",
			want: 0,
		},
		{
			rule: "package-name",
			src:  "X = f(PACKAGE_NAME = PACKAGE_NAME)\n",
			want: 1,
		},
	}

	for _, tc := range tests {
		if got := len(fixesOf(t, allRulesDriver(t), "defs.bzl", tc.src, tc.rule)); got != tc.want {
			t.Errorf("%s: %d findings, want %d in:\n%s", tc.rule, got, tc.want, tc.src)
		}
	}

	const src = "X = f(PACKAGE_NAME = PACKAGE_NAME)\n"
	if got, want := fixOne(t, "defs.bzl", src, "package-name"), "X = f(PACKAGE_NAME = native.package_name())\n"; got != want {
		t.Errorf("fixed = %q, want %q", got, want)
	}
}

// An aliased provider load must not prevent fixes for other rules in the file.
func TestAliasedProviderLoadDoesNotBlockOtherFixes(t *testing.T) {
	src := dedent(`
		load("@rules_cc//cc/common:cc_info.bzl", RulesCcInfo = "CcInfo")

		def f(d):
		    return d[RulesCcInfo], PACKAGE_NAME
	`)
	want := dedent(`
		load("@rules_cc//cc/common:cc_info.bzl", RulesCcInfo = "CcInfo")

		def f(d):
		    return d[RulesCcInfo], native.package_name()
	`)

	result, _, err := allRulesDriver(t).FixContent(context.Background(), "defs.bzl", []byte(src), 10)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want, string(result.FixedContent)); diff != "" {
		t.Errorf("fixed mismatch (-want +got):\n%s", diff)
	}
}

func TestPackageOnTopFixKeepsBindingsFirst(t *testing.T) {
	const rule = "package-on-top"

	withheld := []struct {
		name string
		path string
		src  string
	}{
		{
			name: "load appears after target and before package",
			path: "BUILD",
			src: dedent(`
				filegroup(name = "a")

				load(":v.bzl", "VIS")

				package(default_visibility = VIS)
			`),
		},
		{
			name: "local def shadows package",
			path: "defs.bzl",
			src: dedent(`
				def package(**kwargs):
				    pass

				package(name = "x")
			`),
		},
		{
			name: "if block binds visibility variable",
			path: "defs.bzl",
			src: dedent(`
				if True:
				    VIS = []

				package(default_visibility = VIS)
			`),
		},
		{
			name: "for loop binds visibility variable",
			path: "defs.bzl",
			src: dedent(`
				for VIS in [[]]:
				    pass

				package(default_visibility = VIS)
			`),
		},
		{
			name: "tuple unpacking binds visibility variable",
			path: "BUILD",
			src: dedent(`
				VIS, X = [], 1

				package(default_visibility = VIS)
			`),
		},
		{
			name: "list unpacking binds visibility variable",
			path: "BUILD",
			src: dedent(`
				[VIS] = [[]]

				package(default_visibility = VIS)
			`),
		},
	}

	for _, tc := range withheld {
		t.Run(tc.name, func(t *testing.T) {
			checkUnfixed(t, tc.path, tc.src, rule, 1)
		})
	}

	// Statements below package() do not move, so they may be of any kind, and
	// their text is not changed.
	trailing := []string{
		`load(":x.bzl", 'x')` + "\n",
		"x  =  1\n",
		"f( )  # skylint: disable=package-on-top\n",
	}
	for _, after := range trailing {
		src := dedent(`
			filegroup(name = "a")

			package(default_visibility = [])

		`) + after
		want := dedent(`
			package(default_visibility = [])

			filegroup(name = "a")

		`) + after

		got := fixOne(t, "BUILD", src, rule)
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("fixed mismatch (-want +got):\n%s", diff)
		}
	}

	// A load above the first rule stays above package().
	src := dedent(`
		load(":v.bzl", "VIS")

		filegroup(name = "a")

		package(default_visibility = VIS)
	`)
	want := dedent(`
		load(":v.bzl", "VIS")

		package(default_visibility = VIS)

		filegroup(name = "a")
	`)
	if diff := cmp.Diff(want, fixOne(t, "BUILD", src, rule)); diff != "" {
		t.Errorf("fixed mismatch (-want +got):\n%s", diff)
	}
}

// A fix that adds native.package_name(), or edits an attr call, relies on the
// built-in module of that name.
func TestShadowedModuleWithholdsFix(t *testing.T) {
	tests := []struct {
		rule string
		src  string
	}{
		{
			rule: "package-name",
			src: dedent(`
				def f(native):
				    return PACKAGE_NAME
			`),
		},
		{
			rule: "package-name",
			src: dedent(`
				load(":x.bzl", "native")

				X = PACKAGE_NAME
			`),
		},
		{
			rule: "repository-name",
			src: dedent(`
				def native():
				    return REPOSITORY_NAME
			`),
		},
		{
			rule: "attr-cfg",
			src: dedent(`
				def f(attr):
				    return attr.label(cfg = "host")
			`),
		},
		{
			rule: "attr-non-empty",
			src:  "X = [attr.items(non_empty = True) for attr in Y]\n",
		},
		{
			rule: "attr-single-file",
			src: dedent(`
				load(":x.bzl", "attr")

				X = attr.file(single_file = True)
			`),
		},
		{
			rule: "output-group",
			src: dedent(`
				def f(ctx, OutputGroupInfo):
				    return ctx.attr.dep.output_group
			`),
		},
		{
			rule: "output-group",
			src: dedent(`
				load(":x.bzl", OutputGroupInfo = "Mine")

				def f(ctx):
				    return ctx.attr.dep.output_group
			`),
		},
		{
			rule: "package-name",
			src:  "X = [PACKAGE_NAME for a, (native, b) in Y]\n",
		},
		{
			rule: "package-name",
			src:  "X = lambda a, *native: PACKAGE_NAME\n",
		},
		{
			rule: "package-name",
			src: dedent(`
				def f():
				    def native():
				        pass
				    return PACKAGE_NAME
			`),
		},
		{
			rule: "package-name",
			src: dedent(`
				def f():
				    for native in Y:
				        pass
				    return PACKAGE_NAME
			`),
		},
		{
			rule: "package-name",
			src: dedent(`
				(native) = Z
				X = PACKAGE_NAME
			`),
		},
	}

	for _, tc := range tests {
		checkUnfixed(t, "defs.bzl", tc.src, tc.rule, 1)
	}
}

// Uses of a name, unlike bindings, do not make a fix unsafe. They are common:
// the first pass of a fix adds them, together with the load they need.
func TestNamesInUseAreNotCollisions(t *testing.T) {
	tests := []struct {
		name string
		rule string
		path string
		src  string
		want string
	}{
		{
			name: "two http_archive calls in one function",
			rule: "http-archive",
			path: "defs.bzl",
			src: dedent(`
				def f():
				    native.http_archive(name = "a")
				    native.http_archive(name = "b")
			`),
			want: dedent(`
				load("@bazel_tools//tools/build_defs/repo:http.bzl", "http_archive")

				def f():
				    http_archive(name = "a")
				    http_archive(name = "b")
			`),
		},
		{
			name: "http_archive calls across two functions",
			rule: "http-archive",
			path: "defs.bzl",
			src: dedent(`
				def f():
				    native.http_archive(name = "a")

				def g():
				    native.http_archive(name = "b")
			`),
			want: dedent(`
				load("@bazel_tools//tools/build_defs/repo:http.bzl", "http_archive")

				def f():
				    http_archive(name = "a")

				def g():
				    http_archive(name = "b")
			`),
		},
		{
			name: "http_archive already loaded",
			rule: "http-archive",
			path: "defs.bzl",
			src: dedent(`
				load("@bazel_tools//tools/build_defs/repo:http.bzl", "http_archive")

				def f():
				    native.http_archive(name = "a")
			`),
			want: dedent(`
				load("@bazel_tools//tools/build_defs/repo:http.bzl", "http_archive")

				def f():
				    http_archive(name = "a")
			`),
		},
		{
			name: "two git repository rules in one function",
			rule: "git-repository",
			path: "defs.bzl",
			src: dedent(`
				def f():
				    native.git_repository(name = "a")
				    native.new_git_repository(name = "b")
			`),
			want: dedent(`
				load("@bazel_tools//tools/build_defs/repo:git.bzl", "git_repository", "new_git_repository")

				def f():
				    git_repository(name = "a")
				    new_git_repository(name = "b")
			`),
		},
		{
			name: "two native cc_library calls",
			rule: "native-cc-library",
			path: "defs.bzl",
			src: dedent(`
				def f():
				    native.cc_library(name = "a")
				    native.cc_library(name = "b")
			`),
			want: dedent(`
				load("@rules_cc//cc:cc_library.bzl", "cc_library")

				def f():
				    cc_library(name = "a")
				    cc_library(name = "b")
			`),
		},
		{
			name: "aliased http_archive load adds unaliased symbol",
			rule: "http-archive",
			path: "defs.bzl",
			src: dedent(`
				load("@bazel_tools//tools/build_defs/repo:http.bzl", _http = "http_archive")

				def f():
				    _http(name = "a")
				    native.http_archive(name = "b")
			`),
			want: dedent(`
				load("@bazel_tools//tools/build_defs/repo:http.bzl", _http = "http_archive", "http_archive")

				def f():
				    _http(name = "a")
				    http_archive(name = "b")
			`),
		},
		{
			name: "mixed bare and native cc_library calls",
			rule: "native-cc-library",
			path: "defs.bzl",
			src: dedent(`
				def f():
				    cc_library(name = "a")
				    native.cc_library(name = "b")
			`),
			want: dedent(`
				load("@rules_cc//cc:cc_library.bzl", "cc_library")

				def f():
				    cc_library(name = "a")
				    cc_library(name = "b")
			`),
		},
		{
			name: "multiple python native calls",
			rule: "native-py",
			path: "defs.bzl",
			src: dedent(`
				def f():
				    native.py_library(name = "a")
				    native.py_test(name = "b")
				    native.py_library(name = "c")
			`),
			want: dedent(`
				load("@rules_python//python:defs.bzl", "py_library", "py_test")

				def f():
				    py_library(name = "a")
				    py_test(name = "b")
				    py_library(name = "c")
			`),
		},
		{
			// The apparent repository name differs from the one buildtools uses.
			name: "native proto_library calls with apparent repo name",
			rule: "native-proto",
			path: "defs.bzl",
			src: dedent(`
				def f():
				    native.proto_library(name = "a")
				    native.proto_library(name = "b")
			`),
			want: dedent(`
				load("@com_google_protobuf//bazel:proto_library.bzl", "proto_library")

				def f():
				    proto_library(name = "a")
				    proto_library(name = "b")
			`),
		},
		{
			name: "native glob alongside bare glob in BUILD",
			rule: "native-build",
			path: "BUILD",
			src: dedent(`
				filegroup(
				    name = "a",
				    srcs = native.glob(["a"]) + glob(["b"]),
				)
			`),
			want: dedent(`
				filegroup(
				    name = "a",
				    srcs = glob(["a"]) + glob(["b"]),
				)
			`),
		},
		{
			name: "output_group alongside OutputGroupInfo index",
			rule: "output-group",
			path: "defs.bzl",
			src: dedent(`
				def f(ctx):
				    return [ctx.attr.a.output_group, ctx.attr.b.output_group, ctx.attr.c[OutputGroupInfo]]
			`),
			want: dedent(`
				def f(ctx):
				    return [ctx.attr.a[OutputGroupInfo], ctx.attr.b[OutputGroupInfo], ctx.attr.c[OutputGroupInfo]]
			`),
		},
		{
			name: "native keyword argument does not shadow native module",
			rule: "package-name",
			path: "defs.bzl",
			src:  "X = f(native = 1) + PACKAGE_NAME\n",
			want: "X = f(native = 1) + native.package_name()\n",
		},
		{
			name: "passing native as value does not shadow native module",
			rule: "package-name",
			path: "defs.bzl",
			src:  "X = f(native) + PACKAGE_NAME\n",
			want: "X = f(native) + native.package_name()\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir()) // no MODULE.bazel

			got := fixAll(t, tc.path, tc.src, tc.rule)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("%s mismatch (-want +got):\n%s", tc.rule, diff)
			}
		})
	}
}

// fixAll fixes src with one rule until nothing changes, as skylint --fix does.
func fixAll(t *testing.T, path, src, rule string) string {
	t.Helper()

	registry := linter.NewRegistry()
	if err := registry.Register(AllRules()...); err != nil {
		t.Fatal(err)
	}
	if err := registry.Disable("all"); err != nil {
		t.Fatal(err)
	}
	if err := registry.Enable(rule); err != nil {
		t.Fatal(err)
	}

	result, _, err := linter.NewDriver(registry).FixContent(context.Background(), path, []byte(src), 10)
	if err != nil {
		t.Fatal(err)
	}
	return string(result.FixedContent)
}

func TestLambdaParametersAreAScope(t *testing.T) {
	tests := []struct {
		rule string
		src  string
		want string
	}{
		{
			rule: "package-name",
			src:  "F = lambda PACKAGE_NAME: PACKAGE_NAME.x\n",
		},
		{
			rule: "package-name",
			src:  "F = lambda PACKAGE_NAME: [lambda y: PACKAGE_NAME + y for y in PACKAGE_NAME]\n",
		},
		{
			rule: "package-name",
			src:  "F = lambda *PACKAGE_NAME: PACKAGE_NAME\n",
		},
		{
			rule: "repository-name",
			src:  "F = lambda x, **REPOSITORY_NAME: REPOSITORY_NAME\n",
		},
		{
			rule: "native-java-info",
			src:  "F = lambda JavaInfo: JavaInfo.x\n",
		},
		{
			rule: "native-cc-library",
			src:  `F = lambda cc_library: cc_library(name = "x")` + "\n",
		},
		{
			rule: "http-archive",
			src:  `F = lambda http_archive: http_archive(name = "x")` + "\n",
		},
		// A default is evaluated outside of the lambda, the rest of it inside.
		{
			rule: "package-name",
			src:  "F = lambda PACKAGE_NAME = PACKAGE_NAME: PACKAGE_NAME\n",
			want: "F = lambda PACKAGE_NAME = native.package_name(): PACKAGE_NAME\n",
		},
		{
			rule: "package-name",
			src:  "F = lambda PACKAGE_NAME: lambda x = PACKAGE_NAME: x\n",
		},
		{
			rule: "package-name",
			src:  "F = lambda x: PACKAGE_NAME + x\n",
			want: "F = lambda x: native.package_name() + x\n",
		},
		{
			rule: "package-name",
			src:  "F = [lambda PACKAGE_NAME: PACKAGE_NAME, PACKAGE_NAME]\n",
			want: "F = [lambda PACKAGE_NAME: PACKAGE_NAME, native.package_name()]\n",
		},
	}

	for _, tc := range tests {
		want, findings := tc.want, 1
		if want == "" {
			want, findings = tc.src, 0
		}

		if got := len(lintWith(t, "defs.bzl", tc.src, tc.rule)); got != findings {
			t.Errorf("%s: %d findings, want %d in:\n%s", tc.rule, got, findings, tc.src)
		}
		if diff := cmp.Diff(want, fixAll(t, "defs.bzl", tc.src, tc.rule)); diff != "" {
			t.Errorf("%s fixed mismatch (-want +got):\n%s", tc.rule, diff)
		}
	}
}

// The arguments decide which new API replaces a ctx call. The finding stays,
// without a fix, when they do not say.
func TestCtxActionsFixNeedsKnownArguments(t *testing.T) {
	const rule = "ctx-actions"
	tests := []struct {
		call string
		want string
	}{
		{
			call: `new_file("a")`,
			want: `actions.declare_file("a")`,
		},
		{
			call: `new_file(filename = "a")`,
			want: `actions.declare_file(filename = "a")`,
		},
		{
			call: `new_file(x, "a")`,
			want: `actions.declare_file("a", sibling = x)`,
		},
		{
			call: `new_file(x, filename = "a")`,
			want: `actions.declare_file("a", sibling = x)`,
		},
		{
			call: `new_file(sibling_file = x, filename = "a")`,
			want: `actions.declare_file("a", sibling = x)`,
		},
		{
			call: `new_file(filename = "a", sibling_file = x)`,
			want: "",
		},
		{
			call: `new_file(ctx.bin_dir, "a")`,
			want: "",
		},
		{
			call: `new_file(ctx.configuration.genfiles_dir, "a")`,
			want: "",
		},
		{
			call: `new_file(*args)`,
			want: "",
		},
		{
			call: `new_file(**kw)`,
			want: "",
		},
		{
			call: `new_file(x, *args)`,
			want: "",
		},
		{
			call: `new_file("a", **kw)`,
			want: "",
		},
		{
			call: `action(**kw)`,
			want: "",
		},
		{
			call: `action(outputs = [x], **kw)`,
			want: "",
		},
		{
			call: `action(command = "a", **kw)`,
			want: `actions.run_shell(command = "a", **kw)`,
		},
		{
			call: `action(executable = x, **kw)`,
			want: `actions.run(executable = x, **kw)`,
		},
		{
			call: `action(executable = x)`,
			want: `actions.run(executable = x)`,
		},
		{
			call: `file_action(x, "a", **kw)`,
			want: "",
		},
		{
			call: `file_action(x, "a", executable = True, **kw)`,
			want: `actions.write(x, "a", is_executable = True, **kw)`,
		},
		{
			call: `template_action(**kw)`,
			want: "",
		},
		{
			call: `template_action(output = x)`,
			want: `actions.expand_template(output = x)`,
		},
		{
			call: `empty_action(**kw)`,
			want: `actions.do_nothing(**kw)`,
		},
		{
			call: `experimental_new_directory(**kw)`,
			want: `actions.declare_directory(**kw)`,
		},
	}

	template := dedent(`
		def f(ctx, x, *args, **kw):
		    ctx.%s
	`)
	for _, tc := range tests {
		src := fmt.Sprintf(template, tc.call)
		if tc.want == "" {
			checkUnfixed(t, "defs.bzl", src, rule, 1)
			continue
		}

		want := fmt.Sprintf(template, tc.want)
		if diff := cmp.Diff(want, fixAll(t, "defs.bzl", src, rule)); diff != "" {
			t.Errorf("fixed mismatch for %s (-want +got):\n%s", tc.call, diff)
		}
	}

	src := dedent(`
		def f(**kw):
		    return attr.label(single_file = True, **kw)
	`)
	checkUnfixed(t, "defs.bzl", src, "attr-single-file", 1)
}
