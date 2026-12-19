package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bazelbuild/buildtools/build"

	"github.com/albertocavalcante/sky/internal/protocol"
)

// handleReferences returns all references to the symbol at the given position.
func (s *Server) handleReferences(ctx context.Context, params json.RawMessage) (any, error) {
	var p protocol.ReferenceParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}

	s.mu.RLock()
	doc, ok := s.documents[p.TextDocument.Uri]
	s.mu.RUnlock()

	if !ok {
		return nil, nil
	}

	path := uriToPath(p.TextDocument.Uri)

	// Find the word at the cursor position
	word := getWordAtPosition(doc.Content, int(p.Position.Line), int(p.Position.Character))
	if word == "" {
		return nil, nil
	}

	// Don't find references to keywords
	if isStarlarkKeyword(word) {
		return nil, nil
	}

	log.Printf("references: %s @ %d:%d -> %q", path, p.Position.Line, p.Position.Character, word)

	classification := classify(s.classifier, path)

	file, err := parseStarlarkFile([]byte(doc.Content), path, classification.FileKind)
	if err != nil {
		log.Printf("references: parse error: %v", err)
		return nil, nil
	}

	// Find the references to the binding under the cursor.
	target, ok := targetAt(file, newLineIndex(doc.Content), word, p.Position)
	if !ok {
		return nil, nil
	}
	refs := findReferencesIn(doc.Content, file, target, p.TextDocument.Uri, p.Context.IncludeDeclaration)

	log.Printf("references: found %d references to %q", len(refs), word)

	return refs, nil
}

// isStarlarkKeyword returns true if the word is a Starlark keyword.
func isStarlarkKeyword(word string) bool {
	switch word {
	case "and", "break", "continue", "def", "elif", "else", "for", "if", "in",
		"lambda", "load", "not", "or", "pass", "return", "while":
		return true
	}
	return false
}

// identRef is one occurrence of an identifier in a file.
type identRef struct {
	Range protocol.Range
	// IsDecl is true when the occurrence introduces the name (def name,
	// parameter, assignment target, loop variable, load alias).
	IsDecl bool
}

// findReferencesIn returns the occurrences of target in file, with columns
// converted to UTF-16 using content. If includeDeclaration is true, the
// declarations of the binding are included as well.
func findReferencesIn(content string, file *build.File, target symbolTarget, uri string, includeDeclaration bool) []protocol.Location {
	var refs []protocol.Location
	for _, r := range collectBindingRefs(content, file, target) {
		if r.IsDecl && !includeDeclaration {
			continue
		}
		refs = append(refs, protocol.Location{Uri: uri, Range: r.Range})
	}
	return refs
}

// classifyIdents classifies identifiers by node identity: decl holds those
// that introduce a name, skip those that are not occurrences of a local name
// (keyword-argument labels and the exported names of a load).
func classifyIdents(file *build.File) (decl, skip map[*build.Ident]bool) {
	decl = map[*build.Ident]bool{}
	skip = map[*build.Ident]bool{}

	var markDecl func(e build.Expr)
	markDecl = func(e build.Expr) {
		switch v := e.(type) {
		case *build.Ident:
			decl[v] = true
		case *build.ListExpr:
			for _, x := range v.List {
				markDecl(x)
			}
		case *build.TupleExpr:
			for _, x := range v.List {
				markDecl(x)
			}
		case *build.ParenExpr:
			markDecl(v.X)
		case *build.UnaryExpr: // *args / **kwargs
			markDecl(v.X)
		case *build.AssignExpr: // param with default
			markDecl(v.LHS)
		}
	}

	build.Walk(file, func(expr build.Expr, stack []build.Expr) {
		var parent build.Expr
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		switch e := expr.(type) {
		case *build.AssignExpr:
			if _, keyword := parent.(*build.CallExpr); keyword {
				if id, ok := e.LHS.(*build.Ident); ok {
					skip[id] = true // keyword argument name
				}
				return
			}
			if e.Op == "=" {
				markDecl(e.LHS)
			}
		case *build.DefStmt:
			for _, p := range e.Params {
				markDecl(p)
			}
		case *build.LambdaExpr:
			for _, p := range e.Params {
				markDecl(p)
			}
		case *build.ForStmt:
			markDecl(e.Vars)
		case *build.ForClause:
			markDecl(e.Vars)
		case *build.LoadStmt:
			for _, id := range e.To {
				decl[id] = true
			}
			// From names are the exported symbols of another file, not
			// occurrences of a local name (and share a span with To when
			// there is no alias).
			for _, id := range e.From {
				skip[id] = true
			}
		}
	})
	return decl, skip
}

