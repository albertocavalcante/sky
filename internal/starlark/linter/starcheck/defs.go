package starcheck

import (
	"bytes"
	"slices"

	"github.com/bazel-contrib/buildtools/v10/build"
	"go.starlark.net/starlark"

	"github.com/albertocavalcante/sky/internal/starlark/treewalk"
)

// defNodes are the functions of a file, built for the first check that asks.
type defNodes []starlark.Value

func readDefs(file *build.File, content []byte, syntax *syntaxNodes) defNodes {
	var defs defNodes
	if file == nil {
		return defs
	}
	for _, stmt := range file.Stmt {
		if def, ok := stmt.(*build.DefStmt); ok {
			defs = append(defs, defValue(def, content, syntax))
		}
	}
	return defs
}

func defValue(def *build.DefStmt, content []byte, syntax *syntaxNodes) *node {
	var params starlark.Tuple
	named := map[string]*node{}
	var varargs, kwargs starlark.Value = starlark.None, starlark.None
	keywordOnly := false
	for _, param := range def.Params {
		name, value, star := readParam(param)
		if star == "*" {
			keywordOnly = true
		}
		// A bare "*" is not a parameter, nor is what the parser lets through
		// in the list and Starlark does not.
		if name == "" || star != "" && star != "*" && star != "**" {
			continue
		}
		attrs := starlark.StringDict{
			"name":         starlark.String(name),
			"line":         line(param),
			"required":     starlark.Bool(star == "" && value == nil),
			"default":      starlark.None,
			"keyword_only": starlark.Bool(star == "" && keywordOnly),
		}
		if value != nil {
			attrs["default"] = exprValue(value)
		}
		read := &node{typ: "param", at: param, attrs: attrs}
		switch star {
		case "*":
			varargs = read
		case "**":
			kwargs = read
		default:
			params = append(params, read)
			named[name] = read
		}
	}
	calls := func() ([]*node, []string) {
		var found []*node
		var names []string
		for _, stmt := range def.Body {
			treewalk.Walk(stmt, func(expr build.Expr, _ []build.Expr) {
				if i, ok := syntax.index[expr]; ok {
					found = append(found, syntax.calls[i])
					names = append(names, syntax.names[i])
				}
			})
		}
		return found, names
	}
	// A finding about a function marks "def name", not its whole body.
	start, _ := def.Span()
	header := &build.Ident{NamePos: start, Name: defHeader(content, start.Byte, def.Name)}
	return &node{typ: "def", at: header, attrs: starlark.StringDict{
		"name":      starlark.String(def.Name),
		"line":      starlark.MakeInt(start.Line),
		"docstring": docstring(def),
		"params":    params,
		"varargs":   varargs,
		"kwargs":    kwargs,
		"calls":     callsBuiltin(calls),
		"param": starlark.NewBuiltin("param", func(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var name string
			err := starlark.UnpackArgs(b.Name(), args, kwargs, "name", &name)
			if found, ok := named[name]; ok && err == nil {
				return found, nil
			}
			return starlark.None, err
		}),
	}}
}

// defHeader is the source from "def" to the end of the name, which may have
// more than one space or a line break in between.
func defHeader(content []byte, start int, name string) string {
	if start >= 0 && start < len(content) {
		if rest := content[start:]; bytes.HasPrefix(rest, []byte("def")) {
			if at := bytes.Index(rest[len("def"):], []byte(name)); at >= 0 {
				return string(rest[:len("def")+at+len(name)])
			}
		}
	}
	return "def " + name
}

// readParam takes a parameter apart: its name, its default if it has one, and
// "*" or "**" for one that collects arguments.
func readParam(param build.Expr) (name string, value build.Expr, star string) {
	switch param := param.(type) {
	case *build.Ident:
		return param.Name, nil, ""
	case *build.TypedIdent:
		return readParam(param.Ident)
	case *build.AssignExpr:
		name, _, _ = readParam(param.LHS)
		return name, param.RHS, ""
	case *build.UnaryExpr:
		if param.X != nil {
			name, _, _ = readParam(param.X)
		}
		return name, nil, param.Op
	}
	return "", nil, ""
}

func line(expr build.Expr) starlark.Value {
	start, _ := expr.Span()
	return starlark.MakeInt(start.Line)
}

// docstring is the string that begins the body, after any comments, or None.
func docstring(def *build.DefStmt) starlark.Value {
	body := def.Body
	body = body[max(0, slices.IndexFunc(body, func(stmt build.Expr) bool {
		_, comment := stmt.(*build.CommentBlock)
		return !comment
	})):]
	if len(body) > 0 {
		if text, ok := unparen(body[0]).(*build.StringExpr); ok {
			return starlark.String(text.Value)
		}
	}
	return starlark.None
}
