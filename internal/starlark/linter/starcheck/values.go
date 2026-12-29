package starcheck

import (
	"fmt"
	"maps"
	"math/big"
	"path"
	"slices"

	"github.com/bazel-contrib/buildtools/v10/build"
	"go.starlark.net/starlark"

	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"github.com/albertocavalcante/sky/internal/starlark/linter/lintrules"
	"github.com/albertocavalcante/sky/internal/starlark/treewalk"
)

// node is a read-only value of a check: a part of the linted file, or the
// context. at is nil for the file and the context.
type node struct {
	typ   string
	at    build.Expr
	attrs starlark.StringDict
}

var _ starlark.HasAttrs = (*node)(nil)

func (n *node) String() string        { return "<" + n.typ + ">" }
func (n *node) Type() string          { return n.typ }
func (n *node) Freeze()               {}
func (n *node) Truth() starlark.Bool  { return true }
func (n *node) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable type: %s", n.typ) }
func (n *node) AttrNames() []string   { return slices.Sorted(maps.Keys(n.attrs)) }
func (n *node) Attr(name string) (starlark.Value, error) {
	return n.attrs[name], nil // nil is "no such attribute"
}

// syntaxNodes are the calls and loads of a file, built once for all checks:
// building them again for each use would cost more than the steps it takes.
type syntaxNodes struct {
	calls []*node
	names []string           // the written name of each call, or ""
	index map[build.Expr]int // of each call
	loads []starlark.Value
}

func readSyntax(file *build.File) *syntaxNodes {
	found := &syntaxNodes{index: map[build.Expr]int{}}
	if file == nil {
		return found
	}
	treewalk.Walk(file, func(expr build.Expr, _ []build.Expr) {
		switch expr := expr.(type) {
		case *build.LoadStmt:
			found.loads = append(found.loads, loadValue(expr))
		case *build.CallExpr:
			name, _, _ := lintrules.CallName(expr)
			found.index[expr] = len(found.calls)
			found.calls = append(found.calls, callValue(expr, name))
			found.names = append(found.names, name)
		}
	})
	return found
}

func fileValue(p *linter.Pass, relativePath string) *node {
	syntax := func() *syntaxNodes {
		return linter.Shared(p, func() *syntaxNodes { return readSyntax(p.File) })
	}
	return &node{typ: "file", attrs: starlark.StringDict{
		"path":    starlark.String(relativePath),
		"kind":    starlark.String(p.FileKind),
		"dialect": starlark.String(p.Dialect),
		// True when the dialect is a guess.
		"dialect_unsure": starlark.Bool(p.DialectUnsure),
		"calls": callsBuiltin(func() ([]*node, []string) {
			found := syntax()
			return found.calls, found.names
		}),
		"defs": starlark.NewBuiltin("defs", func(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			if err := starlark.UnpackArgs(b.Name(), args, kwargs); err != nil {
				return nil, err
			}
			defs := linter.Shared(p, func() defNodes { return readDefs(p.File, p.Content, syntax()) })
			return starlark.NewList(slices.Clone(defs)), nil
		}),
		"loads": starlark.NewBuiltin("loads", func(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			if err := starlark.UnpackArgs(b.Name(), args, kwargs); err != nil {
				return nil, err
			}
			return starlark.NewList(slices.Clone(syntax().loads)), nil
		}),
	}}
}

// callsBuiltin is calls(pattern) over the calls that source returns.
func callsBuiltin(source func() ([]*node, []string)) *starlark.Builtin {
	return starlark.NewBuiltin("calls", func(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var pattern string
		if err := starlark.UnpackArgs(b.Name(), args, kwargs, "pattern?", &pattern); err != nil {
			return nil, err
		}
		// An empty pattern is not the same as none.
		all := len(args)+len(kwargs) == 0
		if _, err := path.Match(pattern, ""); err != nil || !all && pattern == "" {
			return nil, fmt.Errorf("calls: bad pattern %q", pattern)
		}
		calls, names := source()
		var out []starlark.Value
		for i, call := range calls {
			// Only calls(), without a pattern, has the calls of no name.
			if matched, _ := path.Match(pattern, names[i]); all || matched && names[i] != "" {
				out = append(out, call)
			}
		}
		return starlark.NewList(out), nil
	})
}

