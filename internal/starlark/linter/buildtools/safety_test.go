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

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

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

// Review finding 1: attr-cfg shifts the arguments of the parsed call in
// place while detecting cfg = "data". With a shared tree, a later fix wrote
// the damage into the file.
func TestCheckDamageDoesNotReachOtherFixes(t *testing.T) {
	const src = "X = attr.label_list(non_empty = True, cfg = \"data\", allow_files = True)\n"
	d := allRulesDriver(t)
	for i := 0; i < 30; i++ {
		fixes := fixesOf(t, d, "defs.bzl", src, "attr-non-empty")
		if len(fixes) != 1 || fixes[0] == nil {
			t.Fatalf("run %d: attr-non-empty fixes = %v, want one", i, fixes)
		}
		got := applyOne(src, fixes[0])
		want := "X = attr.label_list(allow_empty = False, cfg = \"data\", allow_files = True)\n"
		if got != want {
			t.Fatalf("run %d: attr-non-empty fix gave\n%s\nwant\n%s", i, got, want)
		}
		for _, r := range fixesOf(t, d, "defs.bzl", src, "attr-cfg") {
			if r == nil {
				t.Fatal("attr-cfg fix missing")
			}
			got := applyOne(src, r)
			want := "X = attr.label_list(non_empty = True, allow_files = True)\n"
			if got != want {
				t.Fatalf("run %d: attr-cfg fix gave\n%s\nwant\n%s", i, got, want)
			}
		}
	}
	if got, want := fixToFixedPoint(t, d, "defs.bzl", src, 5),
		"X = attr.label_list(allow_empty = False, allow_files = True)\n"; !strings.HasSuffix(got, want) {
		t.Errorf("fixed point =\n%s\nwant suffix\n%s", got, want)
	}
	// With cfg last nothing shifts, and attr-cfg's own fix is offered.
	last := "X = attr.label_list(allow_files = True, cfg = \"data\")\n"
	fixes := fixesOf(t, d, "defs.bzl", last, "attr-cfg")
	if len(fixes) != 1 || fixes[0] == nil {
		t.Fatalf("attr-cfg fixes = %v, want one", fixes)
	}
	if got, want := applyOne(last, fixes[0]), "X = attr.label_list(allow_files = True)\n"; got != want {
		t.Errorf("attr-cfg fix =\n%s\nwant\n%s", got, want)
	}
}

func TestAttrCfgRepairsMultipleCalls(t *testing.T) {
	src := "X = rule(attrs = {\"a\": attr.label(cfg = \"data\", mandatory = True), \"b\": attr.label(cfg = \"data\", allow_files = True)})\n"
	got := fixToFixedPoint(t, allRulesDriver(t), "defs.bzl", src, 10)
	if strings.Contains(got, "cfg = \"data\"") || !strings.Contains(got, "mandatory = True") || !strings.Contains(got, "allow_files = True") {
		t.Fatalf("fix lost arguments or retained cfg:\n%s", got)
	}
}

// Issues #386 and #413: the text around a removed cfg argument keeps its value.
func TestAttrCfgFixKeepsOtherArguments(t *testing.T) {
	const src = "x = attr.label(cfg = \"data\", default = not not a in b, doc = 'é')\n"
	const want = "x = attr.label(default = not not a in b, doc = \"é\")\n"
	if got := fixOne(t, "defs.bzl", src, "attr-cfg"); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// Review finding 2: removing an unused load deleted the comments attached
// above it, such as a licence header or a suppression comment.
func TestFixNeverDeletesComments(t *testing.T) {
	d := allRulesDriver(t)
	tests := []struct {
		name, path, src, rule, want string
	}{
		{
			name: "licence header above an unused load",
			path: "BUILD",
			src: "# Copyright 2026 Example Authors\n" +
				"# SPDX-License-Identifier: Apache-2.0\n" +
				"load(\"//x:y.bzl\", \"unused\")\n\nX = 1\n",
			rule: "load",
			want: "# Copyright 2026 Example Authors\n" +
				"# SPDX-License-Identifier: Apache-2.0\n\nX = 1\n",
		},
		{
			// Kept above the next statement, the directive could change what
			// is suppressed there, so the fix is withheld.
			name: "suppression comment for another rule above an unused load",
			path: "BUILD",
			src:  "# skylint: disable=print\nload(\"//x:y.bzl\", \"unused\")\n\nX = 1\n",
			rule: "load",
			want: "", // withheld
		},
		{
			name: "comment on an argument the fix removes",
			path: "defs.bzl",
			src: "x = attr.label(\n" +
				"    allow_files = [\".txt\"],  # TODO: more types\n" +
				"    single_file = True,\n" +
				")\n",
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
			if got := applyOne(tt.src, fixes[0]); got != tt.want {
				t.Errorf("fixed =\n%q\nwant\n%q", got, tt.want)
			}
		})
	}
}