// symbolTarget identifies one binding: name as bound by scope (the file, a
// def, a lambda or a comprehension). A nil scope stands for a free name, one
// this file never binds (a builtin, a predeclared or an undefined name).
type symbolTarget struct {
	name  string
	scope any
}

// targetAt resolves the identifier word under the cursor to its binding. It
// accepts a use or declaration of the name (including the name of an
// unaliased load) and the keyword label of a call that resolves with
// certainty to a def or lambda of this file declaring that parameter. ok is
// false for anything else: strings, comments, attribute names, the exported
// name of an aliased load and keyword labels of other calls.
func targetAt(file *build.File, lines *lineIndex, word string, pos protocol.Position) (target symbolTarget, ok bool) {
	scan := scanLexical(file, func(name string) bool { return name == word })
	for _, o := range scan.occs {
		if rangeContains(definitionRange(lines, o.node), pos) {
			return symbolTarget{name: word, scope: scan.resolve(o)}, true
		}
	}
	call := keywordLabelCall(file, lines, word, pos)
	if call == nil {
		return symbolTarget{}, false
	}
	fn, kind := newCallResolver(file, []*build.CallExpr{call}).callee(call)
	if kind != calleeFunc || !namedParam(fn, word) {
		return symbolTarget{}, false
	}
	return symbolTarget{name: word, scope: fn}, true
}

// keywordLabelCall returns the call whose keyword label word= is under the
// cursor, or nil.
func keywordLabelCall(file *build.File, lines *lineIndex, word string, pos protocol.Position) *build.CallExpr {
	var found *build.CallExpr
	build.Walk(file, func(expr build.Expr, _ []build.Expr) {
		call, ok := expr.(*build.CallExpr)
		if !ok || found != nil {
			return
		}
		for _, id := range keywordLabels(call, word) {
			if rangeContains(definitionRange(lines, id), pos) {
				found = call
				return
			}
		}
	})
	return found
}

// isKeywordLabelAt reports whether the cursor is on a keyword label word=.
func isKeywordLabelAt(file *build.File, lines *lineIndex, word string, pos protocol.Position) bool {
	return keywordLabelCall(file, lines, word, pos) != nil
}

// keywordLabels returns the labels of the keyword arguments name= of call.
func keywordLabels(call *build.CallExpr, name string) []*build.Ident {
	var labels []*build.Ident
	for _, arg := range call.List {
		if a, ok := arg.(*build.AssignExpr); ok {
			if id, ok := a.LHS.(*build.Ident); ok && id.Name == name {
				labels = append(labels, id)
			}
		}
	}
	return labels
}

// rangeContains reports whether pos lies within the single-line range r,
// including the position just after its end.
func rangeContains(r protocol.Range, pos protocol.Position) bool {
	return r.Start.Line == pos.Line && r.Start.Character <= pos.Character && pos.Character <= r.End.Character
}

// bindingOccurrences returns the occurrences in scan that resolve to target,
// in source order.
func bindingOccurrences(scan *lexicalScan, target symbolTarget) []lexicalOccurrence {
	var out []lexicalOccurrence
	for _, o := range scan.occs {
		if o.name == target.name && scan.resolve(o) == target.scope {
			out = append(out, o)
		}
	}
	return out
}

