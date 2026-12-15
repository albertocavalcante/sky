package formatter_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"sort"
	"strings"
	"testing"

	"github.com/bazelbuild/buildtools/build"
	"github.com/bazelbuild/buildtools/tables"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// This file holds the engine-independent property checks shared by the
// table tests below and by the fuzz targets in fuzz_test.go.
//
// Properties (see issue #140, part 1 of the differential testing plan):
//
//  1. Idempotence:        fmt(fmt(x)) == fmt(x)
//  2. Output parses:      fmt(x) is accepted by the buildtools parser for the
//     same file kind.
//  3. Parse equivalence:  canonical(parse(fmt(x))) == canonical(parse(x)).
//     See canonicalForm for the exact criterion and its limits.
//
// The buildtools parser is the oracle for "parses" and for equivalence, for
// both engines. That keeps the CST engine from being judged by its own
// parser.

// propertyKinds are the file kinds the properties run over. Names follow the
// file a user would format. Both engines support every kind here; the Buck2
// kinds are included because the CST engine dispatches them to a separate
// pipeline.
var propertyKinds = []struct {
	kind filekind.Kind
	path string
}{
	{filekind.KindBUILD, "BUILD.bazel"},
	{filekind.KindBzl, "defs.bzl"},
	{filekind.KindMODULE, "MODULE.bazel"},
	{filekind.KindWORKSPACE, "WORKSPACE"},
	{filekind.KindBzlmod, "ext.bzl"},
	{filekind.KindBUCK, "BUCK"},
	{filekind.KindBzlBuck, "defs.bzl"},
	{filekind.KindStarlark, "x.star"},
}

func kindPath(k filekind.Kind) string {
	for _, e := range propertyKinds {
		if e.kind == k {
			return e.path
		}
	}
	return "unknown"
}

// engineList returns the registered engines in a stable order.
func engineList() []formatter.Engine {
	return []formatter.Engine{formatter.Buildtools, formatter.CST}
}

// oracleParse parses src with the buildtools parser appropriate for kind.
// It is deliberately separate from the unexported parse in the package under
// test so a regression there cannot hide itself.
func oracleParse(src []byte, path string, kind filekind.Kind) (*build.File, error) {
	switch kind {
	case filekind.KindBUILD, filekind.KindBUCK:
		return build.ParseBuild(path, src)
	case filekind.KindWORKSPACE:
		return build.ParseWorkspace(path, src)
	case filekind.KindMODULE:
		return build.ParseModule(path, src)
	case filekind.KindBzl, filekind.KindBzlmod, filekind.KindBzlBuck:
		return build.ParseBzl(path, src)
	default:
		return build.ParseDefault(path, src)
	}
}

// safeFormat runs one engine and converts a panic into an error so a panic is
// reported as a property failure instead of aborting the whole test binary.
func safeFormat(e formatter.Engine, src []byte, path string, kind filekind.Kind) (out []byte, panicked any, err error) {
	defer func() {
		if r := recover(); r != nil {
			panicked = fmt.Sprintf("%v\n%s", r, debug.Stack())
		}
	}()
	out, err = e.Format(src, path, kind)
	return out, nil, err
}

// checkIdempotent formats src once and then again, and requires both passes
// to agree. A first-pass error is not a failure of this property; the caller
// decides whether src was supposed to be accepted. It returns the first-pass
// output and whether the first pass succeeded.
func checkIdempotent(t testing.TB, e formatter.Engine, src []byte, kind filekind.Kind) ([]byte, bool) {
	t.Helper()
	path := kindPath(kind)
	once, p, err := safeFormat(e, src, path, kind)
	if p != nil {
		t.Fatalf("%s/%s: panic on first format: %v\ninput: %q", e.Name(), kind, p, src)
	}
	if err != nil {
		return nil, false
	}
	twice, p, err := safeFormat(e, once, path, kind)
	if p != nil {
		t.Fatalf("%s/%s: panic on second format: %v\ninput: %q\nfirst output: %q", e.Name(), kind, p, src, once)
	}
	if err != nil {
		t.Fatalf("%s/%s: second format of own output failed: %v\ninput: %q\nfirst output: %q", e.Name(), kind, err, src, once)
	}
	if !bytes.Equal(once, twice) {
		t.Fatalf("%s/%s: not idempotent\ninput:  %q\nfirst:  %q\nsecond: %q", e.Name(), kind, src, once, twice)
	}
	return once, true
}

