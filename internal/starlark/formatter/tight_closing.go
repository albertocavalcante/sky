package formatter

import (
	"bytes"
	"slices"

	"github.com/albertocavalcante/starlark-cst-go/parser"
	"github.com/albertocavalcante/starlark-cst-go/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// TightClosing returns the engine with the closing brackets of buildifier before
// 10.3.0. Hosts that include one have a formatter with this style:
//
//	def f(
//	        a,
//	        **b):  ← no comma, and no line of its own
//	    g(
//	        a,
//	        **b    ← no comma behind *args and **kwargs
//	    )
//
// In a def with a comment between the last parameter and the bracket, only the comma goes.
// Versions 10.1.0 and 10.2.0 do the same. 8.5.1 and older ones move the comment behind "):".
func TightClosing(engine Engine) Engine {
	if _, ok := engine.(tightClosing); ok {
		return engine
	}
	return tightClosing{engine}
}

type tightClosing struct{ Engine }

func (e tightClosing) Format(src []byte, path string, kind filekind.Kind) ([]byte, error) {
	out, _, err := e.format(src, path, kind)
	return out, err
}

func (e tightClosing) format(src []byte, path string, kind filekind.Kind) ([]byte, string, error) {
	// The old versions ignore the line of the bracket when they decide if the parameters
	// stay on one line. An engine does not, so the bracket moves before it runs.
	if closed := tightenClosing(src, syntax.KindDefStmt); !bytes.Equal(closed, src) {
		if r := FormatSource(e.Engine, closed, path, kind); r.Err == nil && r.Note == "" {
			return tightenClosing(r.Formatted, syntax.KindDefStmt, syntax.KindCallExpr), "", nil
		}
	}
	// A message or a file that only gets its line ends cleaned needs the original.
	r := FormatSource(e.Engine, src, path, kind)
	if r.Err != nil || r.Note != "" {
		return r.Formatted, r.Note, r.Err
	}
	return tightenClosing(r.Formatted, syntax.KindDefStmt, syntax.KindCallExpr), "", nil
}

// tightenClosing closes the brackets of these kinds of nodes. It only removes commas that
// end a list of arguments or parameters, and blanks, so the program stays the same.
func tightenClosing(src []byte, kinds ...syntax.Kind) []byte {
	if !bytes.Contains(src, []byte("\n")) || !bytes.Contains(src, []byte(")")) {
		return src
	}
	code, _ := bytes.CutPrefix(src, byteOrderMark)
	mark := len(src) - len(code)
	parsed := parser.ParseFile(code)
	tree := parsed.SyntaxTree()
	if hasSyntaxError(tree) {
		return src
	}
	// Brackets can be nested, but the cuts are between the last item of a list and its
	// bracket, so they never overlap.
	cut := map[int]int{} // start to end
	for _, node := range tree.Walk() {
		if !slices.Contains(kinds, node.Kind()) {
			continue
		}
		if start, end, ok := closingCut(node, code); ok {
			cut[mark+start] = mark + end
		}
	}
	if len(cut) == 0 {
		return src
	}
	out := make([]byte, 0, len(src))
	for i := 0; i < len(src); {
		if end, ok := cut[i]; ok {
			i = end
			continue
		}
		out = append(out, src[i])
		i++
	}
	return out
}

// closingCut returns what to remove before the closing bracket of a call or a def.
func closingCut(node syntax.RedNode, src []byte) (start, end int, ok bool) {
	var last, comma, closing syntax.Span // of the last item and what follows it
	var starred bool
	for child := range node.Children() {
		if item, isNode := child.Node(); isNode {
			last, comma = item.Span(), syntax.Span{}
			first, _ := item.FirstToken()
			starred = first.Kind() == syntax.KindStar || first.Kind() == syntax.KindStarStar
			continue
		}
		token, _ := child.Token()
		switch token.Kind() {
		case syntax.KindLParen:
			last = syntax.Span{}
		case syntax.KindComma:
			comma = token.Span()
		case syntax.KindRParen:
			closing = token.Span()
		}
		if closing.End > 0 {
			break
		}
	}
	if last.End == 0 || closing.End == 0 {
		return 0, 0, false
	}
	between := src[last.End:closing.Start]
	if !bytes.Contains(between, []byte("\n")) {
		return 0, 0, false
	}
	if node.Kind() == syntax.KindDefStmt {
		if len(bytes.Trim(between, ", \t\r\n")) == 0 {
			return last.End, closing.Start, true
		}
		return comma.Start, comma.End, comma.End > 0
	}
	return comma.Start, comma.End, starred && comma.End > 0
}