// Review finding 3 (#178): one load insertion shared by several findings
// was applied once per finding.
func TestSharedLoadInsertedOnce(t *testing.T) {
	src := "cc_library(name = \"a\")\n\ncc_library(name = \"b\")\n\ncc_library(name = \"c\")\n\n" +
		"cc_test(name = \"t1\")\n\ncc_test(name = \"t2\")\n"
	d := allRulesDriver(t)
	got := fixToFixedPoint(t, d, "BUILD", src, 5)
	for _, load := range []string{
		"load(\"@rules_cc//cc:cc_library.bzl\", \"cc_library\")",
		"load(\"@rules_cc//cc:cc_test.bzl\", \"cc_test\")",
	} {
		if n := strings.Count(got, load); n != 1 {
			t.Errorf("%s appears %d times in\n%s", load, n, got)
		}
	}
	// Follow-up review C: the two different load insertions at one offset
	// are merged in sorted order in the first pass; a second pass changes
	// nothing.
	first, applied := fixPass(t, d, "BUILD", src)
	want := "load(\"@rules_cc//cc:cc_library.bzl\", \"cc_library\")\n" +
		"load(\"@rules_cc//cc:cc_test.bzl\", \"cc_test\")\n\n" + src
	if first != want || applied != 2 {
		t.Errorf("first pass applied %d fixes:\n%s\nwant\n%s", applied, first, want)
	}
	formatted, err := formatter.Format([]byte(first), "BUILD", filekind.KindBUILD)
	if err != nil || string(formatted) != first {
		t.Errorf("formatter changed fixed result: %v\n%s", err, formatted)
	}

	if second, applied := fixPass(t, d, "BUILD", first); applied != 0 {
		t.Errorf("second pass applied %d fixes:\n%s", applied, second)
	}
}

// Follow-up review A: deleting a statement keeps its leading comments, which
// then precede the next statement. A suppression directive among them would
// start suppressing that statement, so such a fix is withheld; ordinary
// comments are kept and separated from the next statement by a blank line.
func TestDeletionDoesNotMoveCommentsOntoNextStatement(t *testing.T) {
	d := allRulesDriver(t)
	for _, directive := range []string{"# skylint: disable=print", "# buildifier: disable=print", "# buildozer: disable=print"} {
		src := "\"\"\"D.\"\"\"\n\n" + directive + "\nload(\"//x:y.bzl\", \"unused\")\nprint(1)\n"
		fixes := fixesOf(t, d, "defs.bzl", src, "load")
		if len(fixes) != 1 || fixes[0] != nil {
			t.Errorf("%s: load fixes = %v, want one withheld", directive, fixes)
		}
		if len(fixesOf(t, d, "defs.bzl", src, "print")) != 1 {
			t.Errorf("%s: print is not reported", directive)
		}
	}
	src := "\"\"\"D.\"\"\"\n\n# About the load.\nload(\"//x:y.bzl\", \"unused\")\nprint(1)\n"
	fixes := fixesOf(t, d, "defs.bzl", src, "load")
	if len(fixes) != 1 || fixes[0] == nil {
		t.Fatalf("load fixes = %v, want one", fixes)
	}
	if got, want := applyOne(src, fixes[0]), "\"\"\"D.\"\"\"\n\n# About the load.\n\nprint(1)\n"; got != want {
		t.Errorf("fixed =\n%q\nwant\n%q", got, want)
	}
}

// Review finding 4: an unused-load removal and a native.* rewrite that
// starts using the same symbol must not be applied in one pass, or a single
// --fix run leaves cc_library undefined.
func TestLoadRemovalKeptWhenNativeRewriteNeedsIt(t *testing.T) {
	src := "\"\"\"Macros.\"\"\"\n\n" +
		"load(\"@rules_cc//cc:cc_library.bzl\", \"cc_library\")\n\n" +
		"def m(name):\n    native.cc_library(name = name)\n"
	const load = "load(\"@rules_cc//cc:cc_library.bzl\", \"cc_library\")"
	d := allRulesDriver(t)
	once, _ := fixPass(t, d, "defs.bzl", src)
	if !strings.Contains(once, "native.cc_library") && !strings.Contains(once, load) {
		t.Errorf("one --fix pass leaves cc_library undefined:\n%s", once)
	}
	got := fixToFixedPoint(t, d, "defs.bzl", src, 5)
	if want := strings.Replace(src, "native.cc_library", "cc_library", 1); got != want {
		t.Errorf("fixed point =\n%s\nwant\n%s", got, want)
	}
}

// Review finding 5: rule order and conflict winners came from map
// iteration, so --fix output changed between runs.
func TestFixOutputIsDeterministic(t *testing.T) {
	src := "load(\":b.bzl\", \"b\", \"unused_b\")\n\n" +
		"x = attr.label_list(non_empty = True, cfg = \"data\", single_file = True)\n\n" +
		"y = {\"b\": 1, \"a\": 2}\n\nz = 5 / 2\n"
	var first string
	for i := 0; i < 50; i++ {
		got := fixToFixedPoint(t, allRulesDriver(t), "defs.bzl", src, 6)
		if i == 0 {
			first = got
		} else if got != first {
			t.Fatalf("run %d differs:\n%s\nfirst run:\n%s", i, got, first)
		}
	}
}

// Review finding 6: a native.* fix in a macro joined the load insertion and
// the call rewrite into one edit that reformatted the statements between.
func TestFixDoesNotReformatStatementsBetweenChanges(t *testing.T) {
	src := "\"\"\"Macros.\"\"\"\n\n" +
		"load(\"//x:y.bzl\",   \"z\")\n\n" +
		"A = [1,2,   3]\n\n" +
		"def m():\n    z()\n    native.cc_library(name = \"x\")\n"
	d := allRulesDriver(t)
	for _, r := range fixesOf(t, d, "defs.bzl", src, "native-cc-library") {
		if r == nil {
			continue
		}
		got := applyOne(src, r)
		for _, keep := range []string{"load(\"//x:y.bzl\",   \"z\")", "A = [1,2,   3]"} {
			if !strings.Contains(got, keep) {
				t.Errorf("fix reformatted %q:\n%s", keep, got)
			}
		}
	}
}

