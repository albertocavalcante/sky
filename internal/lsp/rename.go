package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/source"
	"github.com/albertocavalcante/sky/internal/starlark/treewalk"
)

// Starlark keywords and predeclared constants that cannot be renamed.
var starlarkConstants = map[string]bool{
	"True": true, "False": true, "None": true,
}

// handlePrepareRename validates that a symbol at the given position can be renamed.
// Returns a Range if the symbol can be renamed, or nil if not.
func (s *Server) handlePrepareRename(ctx context.Context, params json.RawMessage) (any, error) {
	return s.prepareRename(ctx, params, nil)
}

func (s *Server) prepareRename(ctx context.Context, params json.RawMessage, snap *Document) (any, error) {
	var p protocol.PrepareRenameParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}

	doc := s.documentFor(p.TextDocument.Uri, snap)
	if doc == nil {
		return nil, nil
	}

	// Find the word at the cursor position
	word, wordRange := getWordAndRangeAtPosition(doc.Content, int(p.Position.Line), int(p.Position.Character))
	if word == "" {
		return nil, nil
	}

	s.logger.Printf("prepareRename: word=%q at %d:%d", word, p.Position.Line, p.Position.Character)

	// Can't rename keywords
	if !isValidIdentifier(word) {
		s.logger.Printf("prepareRename: %q is a keyword, cannot rename", word)
		return nil, nil
	}

	path := uriToPath(p.TextDocument.Uri)
	names, err := doc.names(path, classify(s.classifier, path).FileKind)
	if err != nil {
		return nil, nil
	}
	// Only a binding defined in this file can be renamed: not a builtin or
	// other free name, and not a string, comment or attribute name.
	if target, ok := targetAt(names, doc.lineIndex(), word, p.Position); !ok || target.scope == nil {
		s.logger.Printf("prepareRename: %q is not a binding of this file, cannot rename", word)
		return nil, nil
	}

	return &wordRange, nil
}

// handleRename renames the binding under the cursor and returns a
// WorkspaceEdit. Only occurrences that resolve to that binding are edited;
// same-named variables in other scopes are left alone.
func (s *Server) handleRename(ctx context.Context, params json.RawMessage) (any, error) {
	return s.rename(ctx, params, nil)
}

func (s *Server) rename(ctx context.Context, params json.RawMessage, snap *Document) (any, error) {
	var p protocol.RenameParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}

	doc := s.documentFor(p.TextDocument.Uri, snap)
	if doc == nil {
		return nil, nil
	}

	// Find the word at the cursor position
	word, _ := getWordAndRangeAtPosition(doc.Content, int(p.Position.Line), int(p.Position.Character))
	if word == "" {
		return nil, nil
	}

	s.logger.Printf("rename: word=%q to %q", word, p.NewName)

	// Can't rename keywords
	if !isValidIdentifier(word) {
		return nil, nil
	}

	if !isValidIdentifier(p.NewName) || isKeyword(p.NewName) ||
		(p.NewName == "assert" && s.reservesAssert(p.TextDocument.Uri)) {
		return nil, &ResponseError{
			Code:    CodeInvalidParams,
			Message: fmt.Sprintf("%q is not a valid identifier", p.NewName),
		}
	}

	// Resolve the binding using the syntax tree, so occurrences inside
	// strings and comments, keyword-argument names, attribute names and
	// same-named variables of other scopes are never touched.
	path := uriToPath(p.TextDocument.Uri)
	names, err := doc.names(path, classify(s.classifier, path).FileKind)
	if err != nil {
		msg := "cannot rename: file has syntax errors"
		if ind := analyzeIndentation([]byte(doc.Content)); ind.Unsupported {
			msg = fmt.Sprintf("cannot rename: line %d mixes tab and space indentation in a way the language server cannot analyze; use spaces or tabs consistently", ind.Line+1)
		}
		return nil, &ResponseError{Code: CodeRequestFailed, Message: msg}
	}
	file, lines := names.file, doc.lineIndex()
	target, ok := targetAt(names, lines, word, p.Position)
	if !ok {
		if isKeywordLabelAt(names, lines, word, p.Position) {
			return nil, &ResponseError{Code: CodeRequestFailed, Message: fmt.Sprintf("cannot rename %q here: it is a keyword argument of a call that does not resolve to a function of this file declaring that parameter", word)}
		}
		return nil, &ResponseError{Code: CodeRequestFailed, Message: fmt.Sprintf("cannot rename %q: the cursor is not on a variable, function or parameter of this file", word)}
	}
	if target.scope == nil {
		return nil, &ResponseError{Code: CodeRequestFailed, Message: fmt.Sprintf("cannot rename %q: it is not defined in this file (a builtin, predeclared or undefined name)", word)}
	}
	foreign, factories, scan := s.bazelRuleBindings(names, path)
	privateImpl := false
	if def, ok := target.scope.(*build.DefStmt); ok {
		privateImpl = privateRuleImplementation(file, def, scan, factories)
	}
	exported := externallyRelevantBinding(file, target)
	escapesNested, escapedExport := escapingNestedOrLambda(names, target)
	if exported == "" {
		exported = escapedExport
	}
	if (exported != "" && !privateImpl && !s.macroWorkspaceSafe(ctx, path, names, target, doc)) || escapesNested {
		var importers []string
		if exported != "" {
			importers = s.knownRenameImporters(ctx, path, exported)
		}
		message := fmt.Sprintf("cannot rename %q: workspace-wide references cannot be verified", word)
		if def, ok := target.scope.(*build.DefStmt); ok && namedParam(def, target.name) {
			if above := s.repositoryAbove(path); above != "" {
				message += fmt.Sprintf("; its repository extends above the opened folder: open %s to check all callers", above)
			}
		}
		if len(importers) > 0 {
			message += "; possible importers: " + strings.Join(importers, ", ")
		}
		return nil, &ResponseError{Code: CodeRequestFailed, Message: message}
	}
	edits, err := renameEditsWithForeign(lines, names, target, p.NewName, foreign)
	if err != nil {
		return nil, &ResponseError{Code: CodeRequestFailed, Message: err.Error()}
	}
	if len(edits) == 0 {
		return nil, nil
	}

	return &protocol.WorkspaceEdit{
		Changes: map[string][]protocol.TextEdit{
			p.TextDocument.Uri: edits,
		},
	}, nil
}

