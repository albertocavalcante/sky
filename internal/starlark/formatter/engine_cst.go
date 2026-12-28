package formatter

import (
	"bytes"
	"fmt"
	"hash/maphash"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	bazel "github.com/albertocavalcante/bazel-cst-go"
	bzlbuildifier "github.com/albertocavalcante/bazel-cst-go/format/buildifier"
	buck2buildifier "github.com/albertocavalcante/buck2-cst-go/format/buildifier"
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
	return e.formatVerified(src, path, kind, func(parsed parser.Tree, src []byte, kind filekind.Kind) ([]byte, *syntax.Tree, error) {
		return formatCST(parsed, src, kind, e.light)
	})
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
	return out, tree, nil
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
	a := programHasher{
		seed:     maphash.MakeSeed(),
		sorted:   sortsArguments(kind),
		comments: map[string]int{},
		stack:    new([]uint64),
	}
	if loadsFirst(kind) && mayKeepSorted(src) {
		a.marked = keepSortedStatements(before)
	}
	b := a
	b.comments = map[string]int{}
	sameProgram := a.node(before, elsewhere) == b.node(after, elsewhere)
	if !maps.Equal(a.comments, b.comments) {
		return fmt.Errorf("%w: %s: formatting changes the comments", ErrInvalidFormattedOutput, path)
	}
	if !sameProgram {
		return fmt.Errorf("%w: %s: formatting changes the program", ErrInvalidFormattedOutput, path)
	}
	return nil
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
	seed     maphash.Seed
	sorted   bool
	marked   []bool // the statements of the file with "# keep sorted", see keepSortedStatements
	kept     bool   // in a marked statement
	comments map[string]int
	stack    *[]uint64 // the hashes of children, first those of the outer nodes
}

// place says what a node is in the tree.
type place int

const (
	elsewhere      place = iota
	topLevel             // a statement of the file, or its expression
	functionBody         // the body of a def
	docstring            // the first statement of a body, or its expression
	argument             // a named argument, or its value
	sortedArgument       // an argument of a top-level call that is sorted by its name
)

// placeOf returns the place of node, a child of n at place at.
func placeOf(node, n *syntax.GreenNode, at place) place {
	switch n.Kind() {
	case syntax.KindFile:
		return topLevel
	case syntax.KindStatement:
		if at == topLevel && node.Kind() == syntax.KindCallExpr {
			return topLevel
		}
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
		if at == topLevel && isSortedArgument(n, node) {
			return sortedArgument
		}
		return argument
	case syntax.KindCallArg, syntax.KindAssignmentExpr:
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

// node returns the hash of n. If n is a list of strings, at says whether they may be
// permuted, and whether repeated ones may be missing. Then parentheses around a string
// do not count.
func (h programHasher) node(n *syntax.GreenNode, at place) uint64 {
	keptList := h.kept && n.Kind() == syntax.KindListExpr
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
	arguments := 0
	statements := 0 // of the file, without loads
	for child := range n.Children() {
		if token, ok := child.Token(); ok {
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
				h.kept = !movable && statements < len(h.marked) && h.marked[statements]
				if !movable {
					statements++
				}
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
		add(h.node(node, placeOf(node, n, at)))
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

// keepSortedStatements reports which statements of file have a comment "keep sorted".
// It leaves out the loads, which have no lists and can change places. Which list the
// comment is for does not matter here: the tests compare that with buildtools.
//
// A comment on a line between two statements can belong to either, so it counts for both.
func keepSortedStatements(file *syntax.GreenNode) []bool {
	var marked []bool
	above, current := -1, -1 // -1 is a load, or no statement
	mark := func(statement int, trivia []syntax.Trivia) {
		if statement >= 0 && slices.ContainsFunc(trivia, saysKeepSorted) {
			marked[statement] = true
		}
	}
	isFirst := false // the next token is the first one of current, and not of the file
	visit := func(t *syntax.Token) {
		leading := t.LeadingTriviaSlice()
		if isFirst {
			mark(above, leading)
			// What comes before the line break is behind the statement above.
			leading = leading[max(0, slices.IndexFunc(leading, isNewline)):]
		}
		isFirst = false
		mark(current, leading)
	}
	for i, child := range slices.Collect(file.Children()) {
		node, ok := child.Node()
		if !ok {
			token, _ := child.Token()
			visit(token)
			continue
		}
		above, current, isFirst = current, -1, i > 0
		if firstChildKind(node) != syntax.KindLoadStmt {
			current = len(marked)
			marked = append(marked, false)
		}
		visitTokens(node, visit)
	}
	return marked
}

func saysKeepSorted(t syntax.Trivia) bool { return mayKeepSorted(t.Text()) }

func isNewline(t syntax.Trivia) bool { return t.Kind() == syntax.TriviaNewline }

func visitTokens(n *syntax.GreenNode, visit func(*syntax.Token)) {
	for child := range n.Children() {
		if token, ok := child.Token(); ok {
			visit(token)
		} else if node, ok := child.Node(); ok {
			visitTokens(node, visit)
		}
	}
}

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
