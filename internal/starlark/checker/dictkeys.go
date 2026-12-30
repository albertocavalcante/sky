package checker

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
)

// maxDictKeyDepth bounds recursion when canonicalizing nested literal tuples
// so adversarial inputs cannot exhaust the stack.
const maxDictKeyDepth = 64

// duplicateDictKeys reports duplicate literal keys inside dictionary
// expressions (including inside select({...})).
//
// Neither go.starlark.net/resolve nor buildtools/v10/warn checks for duplicate
// dictionary keys statically; Bazel rejects them as a hard error during
// loading, while starlark-go parses and resolves them cleanly and only rejects
// them at evaluation time (SETDICTUNIQ). Consequently, Bazel dialects report
// SeverityError while non-Bazel dialects report SeverityWarning.
//
// Arguments to assert.fails(...) are skipped so intentional negative tests
// (such as assert.fails(lambda: {"a": 1, "a": 2}, ...)) are not flagged.
func (c *Checker) duplicateDictKeys(f *syntax.File, idx *fileIndex) []Diagnostic {
	severity := c.staticBugSeverity(f)
	var diagnostics []Diagnostic
	checkDict := func(dict *syntax.DictExpr) {
		seen := make(map[string]RelatedLocation, len(dict.List))
		for _, item := range dict.List {
			entry, ok := item.(*syntax.DictEntry)
			if !ok {
				continue
			}
			canon, display, ok := literalDictKey(entry.Key, 0)
			if !ok {
				continue
			}
			start, end := dictKeySpan(entry.Key)
			if first, dup := seen[canon]; dup {
				diagnostics = append(diagnostics, Diagnostic{
					Pos:      start,
					End:      end,
					Related:  &first,
					Severity: severity,
					Code:     "duplicate-dict-key",
					Message:  fmt.Sprintf("duplicate dict key %s (first seen at %d:%d)", display, first.Pos.Line, first.Pos.Col),
				})
				continue
			}
			seen[canon] = RelatedLocation{Pos: start, End: end, Label: "first key"}
		}
	}
	if !idx.hasAssertFails {
		for _, dict := range idx.dicts {
			if len(dict.List) >= 2 {
				checkDict(dict)
			}
		}
		return diagnostics
	}
	syntax.Walk(f, func(n syntax.Node) bool {
		if isAssertFailsCall(n) {
			return false
		}
		if dict, ok := n.(*syntax.DictExpr); ok && len(dict.List) >= 2 {
			checkDict(dict)
		}
		return true
	})
	return diagnostics
}

