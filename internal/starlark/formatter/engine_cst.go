package formatter

import (
	"bytes"
	"fmt"
	"hash/maphash"
	"maps"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	bazel "github.com/albertocavalcante/bazel-cst-go"
	bzlbuildifier "github.com/albertocavalcante/bazel-cst-go/format/buildifier"
	buck2buildifier "github.com/albertocavalcante/buck2-cst-go/format/buildifier"
	"github.com/albertocavalcante/starlark-cst-go/lexer"
	"github.com/albertocavalcante/starlark-cst-go/parser"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
	neutral "github.com/albertocavalcante/starlark-format-go"
	"github.com/albertocavalcante/starlark-refactor-go"
	"github.com/bazel-contrib/buildtools/v10/build"
	"github.com/bazel-contrib/buildtools/v10/tables"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/fstring"
)

// CST is the formatter built on the native Roslyn-style starlark-cst-go +
// bazel-cst-go + buck2-cst-go + starlark-format-go + starlark-refactor-go
// stack.
//
// HEURISTIC — file-kind dispatch table.
//
//	What it does: maps sky's filekind.Kind to one of three formatter
//	handlers:
//	  - bazel-cst-go/format/buildifier (Bazel-flavored opinionated
//	    pipeline; it sorts arguments and lists only in BUILD,
//	    MODULE and WORKSPACE, and lists with "# keep sorted" in
//	    every file)
//	  - buck2-cst-go/format/buildifier (the Buck2 pipeline, which
//	    never sorts arguments, and lists only with "# keep sorted")
//	  - formatPlain, which has the layout of buildifier and changes
//	    nothing else. In the remaining files of Bazel and Buck2, such
//	    as .scl, it also sorts lists with "# keep sorted"
//
//	Why this particular dispatch: both Bazel and Buck2 files get
//	buildifier-style formatting. The two dialects share the
//	dialect-agnostic refactor passes (load sorting, quote
//	normalization, trailing-comma insertion, line reflow at 79 cols,
//	comment-block spacing) via starlark-refactor-go. Only build files
//	of Bazel have their arguments sorted, as with buildifier. Files
//	outside both dialects (generic .star, skylark-internal, unknown)
//	get only the steps that are the same in every file.
//
//	Why deferred (no per-path inference for *.bzl ambiguity): we
//	could try harder to detect Buck2-ness from .bzl content
//	(presence of `prelude_rules` calls, `bxl_main`, etc.). Not worth
//	the complexity for v0; sky's classifier already does the Bazel-
//	vs-Buck2 distinction by file location.
//
//	Source-of-truth pointer: engine_test.go pins each dispatch case
//	(BUILD → bazel, BUCK → buck2, .star → neutral).
//
// See bazel-cst-go/format/buildifier/DIFFERENCES.md for what the Bazel
// path does NOT yet do relative to upstream buildifier; buck2-cst-go has
// the same gaps via the shared starlark-refactor-go passes.
var CST Engine = cstEngine{}

type cstEngine struct {
	while bool // see AllowWhile
	// light leaves the layout of files outside both dialects as it is, except for line
	// ends and blank lines between statements. The default engine cleans files that way
	// that it cannot format itself.
	light bool
}

func (cstEngine) Name() string { return "cst" }

func (e cstEngine) Format(src []byte, path string, kind filekind.Kind) ([]byte, error) {
	pipeline := func(parsed parser.Tree, src []byte, kind filekind.Kind) ([]byte, *syntax.Tree, error) {
		return formatCST(parsed, src, kind, e.light)
	}
	if sortsArguments(kind) && mayShortenLabel(src) {
		src = shortenLabels(src, path)
	}
	out, err := e.formatVerified(src, path, kind, pipeline)
	if err != nil || kind != filekind.KindWORKSPACE {
		return out, err
	}
	// The first pass groups loads by module. Sort the combined bindings
	// with the same verified pipeline, without relaxing its program check.
	if merged := mergeWorkspaceLoads(out, path); merged != nil {
		return e.formatVerified(merged, path, kind, pipeline)
	}
	return out, nil
}

// mayShortenLabel avoids a second parser on files without a /name:name candidate.
func mayShortenLabel(src []byte) bool {
	for {
		left, right, ok := bytes.Cut(src, []byte(":"))
		if !ok {
			return false
		}
		if i := bytes.LastIndexByte(left, '/'); i >= 0 && i+1 < len(left) && bytes.HasPrefix(right, left[i+1:]) {
			return true
		}
		src = right
	}
}

// shortenLabels uses buildifier's label pass to identify eligible literals,
// including its rule exceptions and leave-alone comments. Copy only exact
// /name:name reductions into the source. In particular, never apply the
// pass's string concatenations. Sorting and verification then see the same
// labels, including any duplicates created by shortening.
func shortenLabels(src []byte, path string) []byte {
	f, err := build.ParseBuild(path, src)
	if err != nil {
		return src
	}
	// Capture the original context first. The label pass may otherwise
	// turn a concatenation into its first literal, even for x + "".
	var literals []*build.StringExpr
	build.Walk(f, func(expr build.Expr, stack []build.Expr) {
		s, ok := expr.(*build.StringExpr)
		if !ok || !strings.Contains(s.Value, "//") || !strings.Contains(s.Value, ":") {
			return
		}
		if len(stack) > 0 {
			if _, binary := stack[len(stack)-1].(*build.BinaryExpr); binary {
				return
			}
		}
		literals = append(literals, s)
	})
	r := build.Rewriter{
		RewriteSet:    []string{"label"},
		IsLabelArg:    tables.IsLabelArg,
		LabelDenyList: tables.LabelDenylist,
	}
	r.Rewrite(f)
	var out bytes.Buffer
	last := 0
	for _, s := range literals {
		if len(s.Value) >= len(s.Token)-2 {
			continue
		}
		name := s.Value[strings.LastIndexByte(s.Value, '/')+1:]
		if name == "" || s.Token[1:len(s.Token)-1] != s.Value+":"+name {
			continue
		}
		start, end := s.Start.Byte, s.End.Byte
		if start < last || end <= start || end > len(src) || string(src[start:end]) != s.Token {
			return src
		}
		out.Write(src[last : start+1+len(s.Value)])
		last = end - 1
	}
	if last == 0 {
		return src
	}
	out.Write(src[last:])
	return out.Bytes()
}