// collectBindingRefs returns every occurrence of target in file, at any
// nesting depth. Keyword-argument labels, attribute names and same-named
// variables of other scopes are not references and are excluded.
func collectBindingRefs(content string, file *build.File, target symbolTarget) []identRef {
	decl, _ := classifyIdents(file)
	scan := scanLexical(file, func(name string) bool { return name == target.name })
	lines := newLineIndex(content)
	var refs []identRef
	for _, o := range bindingOccurrences(scan, target) {
		_, isDef := o.node.(*build.DefStmt)
		id, _ := o.node.(*build.Ident)
		refs = append(refs, identRef{Range: definitionRange(lines, o.node), IsDecl: isDef || decl[id]})
	}
	return refs
}

// lineIndex splits content into lines once and caches, per line, the
// rune-column to UTF-16 mapping, so position conversion is linear in the
// file size even when a single line holds many positions.
type lineIndex struct {
	lines []string
	cols  map[int][]int // line -> UTF-16 offset of each rune index; nil entry = ASCII line
}

func newLineIndex(content string) *lineIndex {
	return &lineIndex{lines: strings.Split(content, "\n"), cols: map[int][]int{}}
}

// line returns the 0-based line without its "\r", or "" when out of range.
func (li *lineIndex) line(n int) string {
	if n < 0 || n >= len(li.lines) {
		return ""
	}
	return strings.TrimSuffix(li.lines[n], "\r")
}

// utf16Col converts a 0-based rune column on the 0-based line n to a UTF-16
// column. Columns past the end of the line count one unit per rune.
func (li *lineIndex) utf16Col(n, runeCol int) int {
	if runeCol <= 0 {
		return 0
	}
	offs, ok := li.cols[n]
	if !ok {
		text := li.line(n)
		ascii := true
		for i := 0; i < len(text); i++ {
			if text[i] >= utf8.RuneSelf {
				ascii = false
				break
			}
		}
		if !ascii {
			offs = make([]int, 0, len(text)+1)
			units := 0
			for _, r := range text {
				offs = append(offs, units)
				units += utf16Width(r)
			}
			offs = append(offs, units)
		}
		li.cols[n] = offs
	}
	if offs == nil {
		return runeCol
	}
	if runeCol < len(offs) {
		return offs[runeCol]
	}
	return offs[len(offs)-1] + (runeCol - (len(offs) - 1))
}

// calleeKind classifies what a call may invoke.
type calleeKind int

const (
	calleeUnknown calleeKind = iota // may be any function, including one of this file
	calleeForeign                   // certainly not a function defined in this file
	calleeFunc                      // exactly one def or lambda of this file
)

// callResolver resolves callees lexically, by binding rather than by name.
type callResolver struct {
	scan *lexicalScan
	occ  map[build.Expr]lexicalOccurrence
}

// newCallResolver prepares the resolution of the callees of calls.
func newCallResolver(file *build.File, calls []*build.CallExpr) *callResolver {
	names := map[string]bool{}
	for _, call := range calls {
		if id, ok := unwrapParens(call.X).(*build.Ident); ok {
			names[id.Name] = true
		}
	}
	return newCallResolverScan(scanLexical(file, func(name string) bool { return names[name] }))
}

// newCallResolverScan uses a scan that holds the occurrences of the callees.
func newCallResolverScan(scan *lexicalScan) *callResolver {
	occ := make(map[build.Expr]lexicalOccurrence, len(scan.occs))
	for _, o := range scan.occs {
		occ[o.node] = o
	}
	return &callResolver{scan: scan, occ: occ}
}

