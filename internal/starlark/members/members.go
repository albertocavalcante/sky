// Package members resolves fields and methods of directly assigned values.
package members

import (
	"strconv"
	"sync"

	"github.com/albertocavalcante/starlark-cst-go/ast"
	"github.com/albertocavalcante/starlark-cst-go/parser"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
	hir "github.com/albertocavalcante/starlark-hir-go"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
)

// Field points to the keyword that declares a field in this source snapshot.
type Field struct {
	Name string
	Span syntax.Span
}

// SharedField records both declarations of a field guaranteed by two branches.
type SharedField struct {
	Name    string
	Origins [2]syntax.Span
}

// Set contains either declared fields with source spans or host methods.
type Set struct {
	ProviderFields []ProviderField
	SharedFields   []SharedField
	Fields         []Field
	Methods        []string
}

// IsEmpty reports whether nothing is known about the value.
func (s Set) IsEmpty() bool {
	return len(s.ProviderFields) == 0 && len(s.SharedFields) == 0 && len(s.Fields) == 0 && len(s.Methods) == 0
}

// Source is a file to look in. Callers that keep the tree and the model of a file
// make one from them.
type Source struct {
	Text        string // without a byte order mark
	File        ast.File
	Diagnostics []syntax.Diagnostic // of the parser
	Model       func() *hir.Model   // called more than once
}

// Read parses text, which has no byte order mark.
func Read(text string, host hir.Host) Source {
	tree := parser.ParseFile([]byte(text))
	file, _ := ast.AsFile(tree.Root())
	model := sync.OnceValue(func() *hir.Model { return hir.New(file, "", host) })
	return Source{text, file, tree.Diagnostics(), model}
}

// At resolves the bare receiver of a selector to declared fields or methods.
// SharedFields are guaranteed by both arms of a direct conditional.
// Offsets and returned spans are bytes in src, without a byte order mark.
func At(src Source, receiver syntax.Span, env builtins.Environment) Set {
	file := src.File
	node, ok := file.Node().NodeAt(receiver.Start)
	if !ok || node.Kind() != syntax.KindIdentifierExpr || node.Span() != receiver {
		return Set{}
	}
	parent, ok := node.Parent()
	if !ok || parent.Kind() != syntax.KindSelectorExpr || parent.Span().Start != receiver.Start {
		return Set{}
	}

	model := src.Model()
	value, ok := uniqueAssignedValue(file, model, src.Diagnostics, receiver)
	if !ok {
		if env.StructConstructor == "" {
			return Set{}
		}
		return Set{SharedFields: sharedFields(file, model, src.Diagnostics, node, env)}
	}
	call, ok := value.AsCall()
	if !ok {
		return Set{Methods: literalMethods(value.Node(), env.LiteralMethods)}
	}
	if fields := constructorFields(call, model, env); len(fields) > 0 {
		return Set{Fields: fields}
	}
	return Set{ProviderFields: providerFields(file, model, src.Diagnostics, call, env.ProviderFactory)}
}

// IndexedFields returns fields for a selector such as cups[0].taste.
// dot is the byte offset of the selector dot in src without a BOM.
func IndexedFields(src Source, dot int, env builtins.Environment) []Field {
	if env.StructConstructor == "" || dot < 0 || dot >= len(src.Text)-1 || src.Text[dot] != '.' {
		return nil
	}
	file := src.File
	name, ok := file.Node().NodeAt(dot + 1)
	if !ok || name.Kind() != syntax.KindIdentifierExpr {
		return nil
	}
	parent, ok := name.Parent()
	if !ok || parent.Kind() != syntax.KindSelectorExpr {
		return nil
	}
	expr, _ := ast.AsExpression(parent)
	selector, _ := expr.AsSelector()
	indexed, ok := selector.Receiver()
	if !ok || indexed.Node().Span().End > dot {
		return nil
	}
	receiver, key, ok := literalIndex(indexed.Node(), src.Diagnostics)
	if !ok || key.Kind() != syntax.KindInteger {
		return nil
	}
	// Only canonical decimal indices. In particular, avoid interpreting
	// a leading zero differently from the host.
	text := key.Text()
	n, err := strconv.Atoi(text)
	if err != nil || n < 0 || strconv.Itoa(n) != text {
		return nil
	}
	model := src.Model()
	value, ok := uniqueAssignedValue(file, model, src.Diagnostics, receiver.Span())
	if !ok {
		return nil
	}
	list, ok := value.AsList()
	if !ok || value.Node().HasChildOfKind(syntax.KindComprehensionClause) {
		return nil
	}
	elements := list.Elements()
	if n >= len(elements) || !firstListUse(model, value.Node(), receiver) {
		return nil
	}
	call, ok := elements[n].AsCall()
	if !ok {
		return nil
	}
	return constructorFields(call, model, env)
}