// bazelRuleBindings recognizes only unshadowed Bazel rule declarations with
// explicit keyword arguments. Unknown factories and initializer callbacks
// may return or invoke file-local functions and remain unresolved.
func (s *Server) bazelRuleBindings(names *fileNames, path string) (map[build.Expr]bool, map[*build.CallExpr]bool, *lexicalScan) {
	c := classify(s.classifier, path)
	p, ok := s.builtins.(builtins.EnvironmentProvider)
	if !ok || c.Dialect != "bazel" || c.FileKind != filekind.KindBzl {
		return nil, nil, nil
	}
	contract, ok := s.builtins.(builtins.BazelRuleFactoryProvider)
	if !ok || !contract.BazelRuleFactory(c.Dialect, c.FileKind) {
		return nil, nil, nil
	}
	env, ok := p.Environment(c.Dialect, c.FileKind)
	if !ok || !slices.Contains(env.Names, "rule") {
		return nil, nil, nil
	}
	file, scan := names.file, names.all
	occ := make(map[build.Expr]lexicalOccurrence, len(scan.occs))
	for _, o := range scan.occs {
		occ[o.node] = o
	}
	foreign := map[build.Expr]bool{}
	factories := map[*build.CallExpr]bool{}
	for _, stmt := range file.Stmt {
		a, ok := stmt.(*build.AssignExpr)
		if !ok || a.Op != "=" {
			continue
		}
		lhs, ok := a.LHS.(*build.Ident)
		if !ok || scan.counts[file][lhs.Name] != 1 {
			continue
		}
		call, ok := a.RHS.(*build.CallExpr)
		if !ok {
			continue
		}
		factory, ok := unwrapParens(call.X).(*build.Ident)
		if !ok || factory.Name != "rule" {
			continue
		}
		use, ok := occ[factory]
		if !ok || scan.resolve(use) != nil {
			continue
		}
		safe := true
		for _, arg := range call.List {
			kw, ok := arg.(*build.AssignExpr)
			if !ok || labelName(kw) == "" || labelName(kw) == "initializer" {
				safe = false
				break
			}
		}
		if safe {
			foreign[lhs] = true
			factories[call] = true
		}
	}
	return foreign, factories, scan
}