// callee classifies what call invokes. Policy: an attribute call, a free name
// (builtin, predeclared or undefined) and a loaded name are foreign. A
// lambda literal is that lambda. A bare identifier, possibly parenthesized,
// resolves to a def only when the scope it resolves to binds the name
// exactly once, by that def. Anything else (a parameter, an assignment, an
// alias, a rebound name, a computed callee) is unknown.
func (r *callResolver) callee(call *build.CallExpr) (build.Expr, calleeKind) {
	switch fn := unwrapParens(call.X).(type) {
	case *build.DotExpr:
		return nil, calleeForeign
	case *build.LambdaExpr:
		return fn, calleeFunc
	case *build.Ident:
		o, ok := r.occ[fn]
		if !ok {
			return nil, calleeUnknown
		}
		scope := r.scan.resolve(o)
		if scope == nil {
			return nil, calleeForeign
		}
		if r.scan.counts[scope][fn.Name] != 1 {
			return nil, calleeUnknown
		}
		switch b := r.scan.binds[scope][fn.Name].(type) {
		case *build.DefStmt:
			return b, calleeFunc
		case *build.LoadStmt:
			return nil, calleeForeign
		}
	}
	return nil, calleeUnknown
}

// calleeName describes the callee of call for messages.
func calleeName(call *build.CallExpr) string {
	switch fn := unwrapParens(call.X).(type) {
	case *build.Ident:
		return fn.Name
	case *build.LambdaExpr:
		return "(lambda ...)"
	}
	return "(...)"
}

// functionParams returns the parameters of a def or lambda, or nil.
func functionParams(fn build.Expr) []build.Expr {
	switch f := fn.(type) {
	case *build.DefStmt:
		return f.Params
	case *build.LambdaExpr:
		return f.Params
	}
	return nil
}

// namedParam reports whether the def or lambda fn has an ordinary (non
// *args/**kwargs) parameter called name, i.e. one that can be passed by
// keyword.
func namedParam(fn build.Expr, name string) bool {
	for _, p := range functionParams(fn) {
		if _, variadic := p.(*build.UnaryExpr); variadic {
			continue
		}
		if paramName(p) == name {
			return true
		}
	}
	return false
}

