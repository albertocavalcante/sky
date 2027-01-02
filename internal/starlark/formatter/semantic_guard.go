package formatter

import (
	"bytes"
	"fmt"
	"hash/maphash"
	"maps"
	"slices"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	cstparser "github.com/albertocavalcante/starlark-cst-go/parser"
	cstsyntax "github.com/albertocavalcante/starlark-cst-go/syntax"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/annotation"
)

// A formatter may make dialect-specific structural changes (such as sorting
// rule attributes or normalizing Bazel labels), so compare the binding of
// unary not to the operators that bind tighter than it independently of those
// rewrites.
type operatorBinding struct {
	operator                        syntax.Token
	enclosingNot, leftNot, rightNot int
}

func verifyNotBindings(src, out []byte, path string) error {
	if !bytes.Contains(src, []byte("not")) || bytes.Equal(src, out) {
		return nil
	}
	plainSrc, hasNot := plainSource(src)
	if !hasNot {
		return nil
	}
	plainOut, _ := plainSource(out)
	opts := &syntax.FileOptions{}
	before, err := annotation.Parse(opts, path, plainSrc, 0, annotation.Bazel)
	if err != nil {
		// An unrelated dialect extension can prevent the runtime parser
		// from checking a risky expression. Refuse an unverified rewrite.
		return fmt.Errorf("%w: %s: cannot verify the operand of not: %w", ErrInvalidFormattedOutput, path, err)
	}
	after, err := annotation.Parse(opts, path, plainOut, 0, annotation.Bazel)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrInvalidFormattedOutput, path, err)
	}
	if !maps.Equal(operatorBindings(before.File), operatorBindings(after.File)) {
		return fmt.Errorf("%w: %s: formatting changes the operand of not", ErrInvalidFormattedOutput, path)
	}
	return nil
}

// plainSource replaces what does not matter for operators and what the runtime
// parser can reject: the values of strings and numbers, such as "\d" in Buck2 and
// 0644, and the names async and await. It also replaces f-strings, "..." and the
// "/" in parameters, which are extensions of Buck2 and not in the Starlark spec.
// The other checks compare their text.
//
// Every token keeps its place, so that an error names the right line. hasNot
// reports whether src has the operator not.
func plainSource(src []byte) (plain []byte, hasNot bool) {
	plain = bytes.Clone(src)
	var previous cstsyntax.Kind
	var previousSpan cstsyntax.Span
	for kind, span := range lexer.Spans(src) {
		text := plain[span.Start:span.End]
		switch kind {
		case cstsyntax.KindNot:
			hasNot = true
		case cstsyntax.KindString, cstsyntax.KindBytes, cstsyntax.KindFString:
			blankString(text)
		case cstsyntax.KindInteger, cstsyntax.KindFloat, cstsyntax.KindEllipsis:
			fill(text, "0")
		case cstsyntax.KindSlash:
			// An operator cannot follow a comma.
			if previous == cstsyntax.KindComma {
				fill(text, "")
				fill(plain[previousSpan.Start:previousSpan.End], "")
			}
		default:
			if name := string(text); name == "async" || name == "await" {
				fill(text, "name")
			}
		}
		previous, previousSpan = kind, span
	}
	return plain, hasNot
}

// fill replaces text with the shorter value and spaces.
func fill(text []byte, value string) {
	for i := copy(text, value); i < len(text); i++ {
		text[i] = ' '
	}
}

// blankString replaces a string literal with one that has only spaces and the
// same line breaks. The prefix moves to the end, because a space in front of a
// statement would indent it.
func blankString(literal []byte) {
	prefix := max(0, bytes.IndexAny(literal, `"'`))
	copy(literal, literal[prefix:])
	fill(literal[len(literal)-prefix:], "")
	literal = literal[:len(literal)-prefix]
	quote := 1
	if len(literal) >= 6 && literal[1] == literal[0] && literal[2] == literal[0] {
		quote = 3
	}
	for i := quote; i < len(literal)-quote; i++ {
		escape := literal[i] == '\\' && (literal[i+1] == '\n' || literal[i+1] == '\r')
		switch {
		case escape && bytes.HasPrefix(literal[i+1:], []byte("\r\n")):
			i += 2
		case escape:
			i++
		case quote == 3 && (literal[i] == '\n' || literal[i] == '\r'):
		default:
			literal[i] = ' '
		}
	}
}

func operatorBindings(file *syntax.File) map[operatorBinding]int {
	bindings := make(map[operatorBinding]int)
	var ancestors []syntax.Node
	syntax.Walk(file, func(node syntax.Node) bool {
		if node == nil {
			ancestors = ancestors[:len(ancestors)-1]
			return true
		}
		if expr, ok := node.(*syntax.BinaryExpr); ok && bindsTighterThanNot(expr.Op) {
			binding := operatorBinding{
				operator: expr.Op,
				leftNot:  leadingNot(expr.X),
				rightNot: leadingNot(expr.Y),
			}
			for i := len(ancestors) - 1; i >= 0; i-- {
				switch parent := ancestors[i].(type) {
				case *syntax.ParenExpr:
					continue
				case *syntax.UnaryExpr:
					if parent.Op == syntax.NOT {
						binding.enclosingNot++
						continue
					}
				}
				break
			}
			if binding.enclosingNot+binding.leftNot+binding.rightNot != 0 {
				bindings[binding]++
			}
		}
		ancestors = append(ancestors, node)
		return true
	})
	return bindings
}