// cstPipeline formats the tree of src. It also returns the tree of the result, or nil if it
// has none. Tests use a faulty one.
type cstPipeline func(parsed parser.Tree, src []byte, kind filekind.Kind) ([]byte, *syntax.Tree, error)

// formatVerified returns the output of format only if it is still the program
// in src.
func (e cstEngine) formatVerified(src []byte, path string, kind filekind.Kind, format cstPipeline) ([]byte, error) {
	if err := validateSource(src, path); err != nil {
		return nil, err
	}
	// The underlying parser recovers a tree even for broken syntax. Reject
	// errors before any rewriting so an in-place format cannot damage it.
	parsed := parser.ParseFile(src)
	for _, diagnostic := range parsed.Diagnostics() {
		if diagnostic.Severity == syntax.SeverityError {
			line, column := position(src, diagnostic.Span.Start)
			return nil, fmt.Errorf("parsing %s: %s:%d:%d: syntax error: %s", path, path, line, column, diagnostic.Message)
		}
	}
	if err := e.refuseExtensions(parsed, src, path); err != nil {
		return nil, err
	}

	// A file with only ASCII whitespace contains no statements or comments.
	// Canonicalize it to the same empty output as an empty source, so repeating
	// formatting cannot remove another round of trivia.
	if len(bytes.Trim(src, " \t\r\n")) == 0 {
		return src[:0], nil
	}

	out, tree, err := format(parsed, src, kind)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(src, out) {
		if err := verifyChange(parsed.Root().Green(), src, out, tree, path, kind); err != nil {
			return nil, err
		}
	}
	if len(out) == 0 {
		return out, nil
	}
	// Match buildifier's EOF convention. Make a copy when adjusting the
	// suffix because the formatter may return a slice of the original source.
	// If formatting stripped everything down to ASCII whitespace (for example a
	// file containing only a line-continuation backslash), canonicalize to empty
	// output so a second pass matches the whitespace-only fast path above.
	trimmed := bytes.TrimRight(out, " \t\r\n")
	if len(trimmed) == 0 {
		return out[:0], nil
	}
	if len(out) == len(trimmed)+1 && out[len(out)-1] == '\n' {
		return out, nil
	}
	return append(bytes.Clone(trimmed), '\n'), nil
}

// verifyChange checks that out is the program in before. tree is that of out, or nil.
func verifyChange(before *syntax.GreenNode, src, out []byte, tree *syntax.Tree, path string, kind filekind.Kind) error {
	var err error
	if tree != nil && !hasSyntaxError(tree) && tree.Root().AppendText() == string(out) {
		err = verifySameProgram(before, tree.Root().Green(), src, path, kind)
	} else {
		err = verifyCSTOutput(before, src, out, path, kind)
	}
	if err != nil {
		return err
	}
	if err := verifyFStrings(src, out, path, kind); err != nil {
		return err
	}
	if loadsFirst(kind) {
		return verifyNotBindings(src, out, path)
	}
	return verifyProgram(src, out, path, kind)
}

func hasSyntaxError(tree *syntax.Tree) bool {
	for diagnostic := range tree.Diagnostics() {
		if diagnostic.Severity == syntax.SeverityError {
			return true
		}
	}
	return false
}

// position returns the line and the column in characters of an offset, both
// from 1, as in the errors of the other parsers.
func position(src []byte, offset int) (line, column int) {
	before := src[:min(offset, len(src))]
	start := bytes.LastIndexByte(before, '\n') + 1
	return bytes.Count(before, []byte("\n")) + 1, utf8.RuneCount(before[start:]) + 1
}

// formatInBrackets has the steps in brackets for a file that is indented with tabs.
var formatInBrackets = refactor.Chain(
	refactor.RemoveBlankLinesInBrackets,
	refactor.AddTrailingCommaInCollections,
)

// formatPlain formats a file outside both dialects, and returns the tree of the result if it
// has one. It must not move or merge loads, which can run where they stand in these files, nor
// sort lists.
//
// refactor.Layout leaves these files alone, which then get less:
//   - One that is indented with tabs gets clean line ends, and the steps in brackets, which
//     work with any indentation.
//   - One that has a lambda in the variables of a loop, which no program can run, or that
//     would gain more than 64 MiB gets only clean line ends. It does not get the last comma
//     in brackets either.
//
// With light, every file gets only clean line ends.
func formatPlain(tree *syntax.Tree, src []byte, light bool) ([]byte, *syntax.Tree, error) {
	if light {
		out, err := neutral.Neutral{}.Format(tree, src)
		return out, nil, err
	}
	out, tree, err := refactor.Layout(tree, src)
	if err != nil {
		return nil, nil, err
	}
	if !bytes.Equal(out, src) && bytes.IndexByte(out, '\r') < 0 {
		return out, tree, nil
	}
	// Layout left the file alone, or kept the line breaks of Windows.
	if out, err = (neutral.Neutral{}).Format(tree, out); err != nil {
		return nil, nil, err
	}
	if hasTabIndentation(out) {
		return formatInBrackets(nil, out)
	}
	return out, nil, nil
}

