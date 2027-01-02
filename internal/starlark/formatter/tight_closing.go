package formatter

import (
	"bytes"

	"github.com/albertocavalcante/starlark-cst-go/parser"
	"github.com/albertocavalcante/starlark-cst-go/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// TightClosing returns the engine with the closing brackets of older versions of
// buildifier, such as 8.5.1. Hosts that include one have a formatter with this style:
//
//	def f(
//	        a,
//	        **b):  ← no comma, and no line of its own
//	    g(
//	        a,
//	        **b    ← no comma behind *args and **kwargs
//	    )
//
// A def with a comment between the last parameter and the bracket stays as it is.
// The old versions move the comment out of the parameters.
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
	r := FormatSource(e.Engine, src, path, kind)
	if r.Err != nil || r.Note != "" {
		return r.Formatted, r.Note, r.Err
	}
	return tightenClosing(r.Formatted), "", nil
}

// tightenClosing changes src, which is formatted. It only removes commas that end a list
// of arguments or parameters, and blanks, so the program stays the same.
func tightenClosing(src []byte) []byte {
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
	kind := node.Kind()
	if kind != syntax.KindCallExpr && kind != syntax.KindDefStmt {
		return 0, 0, false
	}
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
	if kind == syntax.KindDefStmt {
		return last.End, closing.Start, len(bytes.Trim(between, ", \t\n")) == 0
	}
	return comma.Start, comma.End, starred && comma.End > 0
}