// checkOutputParses requires the formatted output to be accepted by the
// oracle parser.
func checkOutputParses(t testing.TB, e formatter.Engine, in, out []byte, kind filekind.Kind) {
	t.Helper()
	if _, err := oracleParse(out, kindPath(kind), kind); err != nil {
		t.Fatalf("%s/%s: output does not parse: %v\ninput:  %q\noutput: %q", e.Name(), kind, err, in, out)
	}
}

// checkEquivalent requires canonicalForm(in) == canonicalForm(out).
func checkEquivalent(t testing.TB, e formatter.Engine, in, out []byte, kind filekind.Kind) {
	t.Helper()
	path := kindPath(kind)
	fin, err := oracleParse(in, path, kind)
	if err != nil {
		t.Fatalf("%s/%s: input does not parse: %v", e.Name(), kind, err)
	}
	fout, err := oracleParse(out, path, kind)
	if err != nil {
		t.Fatalf("%s/%s: output does not parse: %v\noutput: %q", e.Name(), kind, err, out)
	}
	a, b := canonicalForm(fin), canonicalForm(fout)
	if a != b {
		t.Fatalf("%s/%s: output is not semantically equivalent\ninput:  %q\noutput: %q\ncanonical input:\n%s\ncanonical output:\n%s",
			e.Name(), kind, in, out, a, b)
	}
}

// canonicalForm renders f as a string that ignores everything a formatter is
// allowed to change and nothing else we can avoid ignoring.
//
// Ignored (layout):
//   - source positions, comments and standalone comment blocks
//   - original string quoting/escaping (compared by decoded Value)
//   - layout flags: ForceCompact, ForceMultiLine, LineBreak, TripleQuote
//
// Compared as unordered collections (buildtools and the CST pipeline
// legitimately reorder these):
//   - string lists that buildtools itself sorts, compared as sorted sets
//     (sorting also removes duplicates). Which lists these are follows
//     build.Rewrite: a keyword argument named in tables.IsSortableListArg or
//     tables.SortableAllowlist (and not in tables.SortableDenylist) of a call
//     in a BUILD, WORKSPACE or MODULE file (never .bzl or plain Starlark),
//     build.AllowSort contexts, and any list under a "keep sorted" comment
//     (x = [...], key: [...], or the list or its first element) in any file
//     type. A "do not sort" comment on such an argument only removes
//     duplicates, so the list is compared in order with duplicates removed.
//   - the repository names after the first argument of use_repo()
//   - keyword arguments of one call (sorted by name); positional arguments
//     keep their order
//   - the symbols imported by one load(), and the top-level load statements
//     of a file
//
// Everything else, including every other list, is an ordered sequence with
// duplicates kept: reordering args = [...] or dropping a repeated element is
// a difference.
//
// Limits: this is a structural check, not an evaluator. A bug that only
// permutes the unordered collections above is not detected; a sortable list
// is any string-only list inside the matching argument (an approximation of
// buildtools' findAndModifyStrings); label rewrites (for example "//a:a" to
// "//a") would be reported as differences. Comment preservation is not
// checked here.
func canonicalForm(f *build.File) string {
	c := &canonizer{sortable: map[*build.ListExpr]bool{}, dedupOnly: map[*build.ListExpr]bool{}}
	markSortable(f, c)
	var stmts []string
	var loads []string
	for _, s := range f.Stmt {
		if _, ok := s.(*build.CommentBlock); ok {
			continue
		}
		cs := c.canon(reflect.ValueOf(s))
		if _, ok := s.(*build.LoadStmt); ok {
			loads = append(loads, cs)
			continue
		}
		stmts = append(stmts, cs)
	}
	sort.Strings(loads)
	return "loads:\n" + strings.Join(loads, "\n") + "\nstmts:\n" + strings.Join(stmts, "\n")
}

// canonizer carries the per-file sets of lists whose order is not significant.
type canonizer struct {
	sortable  map[*build.ListExpr]bool
	dedupOnly map[*build.ListExpr]bool
}

func commentHas(x build.Expr, text string) bool {
	if x == nil {
		return false
	}
	c := x.Comment()
	for _, group := range [][]build.Comment{c.Before, c.After} {
		for _, com := range group {
			if strings.Contains(strings.ToLower(com.Token), text) {
				return true
			}
		}
	}
	return false
}

