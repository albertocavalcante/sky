package index

import (
	"sort"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/treewalk"
)

// ExtractFile extracts index data from a parsed build.File.
func ExtractFile(f *build.File, path string, kind filekind.Kind) *File {
	return &File{
		Path:    path,
		Kind:    kind,
		Defs:    extractDefs(f, path),
		Loads:   extractLoads(f, path),
		Calls:   extractCalls(f, path),
		Assigns: extractAssigns(f, path),
	}
}

// extractDefs extracts function definitions from a file.
func extractDefs(f *build.File, path string) []Def {
	var defs []Def

	for _, stmt := range f.Stmt {
		defStmt, ok := stmt.(*build.DefStmt)
		if !ok {
			continue
		}

		params := extractParams(defStmt.Params)
		docstring := extractDocstring(defStmt.Body)

		start, _ := defStmt.Span()
		defs = append(defs, Def{
			Name:      defStmt.Name,
			File:      path,
			Line:      start.Line,
			Params:    params,
			Docstring: docstring,
		})
	}

	return defs
}

// extractParams extracts parameter names from a function's parameter list.
func extractParams(params []build.Expr) []string {
	var names []string

	for _, param := range params {
		if name, op := build.GetParamName(param); name != "" { // it is empty for a lone *
			names = append(names, op+name)
		}
	}

	return names
}

// extractDocstring extracts the docstring from a function body.
// Returns empty string if no docstring is present.
func extractDocstring(body []build.Expr) string {
	if len(body) == 0 {
		return ""
	}

	// Check if the first statement is a string literal (docstring)
	firstStmt := body[0]
	strLit, ok := firstStmt.(*build.StringExpr)
	if !ok {
		return ""
	}

	return strLit.Value
}

// extractLoads extracts load statements from a file.
func extractLoads(f *build.File, path string) []Load {
	var loads []Load

	for _, stmt := range f.Stmt {
		loadStmt, ok := stmt.(*build.LoadStmt)
		if !ok {
			continue
		}

		symbols := make(map[string]string)
		for i, from := range loadStmt.From {
			to := loadStmt.To[i]
			// from.Name is the exported name, to.Name is the local alias
			symbols[to.Name] = from.Name
		}

		start, _ := loadStmt.Span()
		loads = append(loads, Load{
			Module:  loadStmt.Module.Value,
			Symbols: symbols,
			File:    path,
			Line:    start.Line,
			Offset:  start.Byte,
		})
	}

	return loads
}

// extractCalls collects named calls at every expression depth in source order.
func extractCalls(f *build.File, path string) []Call {
	var nodes []*build.CallExpr
	var calls []Call
	var values fileValues
	treewalk.Walk(f, func(expr build.Expr, stack []build.Expr) {
		values.add(expr, stack)
		call, ok := expr.(*build.CallExpr)
		if !ok {
			return
		}
		name := extractFunctionName(call.X)
		if name == "" {
			return
		}
		start, _ := call.Span()
		nodes = append(nodes, call)
		calls = append(calls, Call{
			Function: name,
			File:     path,
			Line:     start.Line,
			Offset:   call.ListStart.Byte,
		})
	})
	values.sort()
	for i, call := range nodes {
		calls[i].Args = values.args(call.List)
	}
	return calls
}

// fileValues holds the strings, numbers and names of a file by position. The
// arguments of nested calls share it, so that deep nesting costs no copies.
type fileValues struct {
	offsets []int
	texts   []string
}

// add records expr if it is a string, a number or a name. stack holds the
// expressions around it.
func (v *fileValues) add(expr build.Expr, stack []build.Expr) {
	var parent build.Expr
	if len(stack) > 0 {
		parent = stack[len(stack)-1]
	}
	switch e := expr.(type) {
	case *build.StringExpr:
		v.put(e.Start, e.Value)
	case *build.LiteralExpr:
		if sign, ok := parent.(*build.UnaryExpr); ok && sign.Op == "-" {
			v.put(e.Start, "-"+e.Token)
			return
		}
		v.put(e.Start, e.Token)
	case *build.Ident:
		if _, ok := parent.(*build.DotExpr); ok {
			return // part of a longer name
		}
		if assign, ok := parent.(*build.AssignExpr); ok && assign.LHS == expr {
			return // the name of an argument
		}
		v.put(e.NamePos, e.Name)
	case *build.DotExpr:
		if _, ok := parent.(*build.DotExpr); ok {
			return
		}
		v.put(e.NamePos, extractFunctionName(e))
	}
}