// Review finding 7: cost grew quadratically with the number of findings.
// The work is checked by counting parses and fix computations, which do not
// depend on the machine, and by comparing the scaling of many small inputs
// against one large input of the same total size. Both sides share any host
// load, so a busy machine does not trip a fixed wall-clock limit while a
// quadratic regression still stands out.
func TestManyFindingsStayFast(t *testing.T) {
	buildInput := func(n int) []byte {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "cc_library(name = \"l%d\")\n\n", i)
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
	t.Errorf("%d inputs of size %d took %v, one of size %d took %v: %.1f times as long, want at most %d",
		factor, small, smallTime, factor*small, largeTime, ratio, maxRatio)
}

// Follow-up review E: a check that edits a name in place, without touching
// an expression slot, must not leak the edit into a later check's findings.
func TestTreeReuseSeesInPlaceEdits(t *testing.T) {
	src := []byte("cc_library(name = \"x\")\n")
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

// Review finding 8: a fix must not edit a line where its rule is suppressed.
func TestFixDoesNotEditSuppressedLines(t *testing.T) {
	d := allRulesDriver(t)
	// The fix moves the filegroup, whose line suppresses package-on-top.
	src := "filegroup(name = \"x\")  # skylint: disable=package-on-top\n\n" +
		"package(default_visibility = [\"//visibility:public\"])\n"
	for _, r := range fixesOf(t, d, "BUILD", src, "package-on-top") {
		if r != nil {
			t.Errorf("package-on-top fix moves a suppressed line:\n%s", applyOne(src, r))
		}
	}
	for _, comment := range []string{"# skylint: disable=load", "# buildifier: disable=load"} {
		src := "load(\n    \":a.bzl\",\n    \"a\",\n    \"b\",  " + comment + "\n)\n\nX = 1\n"
		for _, r := range fixesOf(t, d, "BUILD", src, "load") {
			if r != nil {
				t.Errorf("%s: fix offered over the suppressed line:\n%s", comment, applyOne(src, r))
			}
		}
	}
}

// Review finding 9: layout damage around a removed load and a re-indented
// docstring.
func TestFixLayout(t *testing.T) {
	d := allRulesDriver(t)
	src := "load(\":a.bzl\", \"a\")\nload(\":b.bzl\", \"unused\")\n\nX = a()\n"
	fixes := fixesOf(t, d, "BUILD", src, "load")
	if len(fixes) != 1 || fixes[0] == nil {
		t.Fatalf("load fixes = %v", fixes)
	}
	if got, want := applyOne(src, fixes[0]), "load(\":a.bzl\", \"a\")\n\nX = a()\n"; got != want {
		t.Errorf("removing the last load =\n%q\nwant\n%q", got, want)
	}

	src = "def f():\n  \"\"\"Doc.\n\n  More.\n  \"\"\"\n  return attr.label_list(non_empty = True)\n"
	for _, r := range fixesOf(t, d, "defs.bzl", src, "attr-non-empty") {
		if r == nil {
			continue
		}
		got := applyOne(src, r)
		if !strings.Contains(got, "  \"\"\"Doc.\n") || strings.Contains(got, "    \"\"\"Doc.") {
			t.Errorf("docstring re-indented only on its first line:\n%s", got)
		}
	}
}

// typicalFiles have the size and content of common Bazel files. Default rules
// find nothing in them.
func typicalFiles() map[string]string {
	var bzl, pkg strings.Builder
	bzl.WriteString("\"\"\"Rules for packages.\"\"\"\n\nload(\"//lib:paths.bzl\", \"paths\")\n")
	pkg.WriteString("load(\"//rules:pkg.bzl\", \"pkg_library\")\n\npackage(default_visibility = [\"//visibility:public\"])\n")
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
	return map[string]string{"rules/pkg.bzl": bzl.String(), "lib/BUILD": pkg.String()}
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
		for i := 0; i < n; i++ {
			fmt.Fprintf(&src, "cc_library(name = \"l%d\")\n\n", i)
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
		if g != want[i%len(sources)] {
			t.Errorf("concurrent result %d =\n%s\nwant\n%s", i, g, want[i%len(sources)])
		}
	}
}

type ops struct{ checks, parses, compares, fixes int64 }

func opCounts() ops {
	return ops{stats.checks.Load(), stats.parses.Load(), stats.compares.Load(), stats.fixes.Load()}
}

func (a ops) minus(b ops) ops {
	return ops{a.checks - b.checks, a.parses - b.parses, a.compares - b.compares, a.fixes - b.fixes}
}

func TestTrimCommonKeepsCRLFBoundaries(t *testing.T) {
	for _, tc := range []struct{ old, replacement string }{{"a\r\nb", "a\rX\nb"}, {"a\r\nb", "aX\nb"}, {"a\r\nb", "a\rXb"}} {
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
	src := []byte("load(\"//x:y.bzl\", \"x\")  # skylint: disable=synthetic\n\nx\n")
	original, err := build.ParseDefault("x.bzl", src)
	if err != nil {
		t.Fatal(err)
	}
	check := func(tree *build.File) []*warn.LinterFinding {
		replacement, err := build.ParseDefault("x.bzl", []byte("load(\"//x:y.bzl\", \"x\", \"y\")  # skylint: disable=synthetic\n"))
		if err != nil {
			t.Fatal(err)
		}
		return []*warn.LinterFinding{{Message: "test", Start: build.Position{Line: 3, LineRune: 1}, Replacement: []warn.LinterReplacement{{Old: &tree.Stmt[0], New: replacement.Stmt[0]}}}}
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
	for _, tc := range []struct{ rule, src string }{
		{"attr-non-empty", "X = attr.label_list(non_empty = required)\n"},
		{"attr-non-empty", "X = attr.label_list(non_empty = a if c else b)\n"},
		{"attr-single-file", "X = attr.label(allow_files = [\".txt\"], single_file = flag)\n"},
	} {
		t.Run(tc.src, func(t *testing.T) {
			fixes := fixesOf(t, allRulesDriver(t), "defs.bzl", tc.src, tc.rule)
			if len(fixes) != 1 || fixes[0] != nil {
				t.Fatalf("expected one finding without a fix; got %v", fixes)
			}
		})
	}
}

func TestSkylarkTextUnsafeFixesAreWithheld(t *testing.T) {
	for _, tc := range []struct{ rule, src string }{
		{"skylark-comment", "# Skylark is Skylark, not SKYLARK skylark.\nx = 1\n"},
		{"skylark-comment", "# see github.com/bazel-skylark/foo\nx = 1\n"},
		{"skylark-docstring", "\"\"\"The Skylark API. Skylark rules; Skylark macros.\"\"\"\nx = 1\n"},
	} {
		t.Run(tc.src, func(t *testing.T) {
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
	for _, src := range []string{
		"def cc_library(name, **kwargs):\n    native.cc_library(name = name, **kwargs)\n",
		"def f(native):\n    native.cc_library(name = \"x\")\n",
		"native = x\nnative.cc_library(name = \"x\")\n",
		"load(\"//my:cc.bzl\", native = \"obj\")\nnative.cc_library(name = \"x\")\n",
		"def native():\n    pass\nnative.cc_library(name = \"x\")\n",
		"load(\"//my:cc.bzl\", \"cc_library\")\n\nnative.cc_library(name = \"x\")\n",
		"cc_library = 1\nnative.cc_library(name = \"x\")\n",
		"def f(cc_library):\n    native.cc_library(name = \"x\")\n",
	} {
		file, err := build.ParseBzl("defs.bzl", []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		findings, err := runWarning(newFileState(file, []byte(src)), "native-cc-library", buildtoolsCheck("native-cc-library", readingWith(func(string) ([]byte, error) { return nil, fmt.Errorf("not found") })))
		if err != nil {
			t.Fatal(err)
		}
		if len(findings) == 0 {
			t.Fatalf("missing warning for %s", src)
		}
		for _, f := range findings {
			if f.Replacement != nil {
				t.Fatalf("unsafe fix for %s: %+v", src, f.Replacement)
			}
		}
	}
}

func TestProviderKeywordIsNotAUse(t *testing.T) {
	for _, tc := range []struct{ rule, src string }{
		{"native-cc-info", "def f(**kw):\n    return kw\nX = f(CcInfo = 1)\n"},
		{"native-java-info", "def f(ctx):\n    return struct(JavaInfo = ctx.attr.dep[MyInfo])\n"},
	} {
		file, err := build.ParseBzl("defs.bzl", []byte(tc.src))
		if err != nil {
			t.Fatal(err)
		}
		findings, err := runWarning(newFileState(file, []byte(tc.src)), tc.rule, buildtoolsCheck(tc.rule, readingWith(func(string) ([]byte, error) { return nil, fmt.Errorf("not found") })))
		if err != nil || len(findings) != 0 {
			t.Fatalf("%s: findings=%+v err=%v", tc.rule, findings, err)
		}
	}
}

func TestUnprovenTypeAndCalleeFixesAreWithheld(t *testing.T) {
	for _, tc := range []struct{ rule, src string }{
		{"depset-iteration", "def f(files):\n    files = depset(files)\n    files = files.to_list()\n    return [x for x in files]\n"},
		{"list-append", "def f():\n    deps = select({\"//conditions:default\": []})\n    deps += [\"//b\"]\n    return deps\n"},
		{"keyword-positional-params", "def dir(root, x):\n    return root + x\nX = dir(x = 1, root = 2)\n"},
	} {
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
	module := []byte("bazel_dep(name = \"rules_cc\", version = \"0.1\", repo_name = \"my_cc\")\n")
	reader := func(path string) ([]byte, error) {
		if path == "MODULE.bazel" {
			return module, nil
		}
		return nil, os.ErrNotExist
	}
	check := func(want string) {
		t.Helper()
		src := "cc_library(name = \"x\")\n"
		file, err := build.ParseBuild("BUILD", []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		findings, err := runWarning(newFileState(file, []byte(src)), "native-cc-library", buildtoolsCheck("native-cc-library", readingWith(reader)))
		if err != nil || len(findings) != 1 || findings[0].Replacement == nil {
			t.Fatalf("findings=%+v err=%v", findings, err)
		}
		fixed := applyOne(src, findings[0].Replacement)
		if !strings.Contains(fixed, want) || !strings.Contains(findings[0].Message, want) {
			t.Fatalf("fixed=%s message=%s, want %s", fixed, findings[0].Message, want)
		}
	}
	check("@my_cc//")
	module = []byte("bazel_dep(name = \"rules_cc\", version = \"0.1\")\n")
	check("@rules_cc//")
	module = []byte("bazel_dep(name = \"rules_cc\", version = \"0.1\", repo_name = \"new_cc\")\n")
	check("@new_cc//")
}

func TestNativeRuleModuleReadFailureWithholdsFix(t *testing.T) {
	src := "cc_library(name = \"x\")\n"
	for _, readFile := range []func(string) ([]byte, error){
		func(string) ([]byte, error) { return nil, os.ErrPermission },
		func(string) ([]byte, error) { return []byte("invalid("), nil },
	} {
		file, err := build.ParseBuild("BUILD", []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		findings, err := runWarning(newFileState(file, []byte(src)), "native-cc-library", buildtoolsCheck("native-cc-library", readingWith(readFile)))
		if err != nil || len(findings) != 1 || findings[0].Replacement != nil {
			t.Fatalf("findings=%+v err=%v", findings, err)
		}
	}
}

func TestNativeRuleDoesNotDuplicateMappedLoad(t *testing.T) {
	const load = "load(\"@my_cc//cc:cc_library.bzl\", "
	readFile := func(string) ([]byte, error) {
		return []byte("bazel_dep(name = \"rules_cc\", repo_name = \"my_cc\")\n"), nil
	}
	for _, tc := range []struct{ symbols, want string }{
		{"\"cc_library\")\n", load + "\"cc_library\")\n\ndef f():\n    cc_library(name = \"x\")\n"},
		{"\"other\")\n", ""}, // the symbol is not loaded yet
		{"cc_library = \"other\")\n", ""},
		{"my_library = \"cc_library\")\n", ""},
	} {
		src := load + tc.symbols + "\ndef f():\n    native.cc_library(name = \"x\")\n"
		file, err := build.ParseBzl("defs.bzl", []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		findings, err := runWarning(newFileState(file, []byte(src)), "native-cc-library", buildtoolsCheck("native-cc-library", readingWith(readFile)))
		if err != nil || len(findings) != 1 {
			t.Fatalf("findings=%+v err=%v", findings, err)
		}
		got := ""
		if findings[0].Replacement != nil {
			got = applyOne(src, findings[0].Replacement)
		}
		if got != tc.want {
			t.Errorf("%s: fixed =\n%s\nwant\n%s", src, got, tc.want)
		}
	}
}

func TestProviderKeywordDoesNotContaminateRealUseFix(t *testing.T) {
	src := "def f(**kw):\n    return kw\nX = f(CcInfo = 1)\nY = CcInfo\n"
	file, err := build.ParseBzl("defs.bzl", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	read := func(string) ([]byte, error) { return nil, os.ErrNotExist }
	findings, err := runWarning(newFileState(file, []byte(src)), "native-cc-info", buildtoolsCheck("native-cc-info", readingWith(read)))
	if err != nil || len(findings) != 1 || findings[0].Replacement != nil {
		t.Fatalf("findings=%+v err=%v", findings, err)
	}
}

func TestNativeRuleUsesEachWorkspaceInEitherOrder(t *testing.T) {
	base := t.TempDir()
	paths := make([]string, 2)
	for i, tc := range []struct{ dir, module string }{
		{"a", "bazel_dep(name = \"rules_cc\", version = \"1\", repo_name = \"my_cc\")\n"},
		{"b", "bazel_dep(name = \"rules_cc\", version = \"1\")\n"},
	} {
		root := filepath.Join(base, tc.dir)
		if err := os.MkdirAll(root, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "MODULE.bazel"), []byte(tc.module), 0644); err != nil {
			t.Fatal(err)
		}
		paths[i] = filepath.Join(root, "BUILD")
	}
	const src = "cc_library(name = \"x\")\n"
	for _, order := range [][]int{{0, 1}, {1, 0}} {
		d := allRulesDriver(t)
		for _, i := range order {
			fixes := fixesOf(t, d, paths[i], src, "native-cc-library")
			if len(fixes) != 1 || fixes[0] == nil {
				t.Fatalf("order %v: fixes=%+v", order, fixes)
			}
			want := []string{"@my_cc//", "@rules_cc//"}[i]
			if got := applyOne(src, fixes[0]); !strings.Contains(got, want) {
				t.Fatalf("order %v file %s: got %s, want %s", order, paths[i], got, want)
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
	for _, src := range []string{"X = 1 / 2\n", "x = 1\nx /= 2\n"} {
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
	for _, tc := range []struct{ rule, src string }{
		{"http-archive", "def http_archive(name, **kwargs):\n    native.http_archive(name = name, **kwargs)\n"},
		{"http-archive", "def f(native):\n    native.http_archive(name = \"x\")\n"},
		{"git-repository", "load(\"//third_party:repo.bzl\", \"git_repository\")\n\ndef f():\n    git_repository(name = \"x\")\n    native.git_repository(name = \"y\")\n"},
		{"http-archive", "load(\"@bazel_tools//tools/build_defs/repo:http.bzl\", http_archive = \"http_file\")\n\ndef f():\n    native.http_archive(name = \"x\")\n"},
		{"http-archive", "load(\"@bazel_tools//tools/build_defs/repo:http.bzl\", \"http_archive\")\n\ndef f(http_archive):\n    native.http_archive(name = \"x\")\n"},
		{"git-repository", "def git_repository(name):\n    native.git_repository(name = name)\n"},
	} {
		checkUnfixed(t, "defs.bzl", tc.src, tc.rule, 1)
	}
	const safe = "def f():\n    native.http_archive(name = \"x\")\n"
	if fixes := fixesOf(t, allRulesDriver(t), "defs.bzl", safe, "http-archive"); len(fixes) != 1 || fixes[0] == nil {
		t.Errorf("safe fix withheld: %v", fixes)
	}
}

// The name a load takes from another file, and the name of a keyword
// argument, do not use the global of that name.
func TestLoadedAndKeywordNamesAreNotUses(t *testing.T) {
	for _, tc := range []struct {
		rule, src string
		want      int
	}{
		{"native-cc-info", "load(\"@rules_cc//cc/common:cc_info.bzl\", MyInfo = \"CcInfo\")\n\nX = MyInfo\n", 0},
		{"native-java-info", "load(\":x.bzl\", MyInfo = \"JavaInfo\")\n\nX = MyInfo\n", 0},
		{"native-cc-common", "load(\":x.bzl\", my_common = \"cc_common\")\n\nX = my_common\n", 0},
		{"native-java-common", "load(\":x.bzl\", my_common = \"java_common\")\n\nX = my_common\n", 0},
		{"package-name", "load(\":x.bzl\", _P = \"PACKAGE_NAME\")\n\nX = _P\n", 0},
		{"repository-name", "load(\":x.bzl\", _R = \"REPOSITORY_NAME\")\n\nX = _R\n", 0},
		{"package-name", "X = f(PACKAGE_NAME = 2)\n", 0},
		{"repository-name", "X = f(REPOSITORY_NAME = 2)\n", 0},
		{"package-name", "X = f(PACKAGE_NAME = PACKAGE_NAME)\n", 1},
	} {
		if got := len(fixesOf(t, allRulesDriver(t), "defs.bzl", tc.src, tc.rule)); got != tc.want {
			t.Errorf("%s: %d findings, want %d in:\n%s", tc.rule, got, tc.want, tc.src)
		}
	}
	const src = "X = f(PACKAGE_NAME = PACKAGE_NAME)\n"
	if got, want := fixOne(t, "defs.bzl", src, "package-name"), "X = f(PACKAGE_NAME = native.package_name())\n"; got != want {
		t.Errorf("fixed = %q, want %q", got, want)
	}
}

// An aliased provider load used to make --fix fail for the whole file.
func TestAliasedProviderLoadDoesNotBlockOtherFixes(t *testing.T) {
	const src = "load(\"@rules_cc//cc/common:cc_info.bzl\", RulesCcInfo = \"CcInfo\")\n\ndef f(d):\n    return d[RulesCcInfo], PACKAGE_NAME\n"
	result, _, err := allRulesDriver(t).FixContent(context.Background(), "defs.bzl", []byte(src), 10)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(result.FixedContent), strings.Replace(src, "PACKAGE_NAME", "native.package_name()", 1); got != want {
		t.Errorf("fixed =\n%s\nwant\n%s", got, want)
	}
}

func TestPackageOnTopFixKeepsBindingsFirst(t *testing.T) {
	const rule = "package-on-top"
	checkUnfixed(t, "BUILD", "filegroup(name = \"a\")\n\nload(\":v.bzl\", \"VIS\")\n\npackage(default_visibility = VIS)\n", rule, 1)
	checkUnfixed(t, "defs.bzl", "def package(**kwargs):\n    pass\n\npackage(name = \"x\")\n", rule, 1)
	checkUnfixed(t, "defs.bzl", "if True:\n    VIS = []\n\npackage(default_visibility = VIS)\n", rule, 1)
	checkUnfixed(t, "defs.bzl", "for VIS in [[]]:\n    pass\n\npackage(default_visibility = VIS)\n", rule, 1)
	checkUnfixed(t, "BUILD", "VIS, X = [], 1\n\npackage(default_visibility = VIS)\n", rule, 1)
	checkUnfixed(t, "BUILD", "[VIS] = [[]]\n\npackage(default_visibility = VIS)\n", rule, 1)
	// Statements below package() do not move, so they may be of any kind, and
	// their text is not changed.
	for _, after := range []string{"load(\":x.bzl\", 'x')\n", "x  =  1\n", "f( )  # skylint: disable=package-on-top\n"} {
		src := "filegroup(name = \"a\")\n\npackage(default_visibility = [])\n\n" + after
		want := "package(default_visibility = [])\n\nfilegroup(name = \"a\")\n\n" + after
		if got := fixOne(t, "BUILD", src, rule); got != want {
			t.Errorf("fixed =\n%s\nwant\n%s", got, want)
		}
	}
	// A load above the first rule stays above package().
	const src = "load(\":v.bzl\", \"VIS\")\n\nfilegroup(name = \"a\")\n\npackage(default_visibility = VIS)\n"
	const want = "load(\":v.bzl\", \"VIS\")\n\npackage(default_visibility = VIS)\n\nfilegroup(name = \"a\")\n"
	if got := fixOne(t, "BUILD", src, rule); got != want {
		t.Errorf("fixed =\n%s\nwant\n%s", got, want)
	}
}

// A fix that adds native.package_name(), or edits an attr call, relies on the
// built-in module of that name.
func TestShadowedModuleWithholdsFix(t *testing.T) {
	for _, tc := range []struct{ rule, src string }{
		{"package-name", "def f(native):\n    return PACKAGE_NAME\n"},
		{"package-name", "load(\":x.bzl\", \"native\")\n\nX = PACKAGE_NAME\n"},
		{"repository-name", "def native():\n    return REPOSITORY_NAME\n"},
		{"attr-cfg", "def f(attr):\n    return attr.label(cfg = \"host\")\n"},
		{"attr-non-empty", "X = [attr.items(non_empty = True) for attr in Y]\n"},
		{"attr-single-file", "load(\":x.bzl\", \"attr\")\n\nX = attr.file(single_file = True)\n"},
		{"output-group", "def f(ctx, OutputGroupInfo):\n    return ctx.attr.dep.output_group\n"},
		{"output-group", "load(\":x.bzl\", OutputGroupInfo = \"Mine\")\n\ndef f(ctx):\n    return ctx.attr.dep.output_group\n"},
		{"package-name", "X = [PACKAGE_NAME for a, (native, b) in Y]\n"},
		{"package-name", "X = lambda a, *native: PACKAGE_NAME\n"},
		{"package-name", "def f():\n    def native():\n        pass\n    return PACKAGE_NAME\n"},
		{"package-name", "def f():\n    for native in Y:\n        pass\n    return PACKAGE_NAME\n"},
		{"package-name", "(native) = Z\nX = PACKAGE_NAME\n"},
	} {
		checkUnfixed(t, "defs.bzl", tc.src, tc.rule, 1)
	}
}

// Uses of a name, unlike bindings, do not make a fix unsafe. They are common:
// the first pass of a fix adds them, together with the load they need.
func TestNamesInUseAreNotCollisions(t *testing.T) {
	const http = "load(\"@bazel_tools//tools/build_defs/repo:http.bzl\", \"http_archive\")\n\n"
	const git = "load(\"@bazel_tools//tools/build_defs/repo:git.bzl\", \"git_repository\", \"new_git_repository\")\n\n"
	const cc = "load(\"@rules_cc//cc:cc_library.bzl\", \"cc_library\")\n\n"
	const py = "load(\"@rules_python//python:defs.bzl\", \"py_library\", \"py_test\")\n\n"
	const proto = "load(\"@com_google_protobuf//bazel:proto_library.bzl\", \"proto_library\")\n\n"
	for _, tc := range []struct{ rule, path, src, want string }{
		{"http-archive", "defs.bzl", "def f():\n    native.http_archive(name = \"a\")\n    native.http_archive(name = \"b\")\n", http + "def f():\n    http_archive(name = \"a\")\n    http_archive(name = \"b\")\n"},
		{"http-archive", "defs.bzl", "def f():\n    native.http_archive(name = \"a\")\n\ndef g():\n    native.http_archive(name = \"b\")\n", http + "def f():\n    http_archive(name = \"a\")\n\ndef g():\n    http_archive(name = \"b\")\n"},
		{"http-archive", "defs.bzl", http + "def f():\n    native.http_archive(name = \"a\")\n", http + "def f():\n    http_archive(name = \"a\")\n"},
		{"git-repository", "defs.bzl", "def f():\n    native.git_repository(name = \"a\")\n    native.new_git_repository(name = \"b\")\n", git + "def f():\n    git_repository(name = \"a\")\n    new_git_repository(name = \"b\")\n"},
		{"native-cc-library", "defs.bzl", "def f():\n    native.cc_library(name = \"a\")\n    native.cc_library(name = \"b\")\n", cc + "def f():\n    cc_library(name = \"a\")\n    cc_library(name = \"b\")\n"},
		{"http-archive", "defs.bzl", strings.Replace(http, "\"http_archive\"", "_http = \"http_archive\"", 1) + "def f():\n    _http(name = \"a\")\n    native.http_archive(name = \"b\")\n", strings.Replace(http, "\"http_archive\"", "_http = \"http_archive\", \"http_archive\"", 1) + "def f():\n    _http(name = \"a\")\n    http_archive(name = \"b\")\n"},
		{"native-cc-library", "defs.bzl", "def f():\n    cc_library(name = \"a\")\n    native.cc_library(name = \"b\")\n", cc + "def f():\n    cc_library(name = \"a\")\n    cc_library(name = \"b\")\n"},
		{"native-py", "defs.bzl", "def f():\n    native.py_library(name = \"a\")\n    native.py_test(name = \"b\")\n    native.py_library(name = \"c\")\n", py + "def f():\n    py_library(name = \"a\")\n    py_test(name = \"b\")\n    py_library(name = \"c\")\n"},
		// The apparent repository name differs from the one buildtools uses.
		{"native-proto", "defs.bzl", "def f():\n    native.proto_library(name = \"a\")\n    native.proto_library(name = \"b\")\n", proto + "def f():\n    proto_library(name = \"a\")\n    proto_library(name = \"b\")\n"},
		{"native-build", "BUILD", "filegroup(\n    name = \"a\",\n    srcs = native.glob([\"a\"]) + glob([\"b\"]),\n)\n", "filegroup(\n    name = \"a\",\n    srcs = glob([\"a\"]) + glob([\"b\"]),\n)\n"},
		{"output-group", "defs.bzl", "def f(ctx):\n    return [ctx.attr.a.output_group, ctx.attr.b.output_group, ctx.attr.c[OutputGroupInfo]]\n", "def f(ctx):\n    return [ctx.attr.a[OutputGroupInfo], ctx.attr.b[OutputGroupInfo], ctx.attr.c[OutputGroupInfo]]\n"},
		{"package-name", "defs.bzl", "X = f(native = 1) + PACKAGE_NAME\n", "X = f(native = 1) + native.package_name()\n"},
		{"package-name", "defs.bzl", "X = f(native) + PACKAGE_NAME\n", "X = f(native) + native.package_name()\n"},
	} {
		t.Chdir(t.TempDir()) // no MODULE.bazel
		if got := fixAll(t, tc.path, tc.src, tc.rule); got != tc.want {
			t.Errorf("%s: fixed =\n%s\nwant\n%s", tc.rule, got, tc.want)
		}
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
	for _, tc := range []struct{ rule, src, want string }{
		{"package-name", "F = lambda PACKAGE_NAME: PACKAGE_NAME.x\n", ""},
		{"package-name", "F = lambda PACKAGE_NAME: [lambda y: PACKAGE_NAME + y for y in PACKAGE_NAME]\n", ""},
		{"package-name", "F = lambda *PACKAGE_NAME: PACKAGE_NAME\n", ""},
		{"repository-name", "F = lambda x, **REPOSITORY_NAME: REPOSITORY_NAME\n", ""},
		{"native-java-info", "F = lambda JavaInfo: JavaInfo.x\n", ""},
		{"native-cc-library", "F = lambda cc_library: cc_library(name = \"x\")\n", ""},
		{"http-archive", "F = lambda http_archive: http_archive(name = \"x\")\n", ""},
		// A default is evaluated outside of the lambda, the rest of it inside.
		{"package-name", "F = lambda PACKAGE_NAME = PACKAGE_NAME: PACKAGE_NAME\n", "F = lambda PACKAGE_NAME = native.package_name(): PACKAGE_NAME\n"},
		{"package-name", "F = lambda PACKAGE_NAME: lambda x = PACKAGE_NAME: x\n", ""},
		{"package-name", "F = lambda x: PACKAGE_NAME + x\n", "F = lambda x: native.package_name() + x\n"},
		{"package-name", "F = [lambda PACKAGE_NAME: PACKAGE_NAME, PACKAGE_NAME]\n", "F = [lambda PACKAGE_NAME: PACKAGE_NAME, native.package_name()]\n"},
	} {
		want, findings := tc.want, 1
		if want == "" {
			want, findings = tc.src, 0
		}
		if got := len(lintWith(t, "defs.bzl", tc.src, tc.rule)); got != findings {
			t.Errorf("%s: %d findings, want %d in:\n%s", tc.rule, got, findings, tc.src)
		}
		if got := fixAll(t, "defs.bzl", tc.src, tc.rule); got != want {
			t.Errorf("%s: fixed =\n%s\nwant\n%s", tc.rule, got, want)
		}
	}
}

// The arguments decide which new API replaces a ctx call. The finding stays,
// without a fix, when they do not say.
func TestCtxActionsFixNeedsKnownArguments(t *testing.T) {
	const rule = "ctx-actions"
	for _, tc := range []struct{ call, want string }{
		{"new_file(\"a\")", "actions.declare_file(\"a\")"},
		{"new_file(filename = \"a\")", "actions.declare_file(filename = \"a\")"},
		{"new_file(x, \"a\")", "actions.declare_file(\"a\", sibling = x)"},
		{"new_file(x, filename = \"a\")", "actions.declare_file(\"a\", sibling = x)"},
		{"new_file(sibling_file = x, filename = \"a\")", "actions.declare_file(\"a\", sibling = x)"},
		{"new_file(filename = \"a\", sibling_file = x)", ""},
		{"new_file(ctx.bin_dir, \"a\")", ""},
		{"new_file(ctx.configuration.genfiles_dir, \"a\")", ""},
		{"new_file(*args)", ""},
		{"new_file(**kw)", ""},
		{"new_file(x, *args)", ""},
		{"new_file(\"a\", **kw)", ""},
		{"action(**kw)", ""},
		{"action(outputs = [x], **kw)", ""},
		{"action(command = \"a\", **kw)", "actions.run_shell(command = \"a\", **kw)"},
		{"action(executable = x, **kw)", "actions.run(executable = x, **kw)"},
		{"action(executable = x)", "actions.run(executable = x)"},
		{"file_action(x, \"a\", **kw)", ""},
		{"file_action(x, \"a\", executable = True, **kw)", "actions.write(x, \"a\", is_executable = True, **kw)"},
		{"template_action(**kw)", ""},
		{"template_action(output = x)", "actions.expand_template(output = x)"},
		{"empty_action(**kw)", "actions.do_nothing(**kw)"},
		{"experimental_new_directory(**kw)", "actions.declare_directory(**kw)"},
	} {
		const head = "def f(ctx, x, *args, **kw):\n    ctx."
		src := head + tc.call + "\n"
		if tc.want == "" {
			checkUnfixed(t, "defs.bzl", src, rule, 1)
		} else if got, want := fixAll(t, "defs.bzl", src, rule), head+tc.want+"\n"; got != want {
			t.Errorf("fixed =\n%s\nwant\n%s", got, want)
		}
	}
	checkUnfixed(t, "defs.bzl", "def f(**kw):\n    return attr.label(single_file = True, **kw)\n", "attr-single-file", 1)
}