// markSortable mirrors the sorting decisions of build.Rewrite (rewrite.go,
// sortStringList walk) for buildtools v0.0.0-20251231073631-eb7356da6895.
func markSortable(f *build.File, c *canonizer) {
	markLists := func(e build.Expr, dedupOnly bool) {
		build.Walk(e, func(x build.Expr, _ []build.Expr) {
			if l, ok := x.(*build.ListExpr); ok && allStrings(l.List) {
				if dedupOnly {
					c.dedupOnly[l] = true
				} else {
					c.sortable[l] = true
				}
			}
		})
	}
	build.Walk(f, func(e build.Expr, stk []build.Expr) {
		switch v := e.(type) {
		case *build.CallExpr:
			if f.Type == build.TypeDefault || f.Type == build.TypeBzl {
				return
			}
			if commentHas(v, "buildifier: leave-alone") {
				return
			}
			for _, x := range stk {
				if commentHas(x, "buildifier: leave-alone") {
					return
				}
			}
			rule := ""
			if id, ok := v.X.(*build.Ident); ok {
				rule = id.Name
			}
			for _, arg := range v.List {
				as, ok := arg.(*build.AssignExpr)
				if !ok || commentHas(arg, "buildifier: leave-alone") {
					continue
				}
				key, ok := as.LHS.(*build.Ident)
				if !ok {
					continue
				}
				ctx := rule + "." + key.Name
				if tables.SortableDenylist[ctx] {
					continue
				}
				if tables.IsSortableListArg[key.Name] || tables.SortableAllowlist[ctx] || contains(build.AllowSort, ctx) {
					markLists(as.RHS, commentHas(as, "do not sort"))
				}
			}
		case *build.AssignExpr:
			if commentHas(v, "keep sorted") {
				markLists(v.RHS, false)
			}
		case *build.KeyValueExpr:
			if commentHas(v, "keep sorted") {
				markLists(v.Value, false)
			}
		case *build.ListExpr:
			if len(v.List) > 0 && (commentHas(v, "keep sorted") || commentHas(v.List[0], "keep sorted")) {
				markLists(v, false)
			}
		}
	})
}