func (v *fileValues) put(pos build.Position, text string) {
	v.offsets = append(v.offsets, pos.Byte)
	v.texts = append(v.texts, text)
}

func (v *fileValues) sort() { sort.Stable(byOffset{v}) }

type byOffset struct{ *fileValues }

func (v byOffset) Len() int           { return len(v.offsets) }
func (v byOffset) Less(i, j int) bool { return v.offsets[i] < v.offsets[j] }
func (v byOffset) Swap(i, j int) {
	v.offsets[i], v.offsets[j] = v.offsets[j], v.offsets[i]
	v.texts[i], v.texts[j] = v.texts[j], v.texts[i]
}

// args returns the arguments of a call. v must be sorted.
func (v *fileValues) args(list []build.Expr) []Arg {
	args := make([]Arg, 0, len(list))
	for _, expr := range list {
		var arg Arg
		if assign, ok := expr.(*build.AssignExpr); ok {
			name, ok := assign.LHS.(*build.Ident)
			if !ok {
				continue
			}
			arg.Name, expr = name.Name, assign.RHS
		} else if unary, ok := expr.(*build.UnaryExpr); ok && (unary.Op == "*" || unary.Op == "**") {
			arg.Unpack = unary.Op
		}
		start, end := expr.Span()
		from, to := sort.SearchInts(v.offsets, start.Byte), sort.SearchInts(v.offsets, end.Byte)
		arg.Values = v.texts[from:to:to]
		args = append(args, arg)
	}
	return args
}

// extractFunctionName extracts the function name from a call expression.
func extractFunctionName(expr build.Expr) string {
	switch e := expr.(type) {
	case *build.Ident:
		return e.Name
	case *build.DotExpr:
		// Handle method calls like native.cc_library
		baseName := extractFunctionName(e.X)
		if baseName != "" {
			return baseName + "." + e.Name
		}
		return e.Name
	}
	return ""
}

// extractAssigns extracts top-level assignments from a file.
func extractAssigns(f *build.File, path string) []Assign {
	var assigns []Assign

	for _, stmt := range f.Stmt {
		assignExpr, ok := stmt.(*build.AssignExpr)
		if !ok {
			continue
		}

		// Extract the assigned name(s)
		start, _ := assignExpr.Span()
		for _, id := range AssignmentIdentifiers(assignExpr.LHS) {
			assigns = append(assigns, Assign{
				Name:   id.Name,
				File:   path,
				Line:   start.Line,
				Offset: id.NamePos.Byte,
			})
		}
	}

	return assigns
}

// AssignmentIdentifiers returns binding identifiers from the left-hand side of an assignment.
func AssignmentIdentifiers(expr build.Expr) []*build.Ident {
	switch e := expr.(type) {
	case *build.Ident:
		return []*build.Ident{e}
	case *build.TypedIdent: // "a: int = 1", an extension that is not in the Starlark spec
		return AssignmentIdentifiers(e.Ident)
	case *build.ParenExpr:
		return AssignmentIdentifiers(e.X)
	case *build.TupleExpr:
		// Tuple unpacking: a, b = ...
		var names []*build.Ident
		for _, item := range e.List {
			names = append(names, AssignmentIdentifiers(item)...)
		}
		return names
	case *build.ListExpr:
		// List unpacking: [a, b] = ...
		var names []*build.Ident
		for _, item := range e.List {
			names = append(names, AssignmentIdentifiers(item)...)
		}
		return names
	}
	return nil
}