func leadingNot(expr syntax.Expr) int {
	count := 0
	for {
		switch n := expr.(type) {
		case *syntax.ParenExpr:
			expr = n.X
		case *syntax.UnaryExpr:
			if n.Op != syntax.NOT {
				return count
			}
			count++
			expr = n.X
		default:
			return count
		}
	}
}

func bindsTighterThanNot(op syntax.Token) bool {
	return op != syntax.AND && op != syntax.OR
}

// verifyCallArguments checks that formatting a non-build file did not change the
// arguments of calls, and did not reorder positional and starred arguments among
// themselves or keyword arguments among themselves. Starlark evaluates arguments
// left to right, so reordering arguments can change runtime behavior when
// arguments invoke functions. Moving *args relative to keyword arguments
// (buildifier's reorderarguments rewrite) is permitted.
//
// Values are compared without layout, quoting, the spelling of numbers and
// parentheses. The function that is called is not compared.
//
// buildifier sorts lists of strings, and drops repeated ones, in calls to
// visibility and where a "keep sorted" comment says so. This check does not work
// out which lists such a comment covers: in a file that has one, it compares
// neither the order nor the repetitions of strings in any list. The same holds
// for every list inside a call to visibility, in all files.
//
// Build files are not checked here: buildifier sorts their arguments and lists,
// and shortens their labels.
func verifyCallArguments(src, out []byte, path string) error {
	if !bytes.ContainsRune(src, '(') || bytes.Equal(src, out) {
		return nil
	}
	beforeTree := cstparser.ParseFile(src)
	afterTree := cstparser.ParseFile(out)
	seed := maphash.MakeSeed()
	sortedLists := mayKeepSorted(src)
	before := callArguments(beforeTree.Root().Green(), seed, sortedLists)
	after := callArguments(afterTree.Root().Green(), seed, sortedLists)
	if !slices.EqualFunc(before, after, func(a, b callArgs) bool {
		return slices.Equal(a.pos, b.pos) && slices.Equal(a.kw, b.kw)
	}) {
		return fmt.Errorf("%w: %s: formatting changes call arguments or their order", ErrInvalidFormattedOutput, path)
	}
	return nil
}

// callArgs has the hashes of the arguments of one call.
type callArgs struct {
	pos []uint64 // positional and starred
	kw  []uint64 // name and value
}

func callArguments(root *cstsyntax.GreenNode, seed maphash.Seed, sortedLists bool) []callArgs {
	var calls []callArgs
	hasher := programHasher{seed: seed, argumentOrder: true, argumentMemo: map[argumentMemoKey]uint64{}, sortedLists: sortedLists, comments: map[string]int{}, stack: new([]uint64)}
	var walk func(n *cstsyntax.GreenNode, hasher programHasher)
	walk = func(n *cstsyntax.GreenNode, hasher programHasher) {
		if n.Kind() == cstsyntax.KindCallExpr {
			hasher = hasher.forCall(n)
			var args callArgs
			for child := range n.Children() {
				node, ok := child.Node()
				if !ok || node.Kind() != cstsyntax.KindCallArg {
					continue
				}
				switch callArgKind(node) {
				case "kw":
					args.kw = append(args.kw, hasher.node(node, elsewhere))
				case "pos", "star":
					args.pos = append(args.pos, hasher.node(node, elsewhere))
				}
			}
			if len(args.pos) > 0 || len(args.kw) > 0 {
				calls = append(calls, args)
			}
		}
		var keywords []*cstsyntax.GreenNode
		for child := range n.Children() {
			if node, ok := child.Node(); ok {
				if n.Kind() == cstsyntax.KindCallExpr && node.Kind() == cstsyntax.KindCallArg && callArgKind(node) == "kw" {
					keywords = append(keywords, node)
					continue
				}
				walk(node, hasher)
			}
		}
		for _, node := range keywords {
			walk(node, hasher)
		}
	}
	walk(root, hasher)
	return calls
}

// forCall returns the hasher for the arguments of call. In .bzl files,
// buildifier sorts the lists of strings given to visibility.
func (h programHasher) forCall(call *cstsyntax.GreenNode) programHasher {
	if identifier(call) == "visibility" {
		h.sortedLists = true
	}
	return h
}

// callArgKind returns "kw", "pos" or "star", or "" for an empty argument.
func callArgKind(arg *cstsyntax.GreenNode) string {
	first, ok := arg.Child(0)
	if !ok {
		return ""
	}
	if node, ok := first.Node(); ok {
		if node.Kind() == cstsyntax.KindAssignmentExpr {
			return "kw"
		}
		return "pos"
	}
	// Starred (*args) or double-starred (**kwargs) arguments start with a token.
	return "star"
}