func allStrings(elems []build.Expr) bool {
	for _, el := range elems {
		if _, ok := el.(*build.StringExpr); !ok {
			return false
		}
	}
	return true
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

var (
	positionType = reflect.TypeOf(build.Position{})
	commentsType = reflect.TypeOf(build.Comments{})
	endType      = reflect.TypeOf(build.End{})

	stringExprType = reflect.TypeOf(build.StringExpr{})
)

// layoutOnly names bool/string fields that only affect how a node is printed.
var layoutOnly = map[string]bool{
	"ForceCompact": true, "ForceMultiLine": true, "LineBreak": true,
	"TripleQuote": true, "Comments": true,
}

func (c *canonizer) canon(v reflect.Value) string {
	var sb strings.Builder
	c.writeCanon(&sb, v)
	return sb.String()
}

func (c *canonizer) writeCanon(sb *strings.Builder, v reflect.Value) {
	switch v.Kind() {
	case reflect.Invalid:
		sb.WriteString("nil")
		return
	case reflect.Interface, reflect.Pointer:
		if v.IsNil() {
			sb.WriteString("nil")
			return
		}
		if n, ok := v.Interface().(build.Expr); ok && c.writeSpecial(sb, n) {
			return
		}
		c.writeCanon(sb, v.Elem())
	case reflect.Struct:
		t := v.Type()
		if t == positionType || t == commentsType || t == endType {
			return
		}
		sb.WriteString("(" + t.Name())
		for i := 0; i < v.NumField(); i++ {
			ft := t.Field(i)
			// StringExpr.Token is the original quoting; Value is what counts.
			// LiteralExpr.Token is the number itself and must be compared.
			if (t == stringExprType && ft.Name == "Token") || layoutOnly[ft.Name] || ft.Type == positionType || ft.Type == commentsType || ft.Type == endType {
				continue
			}
			sb.WriteString(" " + ft.Name + "=")
			c.writeCanon(sb, v.Field(i))
		}
		sb.WriteString(")")
	case reflect.Slice:
		sb.WriteString("[")
		for i := 0; i < v.Len(); i++ {
			if i > 0 {
				sb.WriteString(", ")
			}
			c.writeCanon(sb, v.Index(i))
		}
		sb.WriteString("]")
	case reflect.String:
		fmt.Fprintf(sb, "%q", v.String())
	case reflect.Bool:
		fmt.Fprintf(sb, "%t", v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		fmt.Fprintf(sb, "%d", v.Int())
	default:
		// Any other kind (maps, funcs, channels) does not occur in the
		// build AST; make the omission loud rather than silently equal.
		fmt.Fprintf(sb, "<unhandled %s>", v.Kind())
	}
}

// writeSpecial handles the nodes whose order is not significant. It reports
// whether it wrote the node.
func (c *canonizer) writeSpecial(sb *strings.Builder, e build.Expr) bool {
	switch n := e.(type) {
	case *build.ListExpr:
		switch {
		case c.sortable[n]:
			return writeStringSet(sb, n.List, true)
		case c.dedupOnly[n]:
			return writeStringSet(sb, n.List, false)
		}
		return false
	case *build.CallExpr:
		var pos, kw []string
		for _, a := range n.List {
			if as, ok := a.(*build.AssignExpr); ok && as.Op == "=" {
				kw = append(kw, c.canon(reflect.ValueOf(a)))
			} else {
				pos = append(pos, c.canon(reflect.ValueOf(a)))
			}
		}
		sort.Strings(kw)
		if id, ok := n.X.(*build.Ident); ok && id.Name == "use_repo" && len(pos) > 1 {
			// use_repo(ext, "b", "a"): the repository names are sorted by
			// the formatters; the extension proxy (first argument) is not.
			sort.Strings(pos[1:])
		}
		sb.WriteString("(Call fn=" + c.canon(reflect.ValueOf(n.X)) + " pos=[" + strings.Join(pos, ", ") + "] kw={" + strings.Join(kw, ", ") + "})")
		return true
	case *build.LoadStmt:
		pairs := make([]string, len(n.From))
		for i := range n.From {
			pairs[i] = n.To[i].Name + "<-" + n.From[i].Name
		}
		sort.Strings(pairs)
		fmt.Fprintf(sb, "(Load %q {%s})", n.Module.Value, strings.Join(pairs, ", "))
		return true
	}
	return false
}

// writeStringSet writes a string-only list as a set of its values: sorted
// when sorted is true, otherwise in first-occurrence order.
func writeStringSet(sb *strings.Builder, elems []build.Expr, sorted bool) bool {
	var vals []string
	seen := map[string]bool{}
	for _, el := range elems {
		s, ok := el.(*build.StringExpr)
		if !ok {
			return false
		}
		if !seen[s.Value] {
			seen[s.Value] = true
			vals = append(vals, s.Value)
		}
	}
	if sorted {
		sort.Strings(vals)
	}
	fmt.Fprintf(sb, "(List strings=%q sorted=%t)", vals, sorted)
	return true
}

// knownFailure is an input excluded from one property because of a tracked
// bug. Entries must be exact inputs, never patterns, and must cite an issue.
type knownFailure struct {
	engine   string
	kind     filekind.Kind
	property string // "idempotent", "parses", "equivalent" or "no-panic"
	input    string
	issue    string
}

// knownFailures lists every input excluded from a property. Keep it empty
// unless an issue exists; remove an entry when its issue is fixed.
var knownFailures = append(cstPanicsOnLoneQuote(), buildtoolsIndexTupleComment()...)

// cstPanicsOnLoneQuote lists issue #157: the CST engine panics on a file
// that is exactly one single quote, for every Bazel and Buck2 kind.
//
// REMOVE these entries, together with the knownPanicSignatures entry for
// #157 and the corpus file testdata/fuzz/FuzzFormatCST/lone-single-quote-issue-157's
// exclusion, when sky's CST stack is bumped past starlark-refactor-go
// 31b0871 (the fix for #157). From then on "no panic" for ' is required.
func cstPanicsOnLoneQuote() []knownFailure {
	const issue = "https://github.com/albertocavalcante/sky/issues/157"
	var out []knownFailure
	for _, k := range []filekind.Kind{
		filekind.KindBUILD, filekind.KindBzl, filekind.KindMODULE, filekind.KindWORKSPACE,
		filekind.KindBzlmod, filekind.KindBUCK, filekind.KindBzlBuck,
	} {
		out = append(out, knownFailure{engine: "cst", kind: k, property: "no-panic", input: "'", issue: issue})
	}
	return out
}

// REMOVE the #157 entry below when sky's CST stack is bumped past
// starlark-refactor-go 31b0871 (issue #157); then every panic is a failure
// again.
//
// knownPanicSignatures attribute a panic to a tracked issue by a frame that
// must appear in its stack. The fuzzer finds endless sibling inputs for one
// root cause, so exact-input exclusion alone cannot keep a fuzz run useful;
// matching the failing frame still lets every other panic fail the target.
var knownPanicSignatures = []struct{ frame, issue string }{
	{"starlark-refactor-go.normalizeStringTokenText", "https://github.com/albertocavalcante/sky/issues/157"},
}

func isKnownPanic(p any) bool {
	msg, _ := p.(string)
	for _, k := range knownPanicSignatures {
		if strings.Contains(msg, k.frame) {
			return true
		}
	}
	return false
}

// buildtoolsIndexTupleComment lists issue #160: the buildtools engine formats a
// multi-line tuple subscript with a comment into output that does not parse,
// so it is not idempotent. Remove the entries when #160 is fixed.
func buildtoolsIndexTupleComment() []knownFailure {
	const issue = "https://github.com/albertocavalcante/sky/issues/160"
	// Each entry is one exact input with the same root cause: the minimal
	// repro first, then distinct inputs found by the fuzzer.
	inputs := []string{
		"x[1, # d\n2]\n",
		"0[\"\",#\n0]",
	}
	var out []knownFailure
	for _, in := range inputs {
		for _, k := range propertyKinds {
			out = append(out, knownFailure{engine: "buildtools", kind: k.kind, property: "idempotent", input: in, issue: issue})
		}
	}
	return out
}

func isKnownFailure(e formatter.Engine, kind filekind.Kind, property string, in []byte) bool {
	for _, k := range knownFailures {
		if k.engine == e.Name() && k.kind == kind && k.property == property && k.input == string(in) {
			return true
		}
	}
	return false
}

// ---- seeds ----

type seed struct {
	name string
	kind filekind.Kind
	src  string
}

// inlineSeeds are deliberately unformatted snippets. Kind is the kind they
// are formatted as; each is valid for that kind.
var inlineSeeds = []seed{
	{"empty-build", filekind.KindBUILD, ""},
	{"empty-bzl", filekind.KindBzl, ""},
	{"empty-module", filekind.KindMODULE, ""},
	{"empty-workspace", filekind.KindWORKSPACE, ""},
	{"empty-star", filekind.KindStarlark, ""},
	{"only-comment", filekind.KindBUILD, "# just a comment"},
	{"no-trailing-newline", filekind.KindBUILD, `cc_library(name = "a")`},
	{"crlf", filekind.KindBUILD, "cc_library(\r\n    name = \"a\",\r\n    srcs = [\"a.c\"],\r\n)\r\n"},
	{"tabs-in-call", filekind.KindBUILD, "cc_library(\n\tname = \"a\",\n\tsrcs = [\"a.c\",\t\"b.c\"],\n)\n"},
	{"bad-indent", filekind.KindBzl, "def f(x):\n   if x:\n         return 1\n   return  2\n"},
	{"unsorted-srcs", filekind.KindBUILD, `cc_library(name="a", srcs=["z.c","b.c","a.c","b.c"], deps=[":z","//x:y","@r//:q"])` + "\n"},
	{"long-call", filekind.KindBUILD, `cc_library(name="a", srcs=["a.c"], hdrs=["a.h"], deps=["//very/long/package/name:target_one", "//very/long/package/name:target_two"], copts=["-Wall", "-Wextra"], visibility=["//visibility:public"])` + "\n"},
	{"comments-odd", filekind.KindBUILD, "cc_library( # after paren\n    name = \"a\", # trailing\n    # before srcs\n    srcs = [ # in list\n        \"a.c\", # elem\n        # dangling\n    ],\n) # after call\n# tail\n"},
	{"trailing-commas", filekind.KindBzl, "x = [1, 2, 3,]\ny = (1,)\nz = {\"a\": 1, \"b\": 2,}\nf(a, b,)\n"},
	{"nested-dicts", filekind.KindBzl, "x = {\"a\": {\"b\": {\"c\": [1, {\"d\": 2}]}}, \"e\": {}}\n"},
	{"string-escapes", filekind.KindBzl, "a = 'single \"q\"'\nb = \"tab\\t nl\\n bs\\\\ q\\\"\"\nc = '''triple\nline'''\nd = r'raw\\d'\ne = 'it\\'s'\n"},
	{"unicode", filekind.KindBzl, "x = \"héllo wörld ✓ 日本語\"  # ünïcode comment\nöther = 1\n"},
	{"load-ordering", filekind.KindBzl, "load(\"//b:b.bzl\", \"z\", \"a\")\nload(\"//a:a.bzl\", \"y\")\nload(\"@r//:c.bzl\", \"x\", y2 = \"y\")\nX = z\n"},
	{"load-ordering-build", filekind.KindBUILD, "load(\"//b:b.bzl\", \"z\")\nload(\"//a:a.bzl\", \"y\")\ncc_library(name = \"a\")\n"},
	{"blank-lines", filekind.KindBzl, "x = 1\n\n\n\n\ny = 2\ndef f():\n    pass\ndef g():\n    pass\n"},
	{"def-defaults", filekind.KindBzl, "def f(a,b=1,*args,c=2,**kwargs):\n    return a+b\n"},
	{"comprehension", filekind.KindBzl, "x = [i*2 for i in range(10) if i%2==0]\ny = {k:v for k,v in items}\n"},
	{"lambda-ternary", filekind.KindBzl, "f = lambda x: x+1\ny = 1 if f(2) else 3\n"},
	{"select", filekind.KindBUILD, `cc_binary(name="b", srcs=select({"//c:linux":["l.c"],"//conditions:default":["d.c"]}) + ["common.c"])` + "\n"},
	{"module-basic", filekind.KindMODULE, "module(name=\"m\",version=\"1.0\")\nbazel_dep(name=\"z\",version=\"1\")\nbazel_dep(name=\"a\",version=\"2\")\nuse_repo(ext,\"z\",\"a\")\n"},
	{"module-ext", filekind.KindMODULE, "ext = use_extension(\"//:e.bzl\", \"ext\")\next.tag(name = \"x\", values = [\"b\", \"a\"])\nuse_repo(ext, \"y\", \"x\")\n"},
	{"workspace-basic", filekind.KindWORKSPACE, "workspace(name=\"w\")\nload(\"@bazel_tools//tools/build_defs/repo:http.bzl\",\"http_archive\")\nhttp_archive(name=\"x\",urls=[\"https://e.com/x.tgz\"],sha256=\"00\")\n"},
	{"star-plain", filekind.KindStarlark, "x=1\ndef f(a,b):\n  return a+b\nprint(f(1,2))\n"},
	{"buck", filekind.KindBUCK, "cxx_library(name=\"a\",srcs=[\"b.cpp\",\"a.cpp\"],visibility=[\"PUBLIC\"])\n"},
	{"buck-bzl", filekind.KindBzlBuck, "def f(x):\n  return x\n"},
	{"bzlmod-ext", filekind.KindBzlmod, "def _impl(mctx):\n  pass\next = module_extension(implementation=_impl)\n"},
}

// fileSeeds loads the repository-derived samples under testdata/properties.
// The directory name selects the kind. The samples are copies of this
// repository's own Starlark files (BUILD.bazel, MODULE.bazel and .bzl),
// stored with a .txt suffix so Bazel does not treat them as packages.
func fileSeeds(t testing.TB) []seed {
	t.Helper()
	dirKind := map[string]filekind.Kind{
		"BUILD":  filekind.KindBUILD,
		"bzl":    filekind.KindBzl,
		"MODULE": filekind.KindMODULE,
	}
	var seeds []seed
	for dir, kind := range dirKind {
		files, err := filepath.Glob(filepath.Join("testdata", "properties", dir, "*.txt"))
		if err != nil {
			t.Fatalf("glob: %v", err)
		}
		if len(files) == 0 {
			t.Fatalf("no seed files for %s; testdata missing", dir)
		}
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatalf("read seed: %v", err)
			}
			seeds = append(seeds, seed{name: dir + "/" + filepath.Base(f), kind: kind, src: string(b)})
		}
	}
	sort.Slice(seeds, func(i, j int) bool { return seeds[i].name < seeds[j].name })
	return seeds
}