func formatCST(parsed parser.Tree, src []byte, kind filekind.Kind, light bool) ([]byte, *syntax.Tree, error) {
	var out []byte
	var tree *syntax.Tree // of out
	var err error
	var mode string
	switch kind {
	case filekind.KindBUILD:
		mode = "bazel-buildifier"
		out, err = bzlbuildifier.Formatter{FileType: bazel.FileTypeBUILD}.Format(parsed.SyntaxTree(), src)
	case filekind.KindWORKSPACE:
		mode = "bazel-buildifier"
		out, err = bzlbuildifier.Formatter{FileType: bazel.FileTypeWorkspace}.Format(parsed.SyntaxTree(), src)
	case filekind.KindMODULE:
		mode = "bazel-buildifier"
		out, err = bzlbuildifier.Formatter{FileType: bazel.FileTypeModule}.Format(parsed.SyntaxTree(), src)
	case filekind.KindBzl, filekind.KindBzlmod:
		mode = "bazel-buildifier"
		out, err = bzlbuildifier.Formatter{FileType: bazel.FileTypeBzl}.Format(parsed.SyntaxTree(), src)
	case filekind.KindBUCK, filekind.KindBzlBuck:
		mode = "buck2-buildifier"
		out, err = buck2buildifier.Formatter{}.Format(parsed.SyntaxTree(), src)
	default:
		mode = "neutral"
		out, tree, err = formatPlain(parsed.SyntaxTree(), src, light)
		if err == nil && loadsFirst(kind) {
			// The other formatters do this, too.
			out, tree, err = refactor.SortKeptLists(tree, out)
		}
	}
	if err != nil {
		return nil, nil, fmt.Errorf("cst/%s: %w", mode, err)
	}
	if mode != "neutral" {
		out = normalizeTripleQuotes(out)
	}
	return out, tree, nil
}

// normalizeTripleQuotes changes only the delimiters of a string. As in
// buildifier, keep single quotes when the decoded value contains a double
// quote, even if the source spells it as an escape.
func normalizeTripleQuotes(src []byte) []byte {
	if !bytes.Contains(src, []byte("'''")) {
		return src
	}
	var out []byte
	tokens, _ := lexer.Lex(src)
	for _, token := range tokens {
		if token.Kind != syntax.KindString {
			continue
		}
		text := strings.TrimPrefix(token.Text, "r")
		if len(text) < 6 || !strings.HasPrefix(text, "'''") || !strings.HasSuffix(text, "'''") {
			continue
		}
		value, triple, err := build.Unquote(token.Text)
		if err != nil || !triple || strings.ContainsRune(value, '"') {
			continue
		}
		if out == nil {
			out = bytes.Clone(src)
		}
		start := token.Span.End - len(text)
		copy(out[start:], `"""`)
		copy(out[token.Span.End-3:], `"""`)
	}
	if out == nil {
		return src
	}
	return out
}

// sortsArguments reports whether named arguments and lists of strings in them are
// sorted. buildifier does so only in build files. Elsewhere the order of the
// arguments is the order of evaluation, and a list can be any value. The default
// engine does not sort them in BUCK files either.
func sortsArguments(kind filekind.Kind) bool {
	switch kind {
	case filekind.KindBUILD, filekind.KindWORKSPACE, filekind.KindMODULE:
		return true
	}
	return false
}

// verifyCSTOutput parses out again and checks that it is the program in before
// with the same comments. The refactoring passes edit text, so a pass that
// joins code to a line comment changes the program without reporting an error.
//
// It does not check where a comment is attached.
func verifyCSTOutput(before *syntax.GreenNode, src, out []byte, path string, kind filekind.Kind) error {
	if bytes.Equal(src, out) {
		return nil
	}
	parsed := parser.ParseFile(out)
	for _, diagnostic := range parsed.Diagnostics() {
		if diagnostic.Severity == syntax.SeverityError {
			return fmt.Errorf("%w: %s: syntax error at byte %d of the output: %s", ErrInvalidFormattedOutput, path, diagnostic.Span.Start, diagnostic.Message)
		}
	}
	return verifySameProgram(before, parsed.Root().Green(), src, path, kind)
}

// verifySameProgram checks that after is the program in before, the tree of src, with the
// same comments.
func verifySameProgram(before, after *syntax.GreenNode, src []byte, path string, kind filekind.Kind) error {
	seed := maphash.MakeSeed()
	a := programHasher{
		seed:     seed,
		sorted:   sortsArguments(kind),
		comments: map[string]int{},
		stack:    new([]uint64),
	}
	b := programHasher{
		seed:     seed,
		sorted:   sortsArguments(kind),
		comments: map[string]int{},
		stack:    new([]uint64),
	}
	if loadsFirst(kind) && mayKeepSorted(src) {
		a.marked = keepSortedLists(before)
		b.marked = keepSortedLists(after)
		shareMarks(a, b, before, after)
	}
	sameProgram := a.node(before, elsewhere) == b.node(after, elsewhere)
	if !maps.Equal(a.comments, b.comments) {
		return fmt.Errorf("%w: %s: formatting changes the comments", ErrInvalidFormattedOutput, path)
	}
	if !sameProgram {
		return fmt.Errorf("%w: %s: formatting changes the program", ErrInvalidFormattedOutput, path)
	}
	return nil
}

