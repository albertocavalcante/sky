// Package members resolves fields and methods of directly assigned values.
package members

import (
	"github.com/albertocavalcante/starlark-cst-go/ast"
	"github.com/albertocavalcante/starlark-cst-go/parser"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
	hir "github.com/albertocavalcante/starlark-hir-go"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/hirhost"
)

// Field points to the keyword that declares a field in this source snapshot.
type Field struct {
	Name string
	Span syntax.Span
}

// Set contains either declared fields with source spans or host methods.
type Set struct {
	Fields  []Field
	Methods []string
}

// At resolves the bare receiver of a selector to one preceding assignment.
// Offsets and returned spans are bytes in src, without a byte order mark.
func At(src []byte, receiver syntax.Span, env builtins.Environment) Set {
	tree := parser.ParseFile(src)
	file, ok := ast.AsFile(tree.Root())
	if !ok {
		return Set{}
	}
	node, ok := file.Node().NodeAt(receiver.Start)
	if !ok || node.Kind() != syntax.KindIdentifierExpr || node.Span() != receiver {
		return Set{}
	}
	parent, ok := node.Parent()
	if !ok || parent.Kind() != syntax.KindSelectorExpr || parent.Span().Start != receiver.Start {
		return Set{}
	}

	model := hir.New(file, "", hirhost.Of(env))
	sym, ok := model.SymbolAt(receiver)
	if !ok || (sym.Kind != hir.SymbolGlobal && sym.Kind != hir.SymbolLocal) {
		return Set{}
	}
	defs := model.Definitions(sym)
	if len(defs) != 1 {
		return Set{}
	}
	value, ok := assignedValue(file, defs[0].Span)
	if !ok || value.Node().Span().End > receiver.Start {
		return Set{}
	}
	// Errors elsewhere in the buffer do not invalidate this assignment.
	end := value.Node().Span().End
	for _, d := range tree.Diagnostics() {
		if d.Span.Start >= defs[0].Span.Start && d.Span.Start <= end {
			return Set{}
		}
	}
	call, ok := value.AsCall()
	if !ok {
		return Set{Methods: literalMethods(value.Node(), env.LiteralMethods)}
	}
	if env.StructConstructor == "" {
		return Set{}
	}
	callee, ok := call.Callee()
	if !ok || callee.Kind() != syntax.KindIdentifierExpr {
		return Set{}
	}
	constructor, ok := model.SymbolAt(callee.Node().Span())
	if !ok || constructor.Kind != hir.SymbolBuiltin || constructor.Name != env.StructConstructor {
		return Set{}
	}
	return Set{Fields: namedFields(call)}
}

func literalMethods(node syntax.RedNode, methods builtins.LiteralMethods) []string {
	switch node.Kind() {
	case syntax.KindLiteralExpr:
		if token, ok := node.FirstToken(); ok && token.Kind() == syntax.KindString {
			return methods.String
		}
	case syntax.KindListExpr:
		return methods.List
	case syntax.KindDictExpr:
		return methods.Dict
	}
	return nil
}

// Only a plain assignment directly in a file or function is unconditional.
// An assignment in a branch or loop needs flow analysis.
func assignedValue(file ast.File, decl syntax.Span) (ast.Expression, bool) {
	left, ok := file.Node().NodeAt(decl.Start)
	if !ok || left.Kind() != syntax.KindIdentifierExpr || left.Span() != decl {
		return ast.Expression{}, false
	}
	node, ok := left.Parent()
	if !ok || node.Kind() != syntax.KindAssignmentExpr {
		return ast.Expression{}, false
	}
	stmt, ok := node.Parent()
	if !ok || stmt.Kind() != syntax.KindStatement {
		return ast.Expression{}, false
	}
	for ancestor := range stmt.Ancestors() {
		if ancestor.Kind() == syntax.KindSuite {
			owner, ok := ancestor.Parent()
			if !ok || !owner.HasChildOfKind(syntax.KindDefStmt) {
				return ast.Expression{}, false
			}
		}
	}
	expr, _ := ast.AsExpression(node)
	assign, _ := expr.AsAssignment()
	op, ok := assign.Operator()
	if !ok || op.Kind() != syntax.KindAssign {
		return ast.Expression{}, false
	}
	return assign.Right()
}

func namedFields(call ast.CallExpression) []Field {
	var fields []Field
	seen := map[string]bool{}
	for _, arg := range call.ArgumentNodes() {
		// Unpacking and repeated keywords make the field set uncertain.
		name, ok := arg.Name()
		if !ok || seen[name.Text()] {
			return nil
		}
		seen[name.Text()] = true
		start := arg.Node().Span().Start
		fields = append(fields, Field{Name: name.Text(), Span: syntax.Span{Start: start, End: start + len(name.Text())}})
	}
	return fields
}