// allSeeds returns inline and file seeds.
func allSeeds(t testing.TB) []seed {
	return append(append([]seed{}, inlineSeeds...), fileSeeds(t)...)
}

// seedVariants returns the seed plus mutations that exercise whitespace
// handling: CRLF line endings, no trailing newline, and tab indentation. A
// mutation is kept only if the oracle parser still accepts it (the buildtools
// parser rejects tab-indented blocks, which makes those inputs invalid rather
// than counterexamples).
func seedVariants(s seed) []seed {
	out := []seed{s}
	if s.src == "" {
		return out
	}
	for _, v := range []seed{
		{s.name + "+crlf", s.kind, strings.ReplaceAll(s.src, "\n", "\r\n")},
		{s.name + "+no-eol", s.kind, strings.TrimRight(s.src, "\n")},
		{s.name + "+tabs", s.kind, strings.ReplaceAll(s.src, "    ", "\t")},
	} {
		if _, err := oracleParse([]byte(v.src), kindPath(v.kind), v.kind); err == nil {
			out = append(out, v)
		}
	}
	return out
}

// ---- tests ----

// TestProperties_SeedsAreAcceptedByOracle guards the seeds: every seed must
// parse as its own kind, so the properties below are not vacuous.
func TestProperties_SeedsAreAcceptedByOracle(t *testing.T) {
	for _, s := range allSeeds(t) {
		if _, err := oracleParse([]byte(s.src), kindPath(s.kind), s.kind); err != nil {
			t.Errorf("seed %s does not parse as %s: %v", s.name, s.kind, err)
		}
	}
}