// renameEdits returns the edits that rename target to newName: every
// occurrence of the binding, an alias for each unaliased load of it, and,
// when target is an ordinary parameter of a def or lambda, the keyword labels
// (f(name=...)) of the calls that resolve to that function with certainty.
//
// Policy for parameters (see callResolver.callee): calls to foreign callees
// and to other functions of this file are never edited. If a call that
// passes name= may reach the function but cannot be resolved to it (an
// alias, a lambda held in a variable, a shadowed or rebound name, a computed
// callee), the edit could silently break that call, so an error is returned
// and the caller must refuse the rename. The same holds for a call that
// reaches the function and unpacks **kwargs, whose keys cannot be inspected.
// A rename is also refused when a resolved call already passes newName= next
// to name=, or the function takes **kwargs and a call passes newName=, since
// the renamed parameter would then be bound twice. An unresolved callee
// receiving a newName= label is treated the same way. Calls in other files
// cannot be seen and are not renamed.
func renameEdits(lines *lineIndex, file *build.File, target symbolTarget, newName string) ([]protocol.TextEdit, error) {
	fn, _ := target.scope.(build.Expr) // the def or lambda owning a parameter
	if !namedParam(fn, target.name) {
		fn = nil
	}
	// Calls that pass name=, newName= or **kwargs can matter to a parameter.
	var calls []*build.CallExpr
	if fn != nil {
		build.Walk(file, func(expr build.Expr, _ []build.Expr) {
			call, ok := expr.(*build.CallExpr)
			if !ok {
				return
			}
			for _, arg := range call.List {
				if a, ok := arg.(*build.AssignExpr); ok {
					if id, ok := a.LHS.(*build.Ident); ok && (id.Name == target.name || id.Name == newName) {
						calls = append(calls, call)
						return
					}
				}
				if u, ok := arg.(*build.UnaryExpr); ok && u.Op == "**" {
					calls = append(calls, call)
					return
				}
			}
		})
	}
	callees := map[string]bool{}
	for _, call := range calls {
		if id, ok := unwrapParens(call.X).(*build.Ident); ok {
			callees[id.Name] = true
		}
	}
	scan := scanLexical(file, func(name string) bool {
		return name == target.name || name == newName || callees[name]
	})

	var labels []*build.Ident
	var unresolved, conflict string
	resolver := newCallResolverScan(scan)
	kwargs := hasKwargsParam(fn)
	for _, call := range calls {
		own := keywordLabels(call, target.name)
		passesNew := len(keywordLabels(call, newName)) > 0
		kwUnpack := false
		for _, arg := range call.List {
			if u, ok := arg.(*build.UnaryExpr); ok && u.Op == "**" {
				kwUnpack = true
			}
		}
		rewrites := len(own) > 0 || kwUnpack
		callee, kind := resolver.callee(call)
		switch {
		case kind == calleeForeign, kind == calleeFunc && callee != fn:
			continue // certainly another function
		case kind == calleeUnknown:
			if unresolved != "" {
				continue
			}
			if rewrites {
				unresolved = calleeName(call) + "(" + target.name + "=...)"
			} else if passesNew {
				unresolved = calleeName(call) + "(" + newName + "=...)"
			}
			continue
		}
		if kwUnpack {
			if unresolved == "" {
				unresolved = calleeName(call) + "(**...)"
			}
			continue // the unpacked keys cannot be inspected
		}
		// f(name=.., new=..) would pass the keyword twice, and a call passing
		// new= into **kwargs would, after the rename, also bind the renamed
		// parameter.
		if passesNew && (len(own) > 0 || kwargs) && conflict == "" {
			conflict = fmt.Sprintf("%s(%s=...) passes %q, which would collide with the renamed parameter", calleeName(call), newName, newName)
		}
		labels = append(labels, own...)
	}
	if conflict != "" {
		return nil, fmt.Errorf("cannot rename parameter %q to %q: the call %s", target.name, newName, conflict)
	}
	if unresolved != "" {
		return nil, fmt.Errorf("cannot safely rename parameter %q: the call %s cannot be resolved to a single function definition (the callee is shadowed, reassigned, aliased, a lambda or computed, or the call unpacks **kwargs), so its keyword argument could be left stale or wrongly changed", target.name, unresolved)
	}
	if newName != target.name {
		if msg := renameCapture(scan, target, newName); msg != "" {
			return nil, errors.New(msg)
		}
	}

	if annotationMentions(file, target.name, newName) {
		return nil, fmt.Errorf("cannot rename %q to %q: a type annotation mentions one of these names, and annotations are not analysed", target.name, newName)
	}

	unaliased := unaliasedLoads(file)
	var edits []protocol.TextEdit
	for _, o := range bindingOccurrences(scan, target) {
		if id, ok := o.node.(*build.Ident); ok && unaliased[id] {
			if newName == target.name {
				continue
			}
			edit, err := loadAliasEdit(lines, id, newName)
			if err != nil {
				return nil, err
			}
			edits = append(edits, edit)
			continue
		}
		edits = append(edits, protocol.TextEdit{Range: definitionRange(lines, o.node), NewText: newName})
	}
	for _, id := range labels {
		edits = append(edits, protocol.TextEdit{Range: definitionRange(lines, id), NewText: newName})
	}
	return edits, nil
}

// annotationMentions reports whether a type annotation (def f(x: T) -> R)
// mentions one of names. buildtools' Walk does not visit annotations, so
// their names are neither resolved nor renamed.
func annotationMentions(file *build.File, names ...string) bool {
	found := false
	check := func(annotation build.Expr) {
		if annotation == nil {
			return
		}
		build.Walk(annotation, func(expr build.Expr, _ []build.Expr) {
			if id, ok := expr.(*build.Ident); ok && slices.Contains(names, id.Name) {
				found = true
			}
		})
	}
	build.Walk(file, func(expr build.Expr, _ []build.Expr) {
		switch e := expr.(type) {
		case *build.DefStmt:
			check(e.Type)
		case *build.TypedIdent:
			check(e.Type)
		}
	})
	return found
}

// unaliasedLoads returns the local names bound by load arguments without an
// alias (load(":f.bzl", "name")). buildtools gives such a name the position
// of the exported name inside the string literal.
func unaliasedLoads(file *build.File) map[*build.Ident]bool {
	out := map[*build.Ident]bool{}
	for _, stmt := range file.Stmt {
		load, ok := stmt.(*build.LoadStmt)
		if !ok {
			continue
		}
		for i, to := range load.To {
			if i < len(load.From) && load.From[i].NamePos == to.NamePos {
				out[to] = true
			}
		}
	}
	return out
}