// privateRuleImplementation proves that the private def cannot escape via a
// file binding, apart from Bazel's positional rule implementation callback.
func privateRuleImplementation(file *build.File, def *build.DefStmt, scan *lexicalScan, factories map[*build.CallExpr]bool) bool {
	if scan == nil || !strings.HasPrefix(def.Name, "_") || scan.counts[file][def.Name] != 1 || scan.binds[file][def.Name] != def {
		return false
	}
	occ := map[build.Expr]lexicalOccurrence{}
	for _, o := range scan.occs {
		if o.name == def.Name {
			occ[o.node] = o
		}
	}
	safe := true
	treewalk.Walk(file, func(expr build.Expr, stack []build.Expr) {
		id, ok := expr.(*build.Ident)
		if !ok || id.Name != def.Name {
			return
		}
		o, ok := occ[id]
		if !ok || scan.resolve(o) != file {
			return
		}
		for i := len(stack) - 1; i >= 0; i-- {
			switch parent := stack[i].(type) {
			case *build.ParenExpr:
				continue
			case *build.CallExpr:
				if unwrapParens(parent.X) == id {
					return
				}
			case *build.AssignExpr:
				if parent.RHS == id && labelName(parent) == "implementation" && i > 0 {
					if call, ok := stack[i-1].(*build.CallExpr); ok && factories[call] {
						return
					}
				}
			}
			break
		}
		safe = false
	})
	return safe
}

// The index does not track imports or prove that discovery is complete. Do not
// offer a same-file edit for bindings that other files may load or call.
func externallyRelevantBinding(file *build.File, target symbolTarget) string {
	if target.scope == file && !strings.HasPrefix(target.name, "_") {
		return target.name
	}
	if def, ok := target.scope.(*build.DefStmt); ok && namedParam(def, target.name) {
		if isTopLevelDef(file, def) {
			return def.Name
		}
	}
	return ""
}

func isTopLevelDef(file *build.File, def *build.DefStmt) bool {
	topLevel := false
	treewalk.Walk(file, func(expr build.Expr, stack []build.Expr) {
		if expr != def {
			return
		}
		topLevel = true
		for _, parent := range stack {
			switch parent.(type) {
			case *build.DefStmt, *build.LambdaExpr:
				topLevel = false
			}
		}
	})
	return topLevel
}

// escapingNestedOrLambda reports whether target is a named parameter of a
// lambda or nested def that is used as a value (assigned, returned, stored, or
// passed as an argument), so external or indirect callers could break if the
// parameter is renamed. A nested def that is only called directly, or an
// immediately called lambda, does not escape. When a lambda is assigned to a
// top-level public name, exportedName is that name for importer hints.
func escapingNestedOrLambda(names *fileNames, target symbolTarget) (escapes bool, exportedName string) {
	file := names.file
	fn, ok := target.scope.(build.Expr)
	if !ok || !namedParam(fn, target.name) {
		return false, ""
	}
	switch fn := fn.(type) {
	case *build.LambdaExpr:
		treewalk.Walk(file, func(expr build.Expr, stack []build.Expr) {
			if expr != fn {
				return
			}
			if !isCallee(fn, stack) {
				escapes = true
			}
			// If assigned directly to a top-level public binding (e.g. double = lambda x: ...),
			// surface that binding name for possible-importer hints.
			for i := len(stack) - 1; i >= 0; i-- {
				if _, paren := stack[i].(*build.ParenExpr); paren {
					continue
				}
				if assign, ok := stack[i].(*build.AssignExpr); ok && assign.Op == "=" && unwrapParens(assign.RHS) == fn {
					if lhs, ok := assign.LHS.(*build.Ident); ok && !strings.HasPrefix(lhs.Name, "_") {
						inFunc := false
						for _, anc := range stack[:i] {
							switch anc.(type) {
							case *build.DefStmt, *build.LambdaExpr:
								inFunc = true
							}
						}
						if !inFunc {
							exportedName = lhs.Name
						}
					}
				}
				break
			}
		})
		return escapes, exportedName

	case *build.DefStmt:
		if isTopLevelDef(file, fn) {
			return false, ""
		}
		scan := names.scan(fn.Name)
		for _, o := range scan.occs {
			if o.name == fn.Name && !names.callees[o.node] && o.node != fn && scan.binds[scan.resolve(o)][fn.Name] == fn {
				return true, ""
			}
		}
	}
	return false, ""
}