// TestIdempotent checks fmt(fmt(x)) == fmt(x) and that the output parses, for
// every engine over every seed and variant, as the seed's own kind.
func TestIdempotent(t *testing.T) {
	for _, e := range engineList() {
		for _, s := range allSeeds(t) {
			for _, v := range seedVariants(s) {
				t.Run(e.Name()+"/"+v.name, func(t *testing.T) {
					if isKnownFailure(e, v.kind, "idempotent", []byte(v.src)) {
						t.Skip("known failure")
					}
					out, ok := checkIdempotent(t, e, []byte(v.src), v.kind)
					if !ok {
						t.Fatalf("seed rejected by %s: %q", e.Name(), v.src)
					}
					if !isKnownFailure(e, v.kind, "parses", []byte(v.src)) {
						checkOutputParses(t, e, []byte(v.src), out, v.kind)
					}
				})
			}
		}
	}
}

// TestIdempotent_AcrossKinds formats every seed as every kind the engines
// support. The input may be rejected for a kind it is not valid in; when it is
// accepted the output must be idempotent and parse.
func TestIdempotent_AcrossKinds(t *testing.T) {
	for _, e := range engineList() {
		for _, s := range allSeeds(t) {
			for _, k := range propertyKinds {
				t.Run(e.Name()+"/"+string(k.kind)+"/"+s.name, func(t *testing.T) {
					if isKnownFailure(e, k.kind, "idempotent", []byte(s.src)) {
						t.Skip("known failure")
					}
					checkIdempotent(t, e, []byte(s.src), k.kind)
				})
			}
		}
	}
}