func callValue(call *build.CallExpr, name string) *node {
	line, _ := call.Span()
	var positional starlark.Tuple
	var starArgs, starKwargs bool
	keywords := map[string]*node{}
	for _, arg := range call.List {
		switch arg := arg.(type) {
		case *build.AssignExpr:
			if key, ok := arg.LHS.(*build.Ident); ok {
				keywords[key.Name] = exprValue(arg.RHS)
			}
		case *build.UnaryExpr:
			switch arg.Op {
			case "*":
				starArgs = true
			case "**":
				starKwargs = true
			default:
				positional = append(positional, exprValue(arg))
			}
		default:
			positional = append(positional, exprValue(arg))
		}
	}
	nameArgument := func(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (string, error) {
		var key string
		err := starlark.UnpackArgs(b.Name(), args, kwargs, "name", &key)
		return key, err
	}
	return &node{typ: "call", at: call, attrs: starlark.StringDict{
		"name": starlark.String(name),
		"line": starlark.MakeInt(line.Line),
		"args": positional,
		// Whether the call passes *args or **kwargs, which args and arg do not show.
		"has_star_args":   starlark.Bool(starArgs),
		"has_star_kwargs": starlark.Bool(starKwargs),
		"arg": starlark.NewBuiltin("arg", func(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			key, err := nameArgument(b, args, kwargs)
			if value, ok := keywords[key]; ok && err == nil {
				return value, nil
			}
			return starlark.None, err
		}),
		"surely_lacks": starlark.NewBuiltin("surely_lacks", func(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			key, err := nameArgument(b, args, kwargs)
			return starlark.Bool(err == nil && len(lintrules.MissingArgs(call, []string{key})) > 0), err
		}),
	}}
}

// exprValue describes an expression as written; nothing is evaluated. "kind" is
// string, int, bool, none, list, tuple, dict, name, call or other. "value" is
// None unless the expression is a literal, and "items" is None unless it is a
// list or a tuple.
func exprValue(expr build.Expr) *node {
	expr = unparen(expr)
	kind, name := "other", ""
	var value, items starlark.Value = starlark.None, starlark.None
	list := func(elements []build.Expr) starlark.Value {
		out := make(starlark.Tuple, len(elements))
		for i, element := range elements {
			out[i] = exprValue(element)
		}
		return out
	}
	switch expr := expr.(type) {
	case *build.UnaryExpr:
		literal, ok := unparen(expr.X).(*build.LiteralExpr)
		if ok && (expr.Op == "-" || expr.Op == "+") {
			if number, ok := new(big.Int).SetString(literal.Token, 0); ok {
				if expr.Op == "-" {
					number.Neg(number)
				}
				kind, value = "int", starlark.MakeBigInt(number)
			}
		}
	case *build.StringExpr:
		kind, value = "string", starlark.String(expr.Value)
	case *build.LiteralExpr:
		if number, ok := new(big.Int).SetString(expr.Token, 0); ok {
			kind, value = "int", starlark.MakeBigInt(number)
		}
	case *build.Ident:
		switch expr.Name {
		case "True", "False":
			kind, value = "bool", starlark.Bool(expr.Name == "True")
		case "None":
			kind = "none"
		default:
			kind, name = "name", expr.Name
		}
	case *build.ListExpr:
		kind, items = "list", list(expr.List)
	case *build.TupleExpr:
		kind, items = "tuple", list(expr.List)
	case *build.DictExpr:
		kind = "dict"
	case *build.CallExpr:
		kind = "call"
		name, _, _ = lintrules.CallName(expr)
	}
	return &node{typ: "value", at: expr, attrs: starlark.StringDict{
		"kind":  starlark.String(kind),
		"name":  starlark.String(name),
		"value": value,
		"items": items,
	}}
}

// unparen removes parentheses. A sign may have no operand.
func unparen(expr build.Expr) build.Expr {
	for {
		paren, ok := expr.(*build.ParenExpr)
		if !ok {
			return expr
		}
		expr = paren.X
	}
}

func loadValue(load *build.LoadStmt) *node {
	symbols := make(starlark.Tuple, len(load.From))
	for i, from := range load.From {
		symbols[i] = &node{typ: "symbol", at: from, attrs: starlark.StringDict{
			"name":  starlark.String(from.Name),
			"local": starlark.String(load.To[i].Name),
		}}
	}
	return &node{typ: "load", at: load, attrs: starlark.StringDict{
		"module":  starlark.String(load.Module.Value),
		"symbols": symbols,
	}}
}