// Known importers make refusals actionable; a missing result is never treated
// as evidence that the index or filesystem is complete.
func (s *Server) knownRenameImporters(ctx context.Context, path, name string) []string {
	workspace := s.ensureWorkspace()
	s.mu.RLock()
	docs := make(map[string]string, len(s.documents))
	for uri, doc := range s.documents {
		docs[filepath.Clean(uriToPath(uri))] = doc.Content
	}
	s.mu.RUnlock()
	paths := make(map[string]bool, len(docs))
	for p := range docs {
		paths[p] = true
	}
	if workspace != nil {
		workspace.mu.RLock()
		for p := range workspace.files {
			paths[p] = true
		}
		workspace.mu.RUnlock()
	}
	var found []string
	for p := range paths {
		if ctx.Err() != nil {
			break
		}
		if filepath.Clean(p) == filepath.Clean(path) {
			continue
		}
		content, ok := docs[p]
		if !ok {
			if !slices.ContainsFunc(workspace.containing(p), func(root string) bool { return withinWorkspace(root, p) }) {
				continue // a link to a file outside the workspace
			}
			data, err := filekind.ReadRegularFile(p) // a pipe would block
			if err != nil {
				continue
			}
			content = string(data)
		}
		other, err := parseStarlarkFile(source.WithoutBOM([]byte(content)), p, classify(s.classifier, p).FileKind)
		if err != nil {
			continue
		}
		for _, stmt := range other.Stmt {
			load, ok := stmt.(*build.LoadStmt)
			if !ok {
				continue
			}
			for _, from := range load.From {
				if from.Name != name {
					continue
				}
				rules := s.loadRules(p)
				resolved := workspace.resolveLoad(load.Module.Value, p, rules)
				if resolved == "" || loadMayReachWithSuffix(load.Module.Value, p, path, rules.loadSuffix) {
					found = append(found, p)
					break
				}
			}
		}
	}
	slices.Sort(found)
	return slices.Compact(found)
}

// getWordAndRangeAtPosition extracts the word and its range at a given line
// and character (UTF-16) position. A cursor at the end of a word selects it.
func getWordAndRangeAtPosition(content string, line, char int) (string, protocol.Range) {
	lineContent, ok := lineText(content, line)
	if !ok || char < 0 {
		return "", protocol.Range{}
	}
	lineContent = strings.TrimSuffix(lineContent, "\r")
	if char > utf16Len(lineContent) {
		return "", protocol.Range{}
	}
	pos := utf16ColToByte(lineContent, char)

	// Find start of word
	start := pos
	for start > 0 {
		r, size := utf8.DecodeLastRuneInString(lineContent[:start])
		if !isIdentRune(r) {
			break
		}
		start -= size
	}

	// Find end of word
	end := pos
	for end < len(lineContent) {
		r, size := utf8.DecodeRuneInString(lineContent[end:])
		if !isIdentRune(r) {
			break
		}
		end += size
	}

	if start == end {
		return "", protocol.Range{}
	}

	word := lineContent[start:end]
	wordRange := protocol.Range{
		Start: protocol.Position{Line: uint32(line), Character: uint32(byteToUTF16Col(lineContent, start))},
		End:   protocol.Position{Line: uint32(line), Character: uint32(byteToUTF16Col(lineContent, end))},
	}

	return word, wordRange
}

// isIdentRune reports whether r can appear in an identifier, using the same
// rules as isValidIdentifier.
func isIdentRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || (r >= '0' && r <= '9')
}