// TestParseEquivalent checks that formatting does not change the meaning of
// a seed, under the criterion documented on canonicalForm.
func TestParseEquivalent(t *testing.T) {
	for _, e := range engineList() {
		for _, s := range allSeeds(t) {
			for _, v := range seedVariants(s) {
				t.Run(e.Name()+"/"+v.name, func(t *testing.T) {
					if isKnownFailure(e, v.kind, "equivalent", []byte(v.src)) {
						t.Skip("known failure")
					}
					out, p, err := safeFormat(e, []byte(v.src), kindPath(v.kind), v.kind)
					if p != nil || err != nil {
						t.Fatalf("format failed: err=%v panic=%v", err, p)
					}
					checkEquivalent(t, e, []byte(v.src), out, v.kind)
				})
			}
		}
	}
}

// TestInvalidInputReturnsErrorNotPanic checks that inputs that do not parse
// are rejected without a panic. The buildtools engine must return an error;
// the CST engine is error-tolerant for plain Starlark by design, so only the
// absence of a panic is required there.
func TestInvalidInputReturnsErrorNotPanic(t *testing.T) {
	invalid := []string{
		"cc_library(",
		"def f(:\n",
		"x = [1, 2\n",
		"x = = 1\n",
		"\"unterminated\n",
		"if\n",
		"\x00\x01\x02",
		"'",
		"def f(x):\n\tif x:\n\t\treturn 1\n",
		"\xff\xfe",
		"load(",
		"f(a=1, 2)\n",
	}
	for _, e := range engineList() {
		for _, k := range propertyKinds {
			for _, in := range invalid {
				t.Run(e.Name()+"/"+string(k.kind)+"/"+fmt.Sprintf("%q", in), func(t *testing.T) {
					if isKnownFailure(e, k.kind, "no-panic", []byte(in)) {
						t.Skip("known failure")
					}
					_, p, err := safeFormat(e, []byte(in), kindPath(k.kind), k.kind)
					if p != nil {
						t.Fatalf("panic: %v", p)
					}
					if e == formatter.Buildtools && err == nil {
						if _, perr := oracleParse([]byte(in), kindPath(k.kind), k.kind); perr != nil {
							t.Fatalf("buildtools accepted input the oracle rejects: %v", perr)
						}
					}
				})
			}
		}
	}
}