// A previous reference could mutate the list or pass it to another function.
// Treat the whole statement as one use: in "xs[0].a if f(xs) else b", f
// runs first even though it appears later in the source.
func firstListUse(model *hir.Model, value, receiver syntax.RedNode) bool {
	sym, ok := model.SymbolAt(receiver.Span())
	if !ok {
		return false
	}
	scope, end, ok := useScope(receiver)
	if !ok {
		return false
	}
	origin, _, ok := useScope(value)
	if !ok || scope != origin {
		return false
	}
	for _, ref := range model.References(sym) {
		if !ref.Context.IsDeclaration() && ref.Span != receiver.Span() && ref.Span.Start < end {
			return false
		}
	}
	return true
}

// Return the enclosing function (zero span at file scope) and statement
// boundary. Skip deferred and repeated expressions where order is uncertain.
func useScope(node syntax.RedNode) (scope syntax.Span, end int, ok bool) {
	for parent := range node.Ancestors() {
		switch parent.Kind() {
		case syntax.KindStatement:
			if end == 0 {
				end = parent.Span().End
			}
			if parent.HasChildOfKind(syntax.KindForStmt) || parent.HasChildOfKind(syntax.KindWhileStmt) {
				return scope, end, false
			}
			if parent.HasChildOfKind(syntax.KindDefStmt) {
				return parent.Span(), end, true
			}
		case syntax.KindLambdaExpr, syntax.KindComprehensionClause:
			return scope, end, false
		case syntax.KindListExpr, syntax.KindDictExpr:
			if parent.HasChildOfKind(syntax.KindComprehensionClause) {
				return scope, end, false
			}
		}
	}
	return scope, end, end != 0
}

// literalIndex accepts a complete name[literal] even when a surrounding
// expression is unfinished. Slices and multi-part indices also have KindIndexExpr.
func literalIndex(node syntax.RedNode, diagnostics []syntax.Diagnostic) (receiver syntax.RedNode, key syntax.RedToken, ok bool) {
	if node.Kind() != syntax.KindIndexExpr {
		return receiver, key, false
	}
	expr, _ := ast.AsExpression(node)
	index, _ := expr.AsIndex()
	base, ok := index.Receiver()
	if !ok || base.Kind() != syntax.KindIdentifierExpr {
		return receiver, key, false
	}
	subscript, ok := index.Index()
	if !ok || subscript.Kind() != syntax.KindLiteralExpr {
		return receiver, key, false
	}
	for _, d := range diagnostics {
		if d.Span.Start >= node.Span().Start && d.Span.Start < node.Span().End {
			return receiver, key, false
		}
	}
	closed := false
	for child := range node.Children() {
		if tok, ok := child.Token(); ok {
			switch tok.Kind() {
			case syntax.KindColon, syntax.KindComma:
				return receiver, key, false
			case syntax.KindRBracket:
				closed = tok.Text() == "]"
			}
		}
	}
	key, ok = subscript.Node().FirstToken()
	return base.Node(), key, ok && closed
}

