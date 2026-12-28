// Package lintrules collects the lint rules for the command and editor.
package lintrules

import (
	"bytes"
	"fmt"
	"strconv"
	"sync"

	"github.com/albertocavalcante/starlark-cst-go/ast"
	"github.com/albertocavalcante/starlark-cst-go/parser"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
	hir "github.com/albertocavalcante/starlark-hir-go"
	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/hirhost"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"github.com/albertocavalcante/sky/internal/starlark/linter/buildtools"
	"github.com/albertocavalcante/sky/internal/starlark/treewalk"
)

// All includes the native Sky rules alongside Buildtools warnings.
func All(host builtins.EnvironmentProvider) []*linter.Rule {
	return append(buildtools.AllRules(), cartesianExpansion(host, 1_000_000))
}

func cartesianExpansion(host builtins.EnvironmentProvider, limit uint64) *linter.Rule {
	rule := &linter.Rule{
		Name:        "cartesian-expansion",
		Category:    "performance",
		Severity:    linter.SeverityWarning,
		ExactEnable: true,
		Doc:         fmt.Sprintf("Enable by name to flag list comprehensions over two literal ranges with more than %d candidate pairs.", limit),
	}
	rule.Run = func(p *linter.Pass) (any, error) {
		// A shebang may select an interpreter whose bindings the file's
		// dialect alone cannot describe.
		if host == nil || p.DialectUnsure || bytes.HasPrefix(p.Content, []byte("#!")) {
			return nil, nil
		}
		// Both parsers see the driver's BOM-stripped snapshot. Only build the
		// semantic model if a syntactic candidate crosses the threshold.
		model := sync.OnceValue(func() *hir.Model {
			env, known := host.Environment(p.Dialect, p.FileKind)
			if !known || !env.StandardRange || cancelled(p) {
				return nil
			}
			tree := parser.ParseFile(p.Content)
			if cancelled(p) || len(tree.Diagnostics()) != 0 {
				return nil
			}
			file, ok := ast.AsFile(tree.Root())
			if !ok {
				return nil
			}
			return hir.New(file, "", hirhost.Of(env))
		})
		treewalk.Walk(p.File, func(node build.Expr, _ []build.Expr) {
			c, ok := node.(*build.Comprehension)
			if !ok || cancelled(p) || !pairShape(c) {
				return
			}
			a, x := literalRange(c.Clauses[0])
			b, y := literalRange(c.Clauses[1])
			if a*b <= limit {
				return
			}
			m := model()
			if m == nil || !builtinRange(m, x) || !builtinRange(m, y) || cancelled(p) {
				return
			}
			msg := fmt.Sprintf("%d × %d = %d candidate pairs per complete evaluation, above the threshold of %d.", a, b, a*b, limit)
			if len(c.Clauses) == 3 {
				msg += " The final filter runs once per pair."
			}
			start, end := c.Span()
			p.Report(linter.Finding{
				Rule: rule.Name, Category: rule.Category, Severity: rule.Severity, Message: msg,
				Line: start.Line, Column: start.LineRune, EndLine: end.Line, EndColumn: end.LineRune,
			})
		})
		if cancelled(p) {
			return nil, p.Context.Err()
		}
		return nil, nil
	}
	return rule
}

func cancelled(p *linter.Pass) bool { return p.Context != nil && p.Context.Err() != nil }

// pairShape allows only a trailing filter. An intervening condition
// would change how many times the second loop runs.
func pairShape(c *build.Comprehension) bool {
	if c.Curly {
		return false
	}
	if len(c.Clauses) == 3 {
		_, ok := c.Clauses[2].(*build.IfClause)
		return ok
	}
	return len(c.Clauses) == 2
}

func builtinRange(model *hir.Model, at syntax.Span) bool {
	sym, ok := model.SymbolAt(at)
	return ok && sym.Kind == hir.SymbolBuiltin && sym.Name == "range"
}

// A zero count also covers unsupported iterables. Nine decimal digits per
// operand keep the product within uint64 without evaluating either range.
func literalRange(clause build.Expr) (uint64, syntax.Span) {
	var zero syntax.Span
	loop, ok := clause.(*build.ForClause)
	if !ok {
		return 0, zero
	}
	if _, ok := loop.Vars.(*build.Ident); !ok {
		return 0, zero
	}
	call, ok := loop.X.(*build.CallExpr)
	if !ok || len(call.List) != 1 {
		return 0, zero
	}
	id, ok := call.X.(*build.Ident)
	if !ok || id.Name != "range" {
		return 0, zero
	}
	lit, ok := call.List[0].(*build.LiteralExpr)
	if !ok || len(lit.Token) == 0 || len(lit.Token) > 9 || lit.Token[0] == '0' {
		return 0, zero
	}
	n, err := strconv.ParseUint(lit.Token, 10, 32)
	if err != nil {
		return 0, zero
	}
	start, end := id.Span()
	return n, syntax.Span{Start: start.Byte, End: end.Byte}
}