// TestCanonicalForm pins the equivalence criterion itself: layout and the
// documented unordered collections compare equal, anything else does not.
func TestCanonicalForm(t *testing.T) {
	canonOf := func(kind filekind.Kind, src string) string {
		t.Helper()
		f, err := oracleParse([]byte(src), kindPath(kind), kind)
		if err != nil {
			t.Fatalf("parse %q: %v", src, err)
		}
		return canonicalForm(f)
	}
	type pair struct {
		kind filekind.Kind
		a, b string
	}
	equal := []pair{
		{filekind.KindBUILD, `f(a = 1, b = 2)`, "# c\nf(\n  b = 2, # t\n  a = 1,\n)\n"},
		{filekind.KindBUILD, `f(srcs = ["b", "a", "a"])`, `f(srcs = ['a', "b"])`},
		{filekind.KindBUILD, `f(deps = ["b"] + ["z", "y"])`, `f(deps = ["b"] + ["y", "z"])`},
		{filekind.KindBUILD, "f(\n    # do not sort\n    srcs = [\"b\", \"a\", \"b\"],\n)", "f(\n    # do not sort\n    srcs = [\"b\", \"a\"],\n)"},
		{filekind.KindBUILD, `load("//a:b.bzl", "y", "x")`, `load("//a:b.bzl", "x", "y")`},
		{filekind.KindBUILD, `x = 'a\"b'`, `x = "a\"b"`},
		{filekind.KindBzl, "# keep sorted\nx = [\"b\", \"a\"]\n", "# keep sorted\nx = [\"a\", \"b\"]\n"},
		{filekind.KindMODULE, `use_repo(ext, "b", "a")`, `use_repo(ext, "a", "b")`},
	}
	for _, c := range equal {
		if canonOf(c.kind, c.a) != canonOf(c.kind, c.b) {
			t.Errorf("want equal canonical forms:\n%s\n%s", c.a, c.b)
		}
	}
	different := []pair{
		{filekind.KindBUILD, `f(1, 2)`, `f(2, 1)`},
		{filekind.KindBUILD, `f(srcs = ["a"])`, `f(srcs = ["b"])`},
		{filekind.KindBUILD, `f(srcs = ["a"])`, `f(deps = ["a"])`},
		{filekind.KindBUILD, `x = [1, 2]`, `x = [2, 1]`},
		{filekind.KindBUILD, "x = 1", "x = 1\ny = 2"},
		{filekind.KindBUILD, `f(a = 1)`, `f(a = 2)`},
		// Order-sensitive lists.
		{filekind.KindBUILD, `f(args = ["b", "a"])`, `f(args = ["a", "b"])`},
		{filekind.KindBUILD, `f(args = ["a", "a"])`, `f(args = ["a"])`},
		{filekind.KindBUILD, `f(cmd = ["b", "a"])`, `f(cmd = ["a", "b"])`},
		{filekind.KindBUILD, `f(["b", "a"])`, `f(["a", "b"])`},
		{filekind.KindBUILD, `genrule(srcs = ["b", "a"])`, `genrule(srcs = ["a", "b"])`},
		{filekind.KindBUILD, `x = ["b", "a"]`, `x = ["a", "b"]`},
		{filekind.KindBUILD, "f(\n    # do not sort\n    srcs = [\"b\", \"a\"],\n)", `f(srcs = ["a", "b"])`},
		{filekind.KindBzl, `x = ["b", "a"]`, `x = ["a", "b"]`},
		// .bzl files never get rule-argument sorting.
		{filekind.KindBzl, `f(srcs = ["b", "a"])`, `f(srcs = ["a", "b"])`},
		{filekind.KindMODULE, `use_repo(ext, "b", "a")`, `use_repo(other, "a", "b")`},
		{filekind.KindMODULE, `use_repo(ext, "b", "a")`, `use_repo(ext, "a")`},
	}
	for _, c := range different {
		if canonOf(c.kind, c.a) == canonOf(c.kind, c.b) {
			t.Errorf("want different canonical forms (%s):\n%s\n%s", c.kind, c.a, c.b)
		}
	}
}