// literalDictKey returns a prefix-free canonical encoding and human-readable
// display form for a statically known Starlark dict key literal.
//
// Supported literal forms: strings, bytes, integers (including unary +/-),
// unshadowed universal True/False/None, and tuples of literal keys. Any other
// expression (dynamic variables, calls, comprehensions, shadowed True/False/None)
// returns ok=false and is skipped.
func literalDictKey(expr syntax.Expr, depth int) (canon, display string, ok bool) {
	if depth > maxDictKeyDepth || expr == nil {
		return "", "", false
	}
	expr = unparen(expr)
	switch e := expr.(type) {
	case *syntax.Literal:
		switch e.Token {
		case syntax.STRING:
			s, ok := e.Value.(string)
			if !ok {
				return "", "", false
			}
			return "s" + strconv.Itoa(len(s)) + ":" + s, strconv.Quote(s), true
		case syntax.BYTES:
			s, ok := e.Value.(string)
			if !ok {
				return "", "", false
			}
			return "b" + strconv.Itoa(len(s)) + ":" + s, "b" + strconv.Quote(s), true
		case syntax.INT:
			dec, ok := intLiteralDecimal(e)
			if !ok {
				return "", "", false
			}
			return "i" + strconv.Itoa(len(dec)) + ":" + dec, dec, true
		}
	case *syntax.UnaryExpr:
		if e.Op == syntax.PLUS || e.Op == syntax.MINUS {
			n, ok := signedIntLiteral(e, depth)
			if !ok {
				return "", "", false
			}
			dec := n.String()
			return "i" + strconv.Itoa(len(dec)) + ":" + dec, dec, true
		}
	case *syntax.Ident:
		// True, False, and None are predeclared universals in Starlark, not
		// keywords; only treat them as literals when they resolve to a builtin
		// (Universal or Predeclared) so local/global/parameter/load shadowing
		// is never misclassified.
		if !isBuiltinConstantIdent(e) {
			return "", "", false
		}
		switch e.Name {
		case "True":
			return "B1", "True", true
		case "False":
			return "B0", "False", true
		case "None":
			return "N", "None", true
		}
	case *syntax.TupleExpr:
		var canonBuf strings.Builder
		canonBuf.WriteString("t")
		canonBuf.WriteString(strconv.Itoa(len(e.List)))
		canonBuf.WriteByte('(')
		displays := make([]string, 0, len(e.List))
		for _, elem := range e.List {
			c, d, ok := literalDictKey(elem, depth+1)
			if !ok {
				return "", "", false
			}
			canonBuf.WriteString(c)
			displays = append(displays, d)
		}
		canonBuf.WriteByte(')')
		switch len(displays) {
		case 0:
			display = "()"
		case 1:
			display = "(" + displays[0] + ",)"
		default:
			display = "(" + strings.Join(displays, ", ") + ")"
		}
		return canonBuf.String(), display, true
	}
	return "", "", false
}

// dictKeySpan returns the exclusive [start, end) span of a dict key expression.
// starlark-go's TupleExpr.Span returns Rparen without advancing past ')', unlike
// ParenExpr, Literal, and Ident; adjust when end equals Rparen so SARIF and
// editor underlines cover the closing parenthesis of '()'.
func dictKeySpan(expr syntax.Expr) (syntax.Position, syntax.Position) {
	start, end := expr.Span()
	if tup, ok := expr.(*syntax.TupleExpr); ok && tup.Lparen.IsValid() && tup.Rparen.IsValid() && end == tup.Rparen {
		end.Col++
	}
	return start, end
}

// isBuiltinConstantIdent reports whether id resolved to a builtin binding
// (Universal or Predeclared), i.e., was not shadowed by a local, parameter,
// cell, free, or global/loaded name.
func isBuiltinConstantIdent(id *syntax.Ident) bool {
	b, ok := id.Binding.(*resolve.Binding)
	return ok && (b.Scope == resolve.Universal || b.Scope == resolve.Predeclared)
}

// intLiteralDecimal returns the canonical base-10 string of a syntax.INT literal.
func intLiteralDecimal(lit *syntax.Literal) (string, bool) {
	switch v := lit.Value.(type) {
	case int64:
		return strconv.FormatInt(v, 10), true
	case *big.Int:
		if v == nil {
			return "", false
		}
		return v.String(), true
	default:
		return "", false
	}
}

// signedIntLiteral evaluates nested unary +/- and parentheses around an integer
// literal into a canonical *big.Int.
func signedIntLiteral(expr syntax.Expr, depth int) (*big.Int, bool) {
	if depth > maxDictKeyDepth || expr == nil {
		return nil, false
	}
	expr = unparen(expr)
	switch e := expr.(type) {
	case *syntax.Literal:
		if e.Token != syntax.INT {
			return nil, false
		}
		switch v := e.Value.(type) {
		case int64:
			return big.NewInt(v), true
		case *big.Int:
			if v == nil {
				return nil, false
			}
			return new(big.Int).Set(v), true
		}
	case *syntax.UnaryExpr:
		if e.Op != syntax.PLUS && e.Op != syntax.MINUS {
			return nil, false
		}
		n, ok := signedIntLiteral(e.X, depth+1)
		if !ok {
			return nil, false
		}
		if e.Op == syntax.MINUS {
			n.Neg(n)
		}
		return n, true
	}
	return nil, false
}