// shareMarks marks a list in both trees if either has a mark on it. Formatting can move
// a "# keep sorted" to a place where it marks other lists. Lists are the same here if
// they have the same elements in any order.
func shareMarks(a, b programHasher, before, after *syntax.GreenNode) {
	if len(a.marked) == 0 && len(b.marked) == 0 {
		return
	}
	hasher := programHasher{
		seed:        a.seed,
		sorted:      a.sorted,
		sortedLists: true,
		comments:    map[string]int{}, // not used
		stack:       new([]uint64),
		// Lists in lists are hashed for each list around them.
		argumentMemo: map[argumentMemoKey]uint64{},
	}
	shared := map[uint64]bool{}
	for _, marked := range []map[*syntax.GreenNode]bool{a.marked, b.marked} {
		for list := range marked {
			shared[hasher.node(list, elsewhere)] = true
		}
	}
	var mark func(n *syntax.GreenNode, marked map[*syntax.GreenNode]bool)
	mark = func(n *syntax.GreenNode, marked map[*syntax.GreenNode]bool) {
		if n.Kind() == syntax.KindListExpr && !marked[n] && shared[hasher.node(n, elsewhere)] {
			marked[n] = true
		}
		for child := range n.Children() {
			if node, ok := child.Node(); ok {
				mark(node, marked)
			}
		}
	}
	mark(before, a.marked)
	mark(after, b.marked)
}

// verifyFStrings checks that out has the f-strings of src, byte for byte, and the same
// program around them. F-strings are an extension, not in the Starlark spec: see
// package fstring, which reads them apart from the CST parser.
func verifyFStrings(src, out []byte, path string, kind filekind.Kind) error {
	if bytes.Equal(src, out) {
		return nil
	}
	before, err := fstring.Rewrite(path, src)
	if err != nil {
		return fmt.Errorf("parsing %s: %w", path, err)
	}
	if len(before.FStrings) == 0 {
		return nil
	}
	after, err := fstring.Rewrite(path, out)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrInvalidFormattedOutput, path, err)
	}
	texts := func(src []byte, file *fstring.File) (texts []string) {
		for _, l := range file.FStrings {
			texts = append(texts, string(src[l.Start:l.End]))
		}
		slices.Sort(texts) // named arguments can move
		return texts
	}
	if !slices.Equal(texts(src, before), texts(out, after)) {
		return fmt.Errorf("%w: %s: formatting changes an f-string", ErrInvalidFormattedOutput, path)
	}
	parsed := parser.ParseFile(before.Src)
	return verifyCSTOutput(parsed.Root().Green(), before.Src, after.Src, path, kind)
}

// programHasher hashes a syntax tree without its layout and counts its
// comments. Trees that differ only in the changes the passes make on purpose
// have the same hash: quotes, trailing commas, semicolons, the indentation of docstrings,
// and the order of adjacent loads and load symbols. With sorted, the order of named
// arguments, repositories in use_repo, and strings in a list that is a named argument may
// differ too. In a list
// that the default engine sorts by the name of the argument, a repeated string may also
// be missing.
// With kept, the strings between two other items of any list may be in another
// order, and a string may be missing if the same one is further up in the list. That is
// for the statements in marked.
type programHasher struct {
	seed          maphash.Seed
	argumentOrder bool // normalize the permitted movement of starred arguments
	argumentMemo  map[argumentMemoKey]uint64
	sorted        bool
	marked        map[*syntax.GreenNode]bool // specific KindListExpr nodes marked with "# keep sorted"
	sortedLists   bool                       // treat every list as one in marked
	comments      map[string]int
	stack         *[]uint64 // the hashes of children, first those of the outer nodes
}

// place says what a node is in the tree.
type place int

const (
	elsewhere      place = iota
	selectDict           // first positional dictionary of select in a sorted argument
	functionBody         // the body of a def
	docstring            // the first statement of a body, or its expression
	argument             // a named argument, or its value
	sortedArgument       // a sortable named argument, including its + operands and select values
)

// placeOf returns the place of node, a child of n at place at.
func placeOf(node, n *syntax.GreenNode, at place) place {
	switch n.Kind() {
	case syntax.KindStatement:
		if node.Kind() == syntax.KindSuite && firstChildKind(n) == syntax.KindDefStmt {
			return functionBody
		}
		if at == docstring && node.Kind() == syntax.KindLiteralExpr {
			return docstring
		}
	case syntax.KindSuite:
		if at == functionBody && node == firstNode(n) {
			return docstring
		}
	case syntax.KindCallExpr:
		if node.Kind() != syntax.KindCallArg || firstChildKind(node) != syntax.KindAssignmentExpr {
			return elsewhere
		}
		if isSortedArgument(n, node) {
			return sortedArgument
		}
		return argument
	case syntax.KindBinaryExpr:
		if at == sortedArgument {
			for child := range n.Children() {
				if tok, ok := child.Token(); ok && tok.Kind() == syntax.KindPlus {
					return sortedArgument
				}
			}
		}
	case syntax.KindCallArg, syntax.KindAssignmentExpr:
		if at == selectDict && node.Kind() == syntax.KindDictExpr {
			for child := range node.Children() {
				if item, ok := child.Node(); ok && item.Kind() == syntax.KindComprehensionClause {
					return elsewhere
				}
			}
			return selectDict
		}
		if at >= argument {
			return at
		}
	}
	return elsewhere
}

// isSortedArgument reports whether buildtools sorts a list that is the value of arg, a
// named argument of call. It then also removes repeated strings.
func isSortedArgument(call, arg *syntax.GreenNode) bool {
	child, _ := arg.Child(0)
	assignment, _ := child.Node()
	name := identifier(assignment)
	return tables.IsSortableListArg[name] && !tables.SortableDenylist[identifier(call)+"."+name]
}

