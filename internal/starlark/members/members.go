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
	value, ok := uniqueAssignedValue(file, model, tree.Diagnostics(), receiver)
	if !ok {
		return Set{}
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

// DictionaryKeys resolves a direct dictionary assignment for a bare receiver.
// Offsets are bytes in src without a byte order mark.
func DictionaryKeys(src []byte, start int, host hir.Host) []string {
	if start < 0 || start >= len(src) {
		return nil
	}
	tree := parser.ParseFile(src)
	file, ok := ast.AsFile(tree.Root())
	if !ok {
		return nil
	}
	node, ok := file.Node().NodeAt(start)
	if !ok || node.Kind() != syntax.KindLiteralExpr || node.Span().Start != start {
		return nil
	}
	token, ok := node.FirstToken()
	if !ok || token.Kind() != syntax.KindString || token.Span().Start != start {
		return nil
	}
	if _, ok := syntax.Unquote(token.Text()); !ok {
		return nil
	}
	parent, ok := node.Parent()
	if !ok || parent.Kind() != syntax.KindIndexExpr {
		return nil
	}
	expr, _ := ast.AsExpression(parent)
	index, _ := expr.AsIndex()
	indexed, ok := index.Index()
	if !ok || indexed.Node().Span() != node.Span() {
		return nil
	}
	receiver, ok := index.Receiver()
	if !ok || receiver.Kind() != syntax.KindIdentifierExpr {
		return nil
	}
	// Slices also use IndexExpr, including d["key":].
	closed := false
	for child := range parent.Children() {
		if tok, ok := child.Token(); ok {
			switch tok.Kind() {
			case syntax.KindColon:
				return nil
			case syntax.KindRBracket:
				closed = tok.Text() == "]"
			}
		}
	}
	if !closed {
		return nil
	}
	for _, d := range tree.Diagnostics() {
		if d.Span.Start >= parent.Span().Start && d.Span.Start <= parent.Span().End {
			return nil
		}
	}
	model := hir.New(file, "", host)
	value, ok := uniqueAssignedValue(file, model, tree.Diagnostics(), receiver.Node().Span())
	if !ok {
		return nil
	}
	dict, ok := value.AsDict()
	if !ok {
		return nil
	}
	var keys []string
	for _, entry := range dict.Entries() {
		if entry.Key.Kind() != syntax.KindLiteralExpr {
			continue
		}
		tok, ok := entry.Key.Node().FirstToken()
		// Skip raw keys because hosts disagree about escaped quotes in them.
		if !ok || tok.Kind() != syntax.KindString || !ordinaryString(tok.Text()) {
			continue
		}
		if key, ok := syntax.Unquote(tok.Text()); ok {
			keys = append(keys, key)
		}
	}
	return keys
}

func ordinaryString(text string) bool {
	return len(text) > 0 && (text[0] == '\'' || text[0] == '"')
}

func uniqueAssignedValue(file ast.File, model *hir.Model, diagnostics []syntax.Diagnostic, receiver syntax.Span) (ast.Expression, bool) {
	sym, ok := model.SymbolAt(receiver)
	if !ok || (sym.Kind != hir.SymbolGlobal && sym.Kind != hir.SymbolLocal) {
		return ast.Expression{}, false
	}
	defs := model.Definitions(sym)
	if len(defs) != 1 {
		return ast.Expression{}, false
	}
	value, ok := assignedValue(file, defs[0].Span)
	if !ok || value.Node().Span().End > receiver.Start {
		return ast.Expression{}, false
	}
	for _, d := range diagnostics {
		if d.Span.Start >= defs[0].Span.Start && d.Span.Start <= value.Node().Span().End {
			return ast.Expression{}, false
		}
	}
	return value, true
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
