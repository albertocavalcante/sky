// Package structfields finds named fields of a directly assigned struct.
package structfields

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

// At resolves the bare receiver of a selector to one preceding assignment.
// Offsets and returned spans are bytes in src, without a byte order mark.
func At(src []byte, receiver syntax.Span, env builtins.Environment) []Field {
	if env.StructConstructor == "" {
		return nil
	}
	tree := parser.ParseFile(src)
	file, ok := ast.AsFile(tree.Root())
	if !ok {
		return nil
	}
	node, ok := file.Node().NodeAt(receiver.Start)
	if !ok || node.Kind() != syntax.KindIdentifierExpr || node.Span() != receiver {
		return nil
	}
	parent, ok := node.Parent()
	if !ok || parent.Kind() != syntax.KindSelectorExpr || parent.Span().Start != receiver.Start {
		return nil
	}

	model := hir.New(file, "", hirhost.Of(env))
	sym, ok := model.SymbolAt(receiver)
	if !ok || (sym.Kind != hir.SymbolGlobal && sym.Kind != hir.SymbolLocal) {
		return nil
	}
	defs := model.Definitions(sym)
	if len(defs) != 1 {
		return nil
	}
	call, ok := assignedCall(file, defs[0].Span)
	if !ok || call.Node().Span().End > receiver.Start {
		return nil
	}
	// Errors elsewhere in the buffer do not invalidate this assignment.
	end := call.Node().Span().End
	for _, d := range tree.Diagnostics() {
		if d.Span.Start >= defs[0].Span.Start && d.Span.Start <= end {
			return nil
		}
	}
	callee, ok := call.Callee()
	if !ok || callee.Kind() != syntax.KindIdentifierExpr {
		return nil
	}
	constructor, ok := model.SymbolAt(callee.Node().Span())
	if !ok || constructor.Kind != hir.SymbolBuiltin || constructor.Name != env.StructConstructor {
		return nil
	}
	return namedFields(call)
}

// Only a plain assignment directly in a file or function is unconditional.
// An assignment in a branch or loop needs flow analysis.
func assignedCall(file ast.File, decl syntax.Span) (ast.CallExpression, bool) {
	left, ok := file.Node().NodeAt(decl.Start)
	if !ok || left.Kind() != syntax.KindIdentifierExpr || left.Span() != decl {
		return ast.CallExpression{}, false
	}
	node, ok := left.Parent()
	if !ok || node.Kind() != syntax.KindAssignmentExpr {
		return ast.CallExpression{}, false
	}
	stmt, ok := node.Parent()
	if !ok || stmt.Kind() != syntax.KindStatement {
		return ast.CallExpression{}, false
	}
	for ancestor := range stmt.Ancestors() {
		if ancestor.Kind() == syntax.KindSuite {
			owner, ok := ancestor.Parent()
			if !ok || !owner.HasChildOfKind(syntax.KindDefStmt) {
				return ast.CallExpression{}, false
			}
		}
	}
	expr, _ := ast.AsExpression(node)
	assign, _ := expr.AsAssignment()
	op, ok := assign.Operator()
	if !ok || op.Kind() != syntax.KindAssign {
		return ast.CallExpression{}, false
	}
	right, ok := assign.Right()
	if !ok {
		return ast.CallExpression{}, false
	}
	return right.AsCall()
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