// identifier returns the name that is the first child of n, or "" if that is no name.
func identifier(n *syntax.GreenNode) string {
	if firstChildKind(n) != syntax.KindIdentifierExpr {
		return ""
	}
	child, _ := n.Child(0)
	name, _ := child.Node()
	child, _ = name.Child(0)
	token, _ := child.Token()
	return token.Text()
}

type argumentMemoKey struct {
	node        *syntax.GreenNode
	at          place
	sortedLists bool
}

// node returns the hash of n. If n is a list of strings, at says whether they may be
// permuted, and whether repeated ones may be missing. Then parentheses around a string
// do not count.
func (h programHasher) node(n *syntax.GreenNode, at place) uint64 {
	if h.argumentOrder {
		n = withoutParens(n)
	}
	if h.argumentMemo == nil {
		return h.nodeUncached(n, at)
	}
	key := argumentMemoKey{node: n, at: at, sortedLists: h.sortedLists}
	if hash, ok := h.argumentMemo[key]; ok {
		return hash
	}
	hash := h.nodeUncached(n, at)
	h.argumentMemo[key] = hash
	return hash
}

func (h programHasher) nodeUncached(n *syntax.GreenNode, at place) uint64 {
	if h.argumentOrder && n.Kind() == syntax.KindCallExpr {
		return h.callForArgumentOrder(n, at)
	}
	keptList := n.Kind() == syntax.KindListExpr && (h.sortedLists || h.marked[n])
	stringList := h.sorted && at >= argument && n.Kind() == syntax.KindListExpr && isStringList(n, at == sortedArgument)
	dropsRepeated := keptList || stringList && at == sortedArgument

	start := len(*h.stack)
	run := start // start of the current run of children that may be permuted
	var seen map[uint64]bool
	if dropsRepeated {
		seen = map[uint64]bool{}
	}
	add := func(hash uint64) { *h.stack = append(*h.stack, hash) }
	endRun := func() {
		hashes := *h.stack
		slices.Sort(hashes[run:])
		if dropsRepeated {
			hashes = append(hashes[:run], slices.DeleteFunc(hashes[run:], func(hash uint64) bool {
				repeated := seen[hash]
				seen[hash] = true
				return repeated
			})...)
			*h.stack = hashes
		}
		run = len(hashes)
	}

	useRepo := n.Kind() == syntax.KindCallExpr && identifier(n) == "use_repo"
	var afterColon bool
	arguments := 0
	for child := range n.Children() {
		if token, ok := child.Token(); ok {
			afterColon = token.Kind() == syntax.KindColon
			if hash, ok := h.token(token, at == docstring && n.Kind() == syntax.KindLiteralExpr); ok {
				endRun()
				add(hash)
				run = len(*h.stack)
			}
			continue
		}
		node, _ := child.Node()
		movable := false
		switch node.Kind() {
		case syntax.KindStatement:
			if n.Kind() == syntax.KindFile {
				movable = firstChildKind(node) == syntax.KindLoadStmt
			}
		case syntax.KindLoadBinding:
			movable = true
		case syntax.KindCallArg:
			arguments++
			movable = h.sorted && (firstChildKind(node) == syntax.KindAssignmentExpr || useRepo && arguments > 1)
		case syntax.KindLiteralExpr:
			movable = stringList
		}
		if dropsRepeated {
			if literal := stringInParens(node); literal != nil {
				h.countCommentsAround(literal, node)
				node, movable = literal, true
			}
		}
		if !movable {
			endRun()
		}
		// Only values of the first positional dictionary of select can be
		// sorted. Keys, additional arguments and ordinary dictionaries cannot.
		next := placeOf(node, n, at)
		if at == sortedArgument && n.Kind() == syntax.KindCallExpr && arguments == 1 &&
			node.Kind() == syntax.KindCallArg && firstChildKind(node) == syntax.KindDictExpr && identifier(n) == "select" {
			next = selectDict
		} else if at == selectDict && n.Kind() == syntax.KindDictExpr && afterColon {
			next = sortedArgument
		}
		afterColon = false
		add(h.node(node, next))
		if !movable {
			run = len(*h.stack)
		}
	}
	endRun()

	var hash maphash.Hash
	hash.SetSeed(h.seed)
	maphash.WriteComparable(&hash, n.Kind())
	for _, child := range (*h.stack)[start:] {
		maphash.WriteComparable(&hash, child)
	}
	*h.stack = (*h.stack)[:start]
	return hash.Sum64()
}

// callForArgumentOrder compares keyword and other arguments in separate
// sequences, because buildifier can move a starred argument past a keyword.
// Their order within each sequence remains significant.
func (h programHasher) callForArgumentOrder(n *syntax.GreenNode, at place) uint64 {
	var other, keywords []uint64
	var hash maphash.Hash
	hash.SetSeed(h.seed)
	maphash.WriteComparable(&hash, n.Kind())
	h = h.forCall(n)
	for child := range n.Children() {
		if tok, ok := child.Token(); ok {
			if value, ok := h.token(tok, false); ok {
				maphash.WriteComparable(&hash, value)
			}
			continue
		}
		node, _ := child.Node()
		value := h.node(node, placeOf(node, n, at))
		if node.Kind() != syntax.KindCallArg {
			maphash.WriteComparable(&hash, value)
			continue
		}
		if callArgKind(node) == "kw" {
			keywords = append(keywords, value)
		} else {
			other = append(other, value)
		}
	}
	maphash.WriteComparable(&hash, len(other))
	for _, value := range other {
		maphash.WriteComparable(&hash, value)
	}
	maphash.WriteComparable(&hash, len(keywords))
	for _, value := range keywords {
		maphash.WriteComparable(&hash, value)
	}
	return hash.Sum64()
}