// loadAliasEdit returns the edit that turns the unaliased load argument
// "name", whose local name is id, into newName = "name". Editing the string
// itself would load a different symbol. It fails unless the literal is a
// plain quoted string spelling exactly the name: buildtools positions a
// prefixed (r"...") or escaped literal inexactly.
func loadAliasEdit(lines *lineIndex, id *build.Ident, newName string) (protocol.TextEdit, error) {
	start, _ := id.Span()
	line := []rune(lines.line(start.Line - 1))
	name := []rune(id.Name)
	i, end := start.LineRune-1, start.LineRune-1+len(name) // the name inside the quotes
	quotes := 1
	if i >= 3 && i <= len(line) && isQuote(line[i-1]) && line[i-2] == line[i-1] && line[i-3] == line[i-1] {
		quotes = 3
	}
	open := i - quotes // index of the first opening quote
	plain := open >= 0 && end+quotes <= len(line) && isQuote(line[i-1]) && string(line[i:end]) == id.Name
	for k := 0; plain && k < quotes; k++ {
		plain = line[open+k] == line[i-1] && line[end+k] == line[i-1]
	}
	if !plain || (open > 0 && isIdentRune(line[open-1])) {
		return protocol.TextEdit{}, fmt.Errorf("cannot rename %q: its load() argument is not a plain string literal, so add the alias %s = ... by hand", id.Name, newName)
	}
	at := protocol.Position{Line: uint32(start.Line - 1), Character: uint32(lines.utf16Col(start.Line-1, open))}
	return protocol.TextEdit{Range: protocol.Range{Start: at, End: at}, NewText: newName + " = "}, nil
}

func isQuote(r rune) bool {
	return r == '"' || r == '\''
}

// unwrapParens strips any number of enclosing parentheses from e.
func unwrapParens(e build.Expr) build.Expr {
	for {
		p, ok := e.(*build.ParenExpr)
		if !ok {
			return e
		}
		e = p.X
	}
}

// hasKwargsParam reports whether the def or lambda fn has a **kwargs
// parameter.
func hasKwargsParam(fn build.Expr) bool {
	for _, p := range functionParams(fn) {
		if u, ok := p.(*build.UnaryExpr); ok && u.Op == "**" {
			return true
		}
	}
	return false
}

// paramName returns the name bound by a def parameter expression
// (name, name=default, *name, **name).
func paramName(e build.Expr) string {
	switch v := e.(type) {
	case *build.Ident:
		return v.Name
	case *build.TypedIdent:
		return v.Ident.Name
	case *build.AssignExpr:
		return paramName(v.LHS)
	case *build.UnaryExpr:
		return paramName(v.X)
	}
	return ""
}

// defNamePosition locates the name of a def statement. DefStmt.Name is a
// plain string, so the position is derived from the "def" keyword position.
func defNamePosition(lines *lineIndex, def *build.DefStmt) (start, end build.Position) {
	kw, _ := def.Span()
	i := kw.LineRune - 1 + len("def") // 0-based rune index just after "def"
	// A backslash can continue the declaration onto another physical line.
	for {
		line := lines.line(kw.Line - 1)
		if line == "" {
			i++ // No text available, assume a single space.
			break
		}
		runes := []rune(line)
		for i < len(runes) && (runes[i] == ' ' || runes[i] == '\t') {
			i++
		}
		if i+1 != len(runes) || runes[i] != '\\' || kw.Line >= len(lines.lines) {
			break
		}
		kw.Line++
		i = 0
	}
	nameLen := len([]rune(def.Name))
	start = build.Position{Line: kw.Line, LineRune: i + 1}
	end = build.Position{Line: kw.Line, LineRune: i + 1 + nameLen}
	return start, end
}