// isValidIdentifier reports whether name is a valid Starlark identifier:
// a Unicode letter or '_' followed by letters, digits or '_', and not a
// keyword, reserved word, or boolean/None constant.
func isValidIdentifier(name string) bool {
	if name == "" || source.IsReservedWord(name) || starlarkConstants[name] {
		return false
	}
	for i, r := range name {
		if r == '_' || unicode.IsLetter(r) || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}

// isKeyword returns true if the word is a Starlark keyword or boolean/None constant.
func isKeyword(word string) bool {
	return source.IsReservedWord(word) || starlarkConstants[word]
}

// reservesAssert reports whether assert is a keyword for the host of a file.
func (s *Server) reservesAssert(uri string) bool {
	class := classify(s.classifier, uriToPath(uri))
	p, ok := s.providerFor(uri).(builtins.EnvironmentProvider)
	if !ok {
		return false
	}
	env, _ := p.Environment(class.Dialect, class.FileKind)
	return env.Syntax.ReservesAssert
}

// parameterDefaults distinguishes default arguments from assignment
// statements. Both can be direct children of a DefStmt.
func parameterDefaults(file *build.File) map[build.Expr]bool {
	withDefault := map[build.Expr]bool{}
	treewalk.Walk(file, func(expr build.Expr, _ []build.Expr) {
		var params []build.Expr
		switch e := expr.(type) {
		case *build.DefStmt:
			params = e.Params
		case *build.LambdaExpr:
			params = e.Params
		}
		for _, p := range params {
			if _, ok := p.(*build.AssignExpr); ok {
				withDefault[p] = true
			}
		}
	})

	return withDefault
}

type lexicalOccurrence struct {
	name  string
	node  build.Expr
	scope []any
}

// lexicalScan is one pass of lexical resolution over a file: the first
// binding node of every name in every scope, how many times each scope binds
// the name, and the occurrences of the requested names with their scope
// chains (innermost first, ending with the file).
type lexicalScan struct {
	binds  map[any]map[string]build.Expr
	counts map[any]map[string]int
	occs   []lexicalOccurrence
}

// resolve returns the scope whose binding the occurrence refers to, or nil
// when the name is free (a builtin, a predeclared or an undefined name).
func (s *lexicalScan) resolve(o lexicalOccurrence) any {
	for _, sc := range o.scope {
		if s.binds[sc][o.name] != nil {
			return sc
		}
	}
	return nil
}

// lexicalBindings records declarations and the evaluation scope of each
// requested name. Definition and rename must agree on when a binding is
// visible, including inside defaults and comprehension iterables.
func lexicalBindings(file *build.File, names ...string) (map[any]map[string]build.Expr, []lexicalOccurrence) {
	scan := scanLexical(file, func(name string) bool { return slices.Contains(names, name) })
	return scan.binds, scan.occs
}

// scanLexical resolves file in one walk. Occurrences are recorded only for
// names accepted by want.
func scanLexical(file *build.File, want func(string) bool) *lexicalScan {
	_, skip := classifyIdents(file)
	return scanIdents(file, skip, want)
}

// scanIdents is scanLexical for a caller that has the identifiers to skip.
func scanIdents(file *build.File, skip map[*build.Ident]bool, want func(string) bool) *lexicalScan {
	withDefault := parameterDefaults(file)

	isScope := func(e build.Expr) bool {
		switch e.(type) {
		case *build.DefStmt, *build.LambdaExpr, *build.Comprehension:
			return true
		}
		return false
	}
	// Find only the nearest declaring scope. Avoid allocating a chain for
	// every expression when collecting declarations for the whole file.
	owner := func(stack []build.Expr) any {
		for i := len(stack) - 1; i >= 0; i-- {
			if isScope(stack[i]) {
				return stack[i]
			}
		}
		return file
	}
	// useChain returns scopes innermost first. The path contains ancestors followed
	// by the node itself. A parameter default and the first iterable of a
	// comprehension are evaluated in the scope enclosing the def, lambda or
	// comprehension, so that scope is left out of their chain. The scopes around a
	// scope never change, so all names in one scope share its chain.
	chains := map[any][]any{}
	useChain := func(path []build.Expr) []any {
		var out []any
		for i := len(path) - 2; i >= 0; i-- {
			if !isScope(path[i]) || evaluatedOutside(path, i, withDefault) {
				continue
			}
			if chain := chains[path[i]]; chain != nil && len(out) == 0 {
				return chain
			}
			out = append(out, path[i])
		}
		out = append(out, file)
		chains[out[0]] = out
		return out
	}

	scan := &lexicalScan{binds: map[any]map[string]build.Expr{}, counts: map[any]map[string]int{}}
	bind := func(scope any, name string, node build.Expr) {
		if scan.binds[scope] == nil {
			scan.binds[scope] = map[string]build.Expr{}
			scan.counts[scope] = map[string]int{}
		}
		// Reassignments refer to the same lexical name.
		if scan.binds[scope][name] == nil {
			scan.binds[scope][name] = node
		}
		scan.counts[scope][name]++
	}
	var bindPattern func(scope any, e build.Expr)
	bindPattern = func(scope any, e build.Expr) {
		switch v := e.(type) {
		case *build.Ident:
			bind(scope, v.Name, v)
		case *build.TypedIdent: // annotated parameter
			bindPattern(scope, v.Ident)
		case *build.ListExpr:
			for _, x := range v.List {
				bindPattern(scope, x)
			}
		case *build.TupleExpr:
			for _, x := range v.List {
				bindPattern(scope, x)
			}
		case *build.ParenExpr:
			bindPattern(scope, v.X)
		case *build.UnaryExpr:
			bindPattern(scope, v.X)
		case *build.AssignExpr:
			bindPattern(scope, v.LHS)
		}
	}

	var path []build.Expr // reused, because useChain does not keep it
	note := func(name string, stack []build.Expr, node ...build.Expr) {
		if want(name) {
			path = append(append(path[:0], stack...), node...)
			scan.occs = append(scan.occs, lexicalOccurrence{name, node[len(node)-1], useChain(path)})
		}
	}

	treewalk.Walk(file, func(expr build.Expr, stack []build.Expr) {
		outer := owner(stack)
		var parent build.Expr
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		switch e := expr.(type) {
		case *build.Ident:
			if !skip[e] {
				note(e.Name, stack, e)
			}
		case *build.TypedIdent:
			// Walk does not descend into an annotated name.
			id := e.GetIdent()
			note(id.Name, stack, e, id)
			if isDeclaration(e, parent) {
				bindPattern(outer, id)
			}
		case *build.DefStmt:
			bind(outer, e.Name, e)
			note(e.Name, stack, e)
			for _, p := range e.Params {
				bindPattern(e, p)
			}
		case *build.LambdaExpr:
			for _, p := range e.Params {
				bindPattern(e, p)
			}
		case *build.AssignExpr:
			if _, keyword := parent.(*build.CallExpr); keyword || withDefault[e] {
				return
			}
			if strings.HasSuffix(e.Op, "=") {
				bindPattern(outer, e.LHS)
			}
		case *build.ForStmt:
			bindPattern(outer, e.Vars)
		case *build.ForClause:
			bindPattern(outer, e.Vars)
		case *build.LoadStmt:
			for _, id := range e.To {
				bind(outer, id.Name, e)
			}
		}
	})

	return scan
}

// renameCapture reports (as a non-empty message) when renaming target to
// newName could change what a name refers to: newName is already bound in a
// scope between a use of the target and the scope that binds it (the rename
// would merge two variables or make the inner binding shadow it), or newName
// is used where it would start resolving to the renamed binding. scan must
// hold the occurrences of both names. Only occurrences that resolve to the
// target binding are judged, so same-named variables elsewhere do not matter.
func renameCapture(scan *lexicalScan, target symbolTarget, newName string) string {
	for _, o := range scan.occs {
		if o.name != target.name || scan.resolve(o) != target.scope {
			continue
		}
		for _, sc := range o.scope {
			if scan.binds[sc][newName] != nil {
				return fmt.Sprintf("cannot rename %q to %q: %q is already bound in a scope where %q is used, so the rename would change which variable a name refers to", target.name, newName, newName, target.name)
			}
			if sc == target.scope {
				break
			}
		}
	}
	for _, o := range scan.occs {
		if o.name != newName {
			continue
		}
		for _, sc := range o.scope {
			if scan.binds[sc][newName] != nil {
				break // resolves to its own binding, unaffected
			}
			if sc == target.scope {
				return fmt.Sprintf("cannot rename %q to %q: %q is already used where %q is bound, so the renamed variable would capture it", target.name, newName, newName, target.name)
			}
		}
	}
	return ""
}

// evaluatedOutside reports whether the node at the end of path, which lies
// below the scope node path[i], is evaluated in the scope enclosing path[i]
// rather than inside it: a parameter default of a def or lambda, or the first
// iterable of a comprehension.
func evaluatedOutside(path []build.Expr, i int, withDefault map[build.Expr]bool) bool {
	if i+2 >= len(path) {
		return false
	}
	child, next := path[i+1], path[i+2]
	switch scope := path[i].(type) {
	case *build.DefStmt:
		return isDefault(withDefault, child, next)
	case *build.LambdaExpr:
		return isDefault(withDefault, child, next)
	case *build.Comprehension:
		if len(scope.Clauses) == 0 || child != scope.Clauses[0] {
			return false
		}
		fc, ok := child.(*build.ForClause)
		return ok && next == fc.X
	}
	return false
}

// isDefault reports whether child is a parameter with a default (a member of
// withDefault) and next is that default expression (not the parameter name).
func isDefault(withDefault map[build.Expr]bool, child, next build.Expr) bool {
	if !withDefault[child] {
		return false
	}
	a, ok := child.(*build.AssignExpr)
	return ok && next != a.LHS
}

// isDeclaration reports whether typed, with the given parent, is a statement such as
// "x: int", which declares a name without a value.
func isDeclaration(typed *build.TypedIdent, parent build.Expr) bool {
	switch p := parent.(type) {
	case *build.File, *build.IfStmt, *build.ForStmt:
		return true
	case *build.DefStmt:
		return slices.Contains(p.Body, build.Expr(typed))
	}
	return false
}