// withoutParens returns the expression in the parentheses n, or else n. The tree
// already says how operators group, and the printer adds parentheses, as in
// -(-2). A tuple is another kind of node.
func withoutParens(n *syntax.GreenNode) *syntax.GreenNode {
	for n.Kind() == syntax.KindParenExpr {
		var inner *syntax.GreenNode
		count := 0
		for child := range n.Children() {
			if node, ok := child.Node(); ok {
				inner = node
				count++
			}
		}
		if count != 1 {
			break
		}
		n = inner
	}
	return n
}

// numberValue returns one spelling for the value of a number, or text if it has
// no value that can be read.
func numberValue(kind syntax.Kind, text string) string {
	if kind == syntax.KindInteger {
		// Base 0 reads 0x, 0o, 0b and the old octal form 0755.
		if value, ok := new(big.Int).SetString(text, 0); ok {
			return value.String()
		}
	} else if value, err := strconv.ParseFloat(text, 64); err == nil {
		return strconv.FormatFloat(value, 'g', -1, 64)
	} else if value, _, err := big.ParseFloat(text, 10, 53, big.ToNearestEven); err == nil {
		// Too large for a float64, as .5e999.
		return value.Text('p', 0)
	}
	return text
}

// countCommentsAround counts the comments of the parentheses n around literal.
func (h programHasher) countCommentsAround(literal, n *syntax.GreenNode) {
	for n != literal {
		var inner *syntax.GreenNode
		for child := range n.Children() {
			if token, ok := child.Token(); ok {
				h.token(token, false)
			} else {
				inner, _ = child.Node()
			}
		}
		n = inner
	}
}

// token counts the comments of t and returns its hash, or false if t is only
// layout. The indentation of a docstring does not count.
func (h programHasher) token(t *syntax.Token, isDocstring bool) (uint64, bool) {
	count := func(trivia syntax.Trivia) {
		if trivia.Kind() == syntax.TriviaComment {
			h.comments[strings.TrimRight(trivia.Text(), " \t\f")]++
		}
	}
	for trivia := range t.LeadingTrivia() {
		count(trivia)
	}
	for trivia := range t.TrailingTrivia() {
		count(trivia)
	}
	text := t.Text()
	switch t.Kind() {
	case syntax.KindInteger, syntax.KindFloat:
		// The argument-order guard compares values: the printer writes .5 as
		// 0.5 and 0755 as 0o755.
		if h.argumentOrder {
			text = numberValue(t.Kind(), text)
		}
	case syntax.KindNewline, syntax.KindIndent, syntax.KindDedent, syntax.KindEOF, syntax.KindSemi, syntax.KindComma:
		return 0, false
	case syntax.KindString, syntax.KindBytes:
		if isDocstring {
			text = withoutIndentation(text)
		}
		quote := strings.IndexAny(text, "\"'")
		if quote < 0 {
			break
		}
		raw := ""
		if strings.ContainsAny(text[:quote], "rR") {
			raw = "r"
		}
		// The argument-order guard compares values after formatting. The CST
		// unquoter also normalizes CRLF and escaped line continuations, which
		// buildtools may rewrite while formatting a non-raw string.
		if h.argumentOrder && raw == "" {
			if value, ok := syntax.Unquote(text); ok {
				text = value
				break
			}
		}
		if value, _, err := build.Unquote(raw + text[quote:]); err == nil {
			text = value
		}
	}
	var hash maphash.Hash
	hash.SetSeed(h.seed)
	maphash.WriteComparable(&hash, t.Kind())
	hash.WriteString(text)
	return hash.Sum64(), true
}

// withoutIndentation returns a string over several lines without what refactor.Layout can
// change in a docstring: the spaces that all lines but the first one start with, and spaces
// at line ends. A space behind a backslash there counts, because the backslash would join two
// lines without it. Tabs always count.
func withoutIndentation(text string) string {
	if !strings.HasSuffix(text, `"""`) && !strings.HasSuffix(text, "'''") {
		return text
	}
	quotes := text[len(text)-3:]
	lines := strings.Split(strings.TrimSuffix(text, quotes), "\n")
	last := len(lines) - 1
	common := len(text)
	for i, line := range lines {
		if i == 0 {
			continue
		}
		if i < last { // behind the last line are the quotes
			line = trimLineEnd(line)
			lines[i] = line
		}
		if strings.TrimSpace(line) != "" {
			common = min(common, len(line)-len(strings.TrimLeft(line, " ")))
		}
	}
	for i, line := range lines {
		if i > 0 {
			spaces := len(line) - len(strings.TrimLeft(line, " "))
			lines[i] = line[min(common, spaces):]
		}
	}
	return strings.Join(lines, "\n") + quotes
}