func constructorFields(call ast.CallExpression, model *hir.Model, env builtins.Environment) []Field {
	if env.StructConstructor == "" {
		return nil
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

// DictionaryKeys resolves a direct dictionary assignment for a bare receiver.
// Offsets are bytes in src without a byte order mark.
func DictionaryKeys(src Source, start int) []string {
	if start < 0 || start >= len(src.Text) {
		return nil
	}
	file := src.File
	node, ok := file.Node().NodeAt(start)
	if !ok || node.Kind() != syntax.KindLiteralExpr || node.Span().Start != start {
		return nil
	}
	parent, ok := node.Parent()
	if !ok {
		return nil
	}
	receiver, key, ok := literalIndex(parent, src.Diagnostics)
	if !ok || key.Kind() != syntax.KindString || key.Span().Start != start {
		return nil
	}
	if _, ok := syntax.Unquote(key.Text()); !ok {
		return nil
	}
	model := src.Model()
	value, ok := uniqueAssignedValue(file, model, src.Diagnostics, receiver.Span())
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
	stmt, value, ok := plainAssignment(file, decl)
	if !ok {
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
	return value, true
}

func plainAssignment(file ast.File, decl syntax.Span) (syntax.RedNode, ast.Expression, bool) {
	left, ok := file.Node().NodeAt(decl.Start)
	if !ok || left.Kind() != syntax.KindIdentifierExpr || left.Span() != decl {
		return syntax.RedNode{}, ast.Expression{}, false
	}
	node, ok := left.Parent()
	if !ok || node.Kind() != syntax.KindAssignmentExpr {
		return syntax.RedNode{}, ast.Expression{}, false
	}
	stmt, ok := node.Parent()
	if !ok || stmt.Kind() != syntax.KindStatement {
		return syntax.RedNode{}, ast.Expression{}, false
	}
	expr, _ := ast.AsExpression(node)
	assign, _ := expr.AsAssignment()
	op, ok := assign.Operator()
	if !ok || op.Kind() != syntax.KindAssign {
		return syntax.RedNode{}, ast.Expression{}, false
	}
	value, ok := assign.Right()
	return stmt, value, ok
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

// branchAssignment requires one direct plain assignment in the branch suite.
func branchAssignment(file ast.File, decl syntax.Span) (syntax.RedNode, ast.CallExpression, bool) {
	stmt, value, ok := plainAssignment(file, decl)
	if !ok {
		return syntax.RedNode{}, ast.CallExpression{}, false
	}
	call, ok := value.AsCall()
	if !ok {
		return syntax.RedNode{}, ast.CallExpression{}, false
	}
	suite, ok := stmt.Parent()
	if !ok || suite.Kind() != syntax.KindSuite {
		return syntax.RedNode{}, ast.CallExpression{}, false
	}
	count := 0
	for child := range suite.ChildNodes() {
		if child.Kind() == syntax.KindStatement {
			count++
		}
	}
	outer, ok := suite.Parent()
	if !ok || count != 1 || outer.Kind() != syntax.KindStatement {
		return syntax.RedNode{}, ast.CallExpression{}, false
	}
	return outer, call, true
}

// The parser represents if, elif and else as sibling statements. An elif
// and an if share KindIfClause, so check the keyword on the clause itself.
func branchKind(stmt syntax.RedNode) syntax.Kind {
	header, ok := stmt.FirstChildOfKind(syntax.KindIfStmt)
	if !ok {
		return syntax.KindUnknown
	}
	if header.HasChildOfKind(syntax.KindElseClause) {
		return syntax.KindElse
	}
	if clause, ok := header.FirstChildOfKind(syntax.KindIfClause); ok {
		if tok, ok := clause.FirstToken(); ok {
			return tok.Kind()
		}
	}
	return syntax.KindUnknown
}

// joinedUse requires the selector to follow this exact if/else pair in
// the same function body. An intervening elif could skip both assignments.
func joinedUse(first, second, receiver syntax.RedNode) bool {
	if branchKind(first) != syntax.KindIf || branchKind(second) != syntax.KindElse || receiver.Span().Start < second.Span().End {
		return false
	}
	suite, ok := first.Parent()
	if !ok || suite.Kind() != syntax.KindSuite {
		return false
	}
	owner, ok := suite.Parent()
	if !ok || !owner.HasChildOfKind(syntax.KindDefStmt) {
		return false
	}
	scope, _, ok := useScope(receiver)
	if !ok || scope != owner.Span() {
		return false
	}
	for ancestor := range receiver.Ancestors() {
		if ancestor.Kind() == syntax.KindSuite {
			if ancestor.Span() != suite.Span() {
				return false
			}
			break
		}
		if ancestor.Kind() == syntax.KindStatement && ancestor.HasChildOfKind(syntax.KindIfStmt) {
			return false
		}
	}
	seenFirst := false
	for child := range suite.ChildNodes() {
		if child.Kind() != syntax.KindStatement {
			continue
		}
		if seenFirst {
			return child.Span() == second.Span()
		}
		seenFirst = child.Span() == first.Span()
	}
	return false
}

// sharedFields only accepts adjacent branches in the use's function suite.
func sharedFields(file ast.File, model *hir.Model, diagnostics []syntax.Diagnostic, receiver syntax.RedNode, env builtins.Environment) []SharedField {
	sym, ok := model.SymbolAt(receiver.Span())
	if !ok || sym.Kind != hir.SymbolLocal {
		return nil
	}
	defs := model.Definitions(sym)
	if len(defs) != 2 {
		return nil
	}
	var stmts [2]syntax.RedNode
	var calls [2]ast.CallExpression
	for i, def := range defs {
		stmts[i], calls[i], ok = branchAssignment(file, def.Span)
		if !ok {
			return nil
		}
	}
	if !joinedUse(stmts[0], stmts[1], receiver) {
		return nil
	}
	for _, d := range diagnostics {
		if d.Span.Start >= stmts[0].Span().Start && d.Span.Start <= stmts[1].Span().End {
			return nil
		}
	}
	fields := map[string]syntax.Span{}
	for _, f := range constructorFields(calls[1], model, env) {
		fields[f.Name] = f.Span
	}
	var result []SharedField
	for _, f := range constructorFields(calls[0], model, env) {
		if span, ok := fields[f.Name]; ok {
			result = append(result, SharedField{Name: f.Name, Origins: [2]syntax.Span{f.Span, span}})
		}
	}
	return result
}