// trimLineEnd returns a line of a string without the spaces at its end, unless they are behind
// a backslash.
func trimLineEnd(line string) string {
	line, isWindows := strings.CutSuffix(line, "\r")
	if trimmed := strings.TrimRight(line, " "); !strings.HasSuffix(trimmed, `\`) {
		line = trimmed
	}
	if isWindows {
		line += "\r"
	}
	return line
}

// firstNode returns the first child of n that is a node, or nil.
func firstNode(n *syntax.GreenNode) *syntax.GreenNode {
	for child := range n.Children() {
		if node, ok := child.Node(); ok {
			return node
		}
	}
	return nil
}

func firstChildKind(n *syntax.GreenNode) syntax.Kind {
	child, ok := n.Child(0)
	if !ok {
		return syntax.KindUnknown
	}
	if node, ok := child.Node(); ok {
		return node.Kind()
	}
	return syntax.KindUnknown
}

// mayKeepSorted reports whether src can have a list with "# keep sorted", which the
// engines sort in all files of Bazel and Buck2.
func mayKeepSorted[T string | []byte](src T) bool {
	return bytes.Contains(bytes.ToLower([]byte(src)), []byte("keep sorted"))
}

// keepSortedLists returns the specific KindListExpr nodes of file that carry a
// "# keep sorted" comment, matching how buildtools/CST attaches comments:
//
//   - on an assignment statement (x = [...]), a named call argument (k = [...]),
//     or a dict entry ("k": [...]), marking lists in its RHS/value;
//   - on or directly inside the list expression itself (before '[', after '[',
//     on an element, or directly after ']').
//
// Other lists in the same call, dict, or def body are left unmarked.
func keepSortedLists(file *syntax.GreenNode) map[*syntax.GreenNode]bool {
	var tokens []*syntax.Token
	firstTok := map[*syntax.GreenNode]int{}
	lastTok := map[*syntax.GreenNode]int{}

	var index func(n *syntax.GreenNode)
	index = func(n *syntax.GreenNode) {
		start := len(tokens)
		for child := range n.Children() {
			if tok, ok := child.Token(); ok {
				tokens = append(tokens, tok)
			} else if node, ok := child.Node(); ok {
				index(node)
			}
		}
		if len(tokens) > start {
			firstTok[n] = start
			lastTok[n] = len(tokens) - 1
		}
	}
	index(file)

	// beforeHas reports whether leading trivia of node n (excluding any
	// same-line suffix comment belonging to the preceding token) contains
	// "# keep sorted".
	beforeHas := func(n *syntax.GreenNode) bool {
		idx, ok := firstTok[n]
		if !ok {
			return false
		}
		leading := tokens[idx].LeadingTriviaSlice()
		if idx > 0 {
			if nl := slices.IndexFunc(leading, isNewline); nl >= 0 {
				leading = leading[nl+1:]
			} else {
				return false
			}
		}
		return slices.ContainsFunc(leading, saysKeepSorted)
	}

	// afterHas reports whether a same-line suffix comment or directly-below
	// comment (before a blank line, or when adjacent to the end of the node)
	// after node n contains "# keep sorted".
	afterHas := func(n *syntax.GreenNode, allowNextLine bool) bool {
		idx, ok := lastTok[n]
		if !ok {
			return false
		}
		if slices.ContainsFunc(tokens[idx].TrailingTriviaSlice(), saysKeepSorted) {
			return true
		}
		// A KindStatement ends with its terminating KindNewline token, whose
		// leading trivia holds any same-line suffix comment (e.g. `x = {...}  # keep sorted`).
		if tokens[idx].Kind() == syntax.KindNewline &&
			slices.ContainsFunc(tokens[idx].LeadingTriviaSlice(), saysKeepSorted) {
			return true
		}
		next := idx + 1
		// A trailing comma on the same line sits before any same-line suffix
		// comment (for example `],  # keep sorted` or `a = [...],  # keep sorted`).
		if next < len(tokens) && tokens[next].Kind() == syntax.KindComma &&
			!slices.ContainsFunc(tokens[next].LeadingTriviaSlice(), isNewline) {
			if slices.ContainsFunc(tokens[next].LeadingTriviaSlice(), saysKeepSorted) ||
				slices.ContainsFunc(tokens[next].TrailingTriviaSlice(), saysKeepSorted) {
				return true
			}
			next++
		}
		if next >= len(tokens) {
			return false
		}
		var rest []syntax.Trivia
		if tokens[next].Kind() == syntax.KindNewline {
			// Same-line suffix comments sit in the leading trivia of the
			// statement-terminating KindNewline token.
			if slices.ContainsFunc(tokens[next].LeadingTriviaSlice(), saysKeepSorted) ||
				slices.ContainsFunc(tokens[next].TrailingTriviaSlice(), saysKeepSorted) {
				return true
			}
			if !allowNextLine {
				return false
			}
			next++
			if next >= len(tokens) {
				return false
			}
			rest = tokens[next].LeadingTriviaSlice()
		} else {
			leading := tokens[next].LeadingTriviaSlice()
			// Same-line suffix comments appear before the first newline.
			nl := slices.IndexFunc(leading, isNewline)
			if nl < 0 {
				if slices.ContainsFunc(leading, saysKeepSorted) {
					return true
				}
				if !allowNextLine || tokens[idx].Kind() != syntax.KindNewline {
					return false
				}
				rest = leading
			} else {
				if slices.ContainsFunc(leading[:nl], saysKeepSorted) {
					return true
				}
				if !allowNextLine {
					return false
				}
				rest = leading[nl+1:]
			}
		}
		// Directly-below comments appear on lines immediately after n before a
		// blank line (or before EOF / block end). Skip zero-width KindDedent
		// tokens because comments at the end of a suite can attach to the
		// token following the dedent.
		for next < len(tokens) && tokens[next].Kind() == syntax.KindDedent {
			if slices.ContainsFunc(rest, saysKeepSorted) {
				return true
			}
			next++
			if next >= len(tokens) {
				return false
			}
			rest = tokens[next].LeadingTriviaSlice()
		}
		blank := -1
		for i := 0; i < len(rest)-1; i++ {
			if rest[i].Kind() == syntax.TriviaNewline && rest[i+1].Kind() == syntax.TriviaNewline {
				blank = i
				break
			}
		}
		if blank >= 0 {
			return slices.ContainsFunc(rest[:blank], saysKeepSorted)
		}
		// At EOF, any trailing comment belongs to n.
		if tokens[next].Kind() == syntax.KindEOF {
			return slices.ContainsFunc(rest, saysKeepSorted)
		}
		return false
	}

	marked := map[*syntax.GreenNode]bool{}
	var markListsIn func(n *syntax.GreenNode)
	markListsIn = func(n *syntax.GreenNode) {
		if n.Kind() == syntax.KindListExpr {
			marked[n] = true
		}
		// Match buildtools' markLists(e): a "# keep sorted" on an assignment,
		// keyword argument, or dict entry applies to every list expression
		// inside its RHS/value (for example inside select({...})), without
		// spilling into sibling statements, sibling call arguments, or sibling
		// dict entries.
		for child := range n.Children() {
			if node, ok := child.Node(); ok {
				markListsIn(node)
			}
		}
	}

	// listHasOwnMark reports whether any token directly inside list (not inside
	// a nested list, call, or dict) carries "# keep sorted".
	listHasOwnMark := func(list *syntax.GreenNode) bool {
		if beforeHas(list) || afterHas(list, false) {
			return true
		}
		var scan func(n *syntax.GreenNode, root bool) bool
		scan = func(n *syntax.GreenNode, root bool) bool {
			for i, child := range slices.Collect(n.Children()) {
				if tok, ok := child.Token(); ok {
					// Skip the opening '[' token's leading trivia (already checked by beforeHas).
					if !(root && i == 0) {
						if slices.ContainsFunc(tok.LeadingTriviaSlice(), saysKeepSorted) ||
							slices.ContainsFunc(tok.TrailingTriviaSlice(), saysKeepSorted) {
							return true
						}
					}
					continue
				}
				node, _ := child.Node()
				switch node.Kind() {
				case syntax.KindListExpr, syntax.KindCallExpr, syntax.KindDictExpr:
					// Check leading trivia of a nested element itself (e.g.
					// "# keep sorted" right before the first element), but do
					// not descend into comments inside the nested structure.
					if idx, ok := firstTok[node]; ok {
						if slices.ContainsFunc(tokens[idx].LeadingTriviaSlice(), saysKeepSorted) {
							return true
						}
					}
				default:
					if scan(node, false) {
						return true
					}
				}
			}
			return false
		}
		return scan(list, true)
	}

	var walk func(n *syntax.GreenNode)
	walk = func(n *syntax.GreenNode) {
		switch n.Kind() {
		case syntax.KindStatement:
			if firstChildKind(n) == syntax.KindAssignmentExpr {
				if beforeHas(n) || afterHas(n, true) {
					if assign := firstNode(n); assign != nil {
						var rhs *syntax.GreenNode
						for child := range assign.Children() {
							if node, ok := child.Node(); ok {
								rhs = node
							}
						}
						if rhs != nil {
							markListsIn(rhs)
						}
					}
				}
			}
		case syntax.KindCallArg:
			if firstChildKind(n) == syntax.KindAssignmentExpr && (beforeHas(n) || afterHas(n, false)) {
				if assign := firstNode(n); assign != nil {
					var rhs *syntax.GreenNode
					for child := range assign.Children() {
						if node, ok := child.Node(); ok {
							rhs = node
						}
					}
					if rhs != nil {
						markListsIn(rhs)
					}
				}
			}
		case syntax.KindDictExpr:
			var key *syntax.GreenNode
			seenColon := false
			for child := range n.Children() {
				if tok, ok := child.Token(); ok {
					switch tok.Kind() {
					case syntax.KindColon:
						seenColon = true
					case syntax.KindComma:
						key, seenColon = nil, false
					}
					continue
				}
				node, _ := child.Node()
				if !seenColon {
					key = node
				} else {
					if (key != nil && beforeHas(key)) || beforeHas(node) || afterHas(node, false) {
						markListsIn(node)
					}
					key, seenColon = nil, false
				}
			}
		case syntax.KindListExpr:
			if listHasOwnMark(n) {
				marked[n] = true
			}
		}
		for child := range n.Children() {
			if node, ok := child.Node(); ok {
				walk(node)
			}
		}
	}
	walk(file)
	return marked
}

func saysKeepSorted(t syntax.Trivia) bool { return mayKeepSorted(t.Text()) }

func isNewline(t syntax.Trivia) bool { return t.Kind() == syntax.TriviaNewline }

// stringInParens returns the string literal that n is, or that is in the parentheses
// n. Of a build file, the default engine removes these.
func stringInParens(n *syntax.GreenNode) *syntax.GreenNode {
	for n.Kind() == syntax.KindParenExpr {
		var inner *syntax.GreenNode
		for child := range n.Children() {
			if node, ok := child.Node(); ok {
				inner = node
			}
		}
		if inner == nil {
			return nil
		}
		n = inner
	}
	if n.Kind() != syntax.KindLiteralExpr {
		return nil
	}
	literal, _ := n.Child(0)
	if token, ok := literal.Token(); !ok || token.Kind() != syntax.KindString {
		return nil
	}
	return n
}

// isStringList reports whether all items of list are strings, with inParens also in
// parentheses.
func isStringList(list *syntax.GreenNode, inParens bool) bool {
	for child := range list.Children() {
		node, ok := child.Node()
		if !ok {
			continue
		}
		if node.Kind() != syntax.KindLiteralExpr && !inParens || stringInParens(node) == nil {
			return false
		}
	}
	return true
}
