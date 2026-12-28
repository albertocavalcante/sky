package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/albertocavalcante/starlark-cst-go/syntax"
	hir "github.com/albertocavalcante/starlark-hir-go"
	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/dialectnames"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/hirhost"
	"github.com/albertocavalcante/sky/internal/starlark/members"
	"github.com/albertocavalcante/sky/internal/starlark/query/index"
	"github.com/albertocavalcante/sky/internal/starlark/typeinfo"
)

func (s *Server) handleCompletion(ctx context.Context, params json.RawMessage, snap *definitionSnapshot) (any, error) {
	var p protocol.CompletionParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, fmt.Errorf("parsing completion params: %w", err)
	}

	if ctx.Err() != nil {
		return nil, &ResponseError{Code: CodeRequestCancelled, Message: "completion request cancelled"}
	}
	if snap == nil {
		snap = s.captureDefinition(p.TextDocument.Uri)
	}
	doc := snap.caller
	if doc == nil {
		return &protocol.CompletionList{Items: []protocol.CompletionItem{}}, nil
	}
	s.mu.RLock()
	snippetSupport := s.snippetSupport
	s.mu.RUnlock()
	content, docURI := doc.Content, doc.URI
	offset := lineCharToOffset(content, int(p.Position.Line), int(p.Position.Character))
	if start, inside := doc.triviaAt(offset); inside {
		items, err := s.loadSymbolCompletions(snap, start, offset)
		if err == nil && items == nil {
			items = s.dictionaryKeyCompletions(doc, start, offset)
		}
		if ctx.Err() != nil {
			return nil, &ResponseError{Code: CodeRequestCancelled, Message: "completion request cancelled"}
		}
		if err != nil {
			return nil, err
		}
		if items == nil {
			items = []protocol.CompletionItem{}
		}
		return &protocol.CompletionList{Items: items}, nil
	}

	useSnippets := snippetSupport && !parenFollows(content, offset)

	// Get the prefix being typed
	prefix := getCompletionPrefix(content, int(p.Position.Line), int(p.Position.Character))

	var items []protocol.CompletionItem
	modules := s.documentModules(docURI)
	scope := sync.OnceValue(func() *completionScope {
		return s.completionScopeAt(doc, p.Position, prefix)
	})
	bound := func(name string) bool { return scope().bound(name) }

	// A member can belong to a host module or a value bound in the file.
	if dotIdx := strings.LastIndex(prefix, "."); dotIdx >= 0 {
		moduleName := prefix[:dotIdx]
		memberPrefix := prefix[dotIdx+1:]
		root, _, _ := strings.Cut(moduleName, ".")
		if module, ok := s.moduleOf(docURI, modules, moduleName); ok && !bound(root) {
			items = getModuleMemberCompletions(module, memberPrefix)
		} else {
			items = s.valueMemberCompletions(ctx, doc, offset, moduleName, memberPrefix, useSnippets)
		}
	} else {
		// Complete keywords, builtins, and document symbols
		// Use provider-aware keyword completions to avoid duplicates
		providerItems := s.getProviderBuiltinCompletions(prefix, p.TextDocument.Uri)
		keywords, err := s.callKeywords(snap, int(p.Position.Line), offset, prefix, modules)
		if err != nil {
			return nil, err
		}
		items = visibleCompletions(
			keywordCompletionsFiltered(prefix, providerItems),
			providerItems,
			getModuleCompletions(modules, prefix, bound),
			s.getDocumentSymbolCompletions(doc, scope(), prefix),
			getLocalCompletions(scope(), prefix),
			getLoadedCompletions(scope(), prefix),
			keywords,
		)
	}

	if ctx.Err() != nil {
		return nil, &ResponseError{Code: CodeRequestCancelled, Message: "completion request cancelled"}
	}
	if !useSnippets {
		for i := range items {
			if items[i].InsertTextFormat == protocol.InsertTextFormatSnippet {
				items[i].InsertText = items[i].Label
				items[i].InsertTextFormat = protocol.InsertTextFormatPlainText
			}
		}
	}

	// CompletionList.items must encode as a JSON array even when nothing matches.
	if items == nil {
		items = []protocol.CompletionItem{}
	}

	return &protocol.CompletionList{
		IsIncomplete: false,
		Items:        items,
	}, nil
}

// parenFollows reports whether the name at offset already has the "(" of a call: it is the
// next character on the line after the rest of the name and spaces.
func parenFollows(content string, offset int) bool {
	if offset < 0 {
		return false
	}
	rest := strings.TrimLeftFunc(content[offset:], isIdentRune)
	return strings.HasPrefix(strings.TrimLeft(rest, " \t"), "(")
}

// getCompletionPrefix extracts the identifier prefix at the cursor position.
// character is a UTF-16 column.
func getCompletionPrefix(content string, line, character int) string {
	lineContent, ok := lineText(content, line)
	if !ok {
		return "" // line number exceeds content
	}
	lineContent = strings.TrimSuffix(lineContent, "\r")
	character = utf16ColToByte(lineContent, character)

	// Walk backwards to find the start of the identifier
	start := character
	for start > 0 {
		ch, size := utf8.DecodeLastRuneInString(lineContent[:start])
		if !isIdentRune(ch) && ch != '.' {
			break
		}
		start -= size
	}

	return lineContent[start:character]
}

// Starlark keywords
var starlarkKeywords = []string{
	"and", "break", "continue", "def", "elif", "else", "for", "if", "in",
	"lambda", "load", "not", "or", "pass", "return", "while",
	"True", "False", "None",
}

// Starlark builtin functions
var starlarkBuiltins = []string{
	"abs", "all", "any", "bool", "bytes", "dict", "dir", "enumerate",
	"fail", "float", "getattr", "hasattr", "hash", "int", "len", "list",
	"max", "min", "print", "range", "repr", "reversed", "sorted", "str",
	"tuple", "type", "zip",
}

// completionItem creates a completion item with optional snippet support.
func completionItem(label string, kind protocol.CompletionItemKind, detail string, isFunc bool) protocol.CompletionItem {
	item := protocol.CompletionItem{
		Label:  label,
		Kind:   kind,
		Detail: detail,
	}
	if isFunc {
		item.InsertText = label + "($0)"
		item.InsertTextFormat = protocol.InsertTextFormatSnippet
	}
	return item
}

func getBuiltinCompletions(prefix string) []protocol.CompletionItem {
	items := make([]protocol.CompletionItem, 0, len(starlarkBuiltins))
	for _, fn := range starlarkBuiltins {
		if strings.HasPrefix(fn, prefix) {
			items = append(items, completionItem(fn, protocol.CompletionItemKindFunction, "builtin function", true))
		}
	}
	return items
}

// getKeywordCompletionsFiltered returns keyword completions, excluding items
// that are provided by the builtins provider (True, False, None are globals, not keywords).
func keywordCompletionsFiltered(prefix string, providerItems []protocol.CompletionItem) []protocol.CompletionItem {
	excludeFromKeywords := map[string]bool{}
	for _, item := range providerItems {
		excludeFromKeywords[item.Label] = true
	}

	items := make([]protocol.CompletionItem, 0, len(starlarkKeywords))
	for _, kw := range starlarkKeywords {
		if excludeFromKeywords[kw] {
			continue
		}
		if strings.HasPrefix(kw, prefix) {
			items = append(items, completionItem(kw, protocol.CompletionItemKindKeyword, "keyword", false))
		}
	}
	return items
}

// getProviderBuiltinCompletions returns completions from the builtins provider.
// Falls back to hardcoded builtins if no provider is configured.
// Uses dialect/kind detection based on the document URI to return appropriate builtins.
func (s *Server) getProviderBuiltinCompletions(prefix string, uri string) []protocol.CompletionItem {
	// Fall back to hardcoded builtins if no provider
	provider := s.providerFor(uri)
	if provider == nil {
		return getBuiltinCompletions(prefix)
	}

	// Get dialect and file kind from URI
	dialect, kind := s.getDialectAndKind(uri)

	// Get builtins from provider for this dialect/kind
	b, err := provider.Builtins(dialect, kind)
	if err != nil {
		// Fall back to hardcoded on error
		return getBuiltinCompletions(prefix)
	}

	var items []protocol.CompletionItem

	// Add builtin functions
	for _, fn := range b.Functions {
		if strings.HasPrefix(fn.Name, prefix) {
			detail := formatFunctionDetail(fn)
			items = append(items, completionItem(fn.Name, protocol.CompletionItemKindFunction, detail, true))
		}
	}

	// Add builtin types
	for _, typ := range b.Types {
		if strings.HasPrefix(typ.Name, prefix) {
			detail := typ.Doc
			if detail == "" {
				detail = "builtin type"
			}
			items = append(items, completionItem(typ.Name, protocol.CompletionItemKindClass, detail, true))
		}
	}

	// Add builtin globals
	for _, g := range b.Globals {
		if strings.HasPrefix(g.Name, prefix) {
			detail := g.Type
			if g.Doc != "" {
				detail = g.Doc
			}
			items = append(items, completionItem(g.Name, protocol.CompletionItemKindConstant, detail, false))
		}
	}

	return items
}

// formatFunctionDetail creates a detail string for function completion.
func formatFunctionDetail(fn builtins.Signature) string {
	if fn.Doc != "" {
		return fn.Doc
	}
	// Build signature as fallback
	var params []string
	for _, p := range fn.Params {
		params = append(params, p.Name)
	}
	sig := fn.Name + "(" + strings.Join(params, ", ") + ")"
	if fn.ReturnType != "" {
		sig += " -> " + fn.ReturnType
	}
	return sig
}

// documentModules returns the modules the provider predeclares for uri.
func (s *Server) documentModules(uri string) []builtins.TypeDef {
	dialect, kind := s.getDialectAndKind(uri)
	return s.modulesFor(uri, dialect, kind)
}

func (s *Server) modulesFor(uri, dialect string, kind filekind.Kind) []builtins.TypeDef {
	provider, ok := s.providerFor(uri).(builtins.ModuleProvider)
	if !ok {
		return nil
	}
	return provider.Modules(dialect, kind)
}

// moduleOf returns the module with this name. In a dialect file, a module can contain
// others, such as "os.path".
func (s *Server) moduleOf(uri string, modules []builtins.TypeDef, name string) (builtins.TypeDef, bool) {
	if d, ok := s.definedDialect(uriToPath(uri)); ok {
		return dialectnames.Module(d.names, name)
	}
	i := slices.IndexFunc(modules, func(m builtins.TypeDef) bool { return m.Name == name })
	if i < 0 {
		return builtins.TypeDef{}, false
	}
	return modules[i], true
}

func getModuleCompletions(modules []builtins.TypeDef, prefix string, bound func(string) bool) []protocol.CompletionItem {
	var items []protocol.CompletionItem
	for _, mod := range modules {
		if strings.HasPrefix(mod.Name, prefix) && !bound(mod.Name) {
			items = append(items, completionItem(mod.Name, protocol.CompletionItemKindModule, "module", false))
		}
	}
	return items
}

// hasUnknownType reports whether the value in front of a dot surely has no type, such
// as ctx or ctx.attr. That is the most frequent case, and to infer types costs much
// more than to find out.
func hasUnknownType(src members.Source, receiver string, dot int) bool {
	if receiver == "" {
		return false
	}
	if strings.Contains(receiver, ".") {
		return true // a method, or a member of a value that is not known
	}
	variable, _, ok := src.Model().VariableAt(dot - len(receiver))
	if !ok {
		return true
	}
	if variable.Kind() != hir.SymbolParam {
		return false
	}
	definitions := 0
	var at syntax.Span
	for at = range variable.Definitions() {
		definitions++
	}
	isAnnotated := strings.HasPrefix(strings.TrimLeft(src.Text[at.End:], " \t"), ":")
	isRest := strings.HasSuffix(strings.TrimRight(src.Text[:at.Start], " \t"), "*")
	return definitions == 1 && !isAnnotated && !isRest
}

// valueMemberCompletions replaces only the member, including the suffix
// after the cursor. Keep the rest of the buffer for shadowing checks.
func (s *Server) valueMemberCompletions(ctx context.Context, doc *Document, offset int, receiver, prefix string, snippets bool) []protocol.CompletionItem {
	start := offset - len(prefix)
	env, ok := s.memberEnvironment(doc.URI)
	if !ok {
		return nil
	}

	end := len(doc.Content) - len(strings.TrimLeftFunc(doc.Content[offset:], isIdentRune))
	// Even an empty member or a keyword prefix needs a selector node.
	head := withoutBOM(doc.Content[:start])
	dot := len(head) - 1
	var src members.Source
	host := hirhost.Of(env)
	intact := isValidIdentifier(doc.Content[start:end])
	if intact {
		src = doc.memberSource(host) // any other member name would do as well
	} else {
		src = members.Read(head+"_"+doc.Content[end:], host)
	}
	// The identifier prefix stops at a bracket or a quote. Leave what is in front of
	// the dot to the syntax tree then, including when the field is empty.
	var set members.Set
	switch {
	case receiver == "":
		set.Fields = members.IndexedFields(src, dot, env)
	case !strings.Contains(receiver, "."):
		set = members.At(src, syntax.Span{Start: dot - len(receiver), End: dot}, env)
	}
	methods := env.LiteralMethods
	if hasMethods := len(methods.String)+len(methods.List)+len(methods.Dict) > 0; set.IsEmpty() && hasMethods && !hasUnknownType(src, receiver, dot) {
		var typed *typeinfo.File
		if intact {
			typed = doc.types(env)
		} else {
			typed = typeinfo.New(src.File, src.Model(), env)
		}
		if typed != nil {
			set.Methods = typed.Methods(ctx, dot, methods)
		}
	}
	if set.IsEmpty() {
		return nil
	}
	lines := doc.lineIndex()
	editRange := protocol.Range{Start: lines.position(start), End: lines.position(end)}
	var items []protocol.CompletionItem
	addField := func(name, doc string) {
		if !strings.HasPrefix(name, prefix) {
			return
		}
		item := protocol.CompletionItem{
			Label: name, Kind: protocol.CompletionItemKindField,
			TextEdit: protocol.Or_InsertReplaceEdit_TextEdit{Value: protocol.TextEdit{Range: editRange, NewText: name}},
		}
		if doc != "" {
			item.Documentation.Value = doc
		}
		items = append(items, item)
	}
	for _, field := range set.Fields {
		addField(field.Name, "")
	}
	for _, field := range set.ProviderFields {
		addField(field.Name, field.Doc)
	}
	for _, field := range set.SharedFields {
		addField(field.Name, "")
	}
	for _, name := range set.Methods {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		item := protocol.CompletionItem{Label: name, Kind: protocol.CompletionItemKindMethod}
		text := name
		if snippets {
			text += "($0)"
			item.InsertTextFormat = protocol.InsertTextFormatSnippet
		}
		item.TextEdit.Value = protocol.TextEdit{Range: editRange, NewText: text}
		items = append(items, item)
	}
	slices.SortFunc(items, func(a, b protocol.CompletionItem) int { return strings.Compare(a.Label, b.Label) })
	return slices.CompactFunc(items, func(a, b protocol.CompletionItem) bool { return a.Label == b.Label })
}

func getModuleMemberCompletions(mod builtins.TypeDef, prefix string) []protocol.CompletionItem {
	var items []protocol.CompletionItem
	for _, fn := range mod.Methods {
		if strings.HasPrefix(fn.Name, prefix) {
			items = append(items, completionItem(fn.Name, protocol.CompletionItemKindFunction, mod.Name+"."+fn.Name, true))
		}
	}
	for _, field := range mod.Fields {
		if strings.HasPrefix(field.Name, prefix) {
			items = append(items, completionItem(field.Name, protocol.CompletionItemKindConstant, mod.Name+"."+field.Name, false))
		}
	}
	return items
}

// completionScope describes what is lexically visible at a completion.
type completionScope struct {
	file  *build.File // the buffer, repaired if it did not parse
	start int         // byte offset of the placeholder identifier
	chain []any       // enclosing scopes, innermost first
	binds map[any]map[string]build.Expr
}

// bound reports whether name has a visible lexical binding.
func (c *completionScope) bound(name string) bool {
	if c == nil {
		return false
	}
	return slices.ContainsFunc(c.chain, func(scope any) bool { return c.binds[scope][name] != nil })
}

// completionScopeAt resolves the scopes visible where the completion prefix
// starts. The prefix may leave the buffer incomplete, so it is replaced by a
// placeholder identifier before parsing. If the buffer still does not parse,
// the text after the placeholder is dropped, open brackets are closed and, for
// an unfinished block header, a body is added. It returns nil for a buffer
// that cannot be repaired.
func (s *Server) completionScopeAt(doc *Document, pos protocol.Position, prefix string) *completionScope {
	content := doc.Content
	lineStart := 0
	for range pos.Line {
		i := strings.IndexByte(content[lineStart:], '\n')
		if i < 0 {
			return nil
		}
		lineStart += i + 1
	}
	line, _, _ := strings.Cut(content[lineStart:], "\n")
	cursor := lineStart + utf16ColToByte(strings.TrimSuffix(line, "\r"), int(pos.Character))
	start := cursor - len(prefix)
	if start < lineStart {
		return nil
	}
	path := uriToPath(doc.URI)
	if names, err := doc.names(path, classify(s.classifier, path).FileKind); err == nil {
		if scope := scopeOfUse(names, content[start:], start); scope != nil {
			return scope
		}
	}
	return s.placeholderScope(path, content[:start], strings.TrimLeftFunc(content[cursor:], isIdentRune))
}

// placeholderScope resolves the scopes visible between before and after.
func (s *Server) placeholderScope(path, before, after string) *completionScope {
	start := len(before)
	// Any identifier works: its scope chain, not its name, is what matters.
	// A fixed one avoids prefixes such as "in" that parse as keywords.
	const ident = "_"
	head := before + ident
	closers := missingClosers(before)
	closed := head + closers
	for _, candidate := range []string{
		// The rest of the word after the cursor is not part of the prefix.
		head + after,
		closed,
		closed + ": pass",          // block header
		head + " else _" + closers, // conditional expression
		head + ": _" + closers,     // dict value, lambda body
	} {
		file, err := parseDefinitionFile(s.classifier, path, candidate)
		if err != nil {
			continue
		}
		binds, uses := lexicalBindings(file, ident)
		for _, use := range uses {
			if at, _ := use.node.Span(); at.Byte == start {
				return &completionScope{file: file, start: start, chain: use.scope, binds: binds}
			}
		}
		// Text after the cursor can extend the placeholder, as in json.en|code.
	}
	return nil
}

// scopeOfUse returns what is visible at start when the file parses and rest
// starts with a name that the code there only uses. A placeholder would then
// give the same answer. A name that is bound at start would complete itself.
func scopeOfUse(names *fileNames, rest string, start int) *completionScope {
	word := rest[:len(rest)-len(strings.TrimLeftFunc(rest, isIdentRune))]
	for _, i := range names.at[word] {
		use := names.all.occs[i]
		id, ok := use.node.(*build.Ident)
		if !ok || id.NamePos.Byte != start {
			continue
		}
		if names.declarations[id] || slices.ContainsFunc(use.scope, func(scope any) bool { return names.all.binds[scope][word] == id }) {
			return nil
		}
		return &completionScope{file: names.file, start: start, chain: use.scope, binds: names.all.binds}
	}
	return nil
}

// missingClosers returns the closing brackets that content still needs,
// ignoring brackets in strings and comments.
func missingClosers(content string) string {
	var closers []byte // outermost first
	for i := 0; i < len(content); {
		if next, _, trivia := skipCompletionTrivia(content, i, len(content)); trivia {
			i = next
			continue
		}
		switch ch := content[i]; ch {
		case '(', '[', '{':
			closers = append(closers, closingBracket(ch))
		case ')', ']', '}':
			if n := len(closers); n > 0 && closers[n-1] == ch {
				closers = closers[:n-1]
			}
		}
		i++
	}
	slices.Reverse(closers)
	return string(closers)
}

// getLocalCompletions returns the parameters and variables of the functions,
// lambdas and comprehensions enclosing the completion, innermost first.
func getLocalCompletions(scope *completionScope, prefix string) []protocol.CompletionItem {
	if scope == nil {
		return nil
	}
	var items []protocol.CompletionItem
	seen := map[string]bool{}
	add := func(name string, kind protocol.CompletionItemKind, detail string) {
		if !seen[name] && name != prefix && strings.HasPrefix(name, prefix) {
			items = append(items, completionItem(name, kind, detail, kind == protocol.CompletionItemKindFunction))
		}
		seen[name] = true
	}
	for _, enclosing := range scope.chain {
		if enclosing == scope.file {
			break // the names of the file are offered apart
		}
		var params []build.Expr
		switch fn := enclosing.(type) {
		case *build.DefStmt:
			params = fn.Params
		case *build.LambdaExpr:
			params = fn.Params
		}
		// The user is naming a new parameter, not using one.
		if slices.ContainsFunc(params, func(param build.Expr) bool {
			id := parameterIdent(param)
			if id == nil {
				return false
			}
			at, _ := id.Span()
			return at.Byte == scope.start
		}) {
			return nil
		}
		for _, param := range params {
			if id := parameterIdent(param); id != nil {
				add(id.Name, protocol.CompletionItemKindVariable, "parameter")
			}
		}
		binds := scope.binds[enclosing]
		for _, name := range slices.Sorted(maps.Keys(binds)) {
			if at, _ := binds[name].Span(); at.Byte == scope.start {
				continue // the placeholder
			}
			if _, ok := binds[name].(*build.DefStmt); ok {
				add(name, protocol.CompletionItemKindFunction, "function")
			} else {
				add(name, protocol.CompletionItemKindVariable, "variable")
			}
		}
	}
	return items
}

// visibleCompletions joins groups ordered from the outermost scope to the
// innermost and keeps one item for each label: the innermost, which shadows the
// others.
func visibleCompletions(groups ...[]protocol.CompletionItem) []protocol.CompletionItem {
	seen := map[string]bool{}
	for i, group := range slices.Backward(groups) {
		var kept []protocol.CompletionItem
		for _, item := range group {
			if !seen[item.Label] {
				seen[item.Label] = true
				kept = append(kept, item)
			}
		}
		groups[i] = kept
	}
	return slices.Concat(groups...)
}

// getLoadedCompletions offers local load bindings visible at the cursor.
// The scope tree may be repaired when the user is typing an unfinished call.
func getLoadedCompletions(scope *completionScope, prefix string) []protocol.CompletionItem {
	if scope == nil {
		return nil
	}
	var items []protocol.CompletionItem
	seen := map[string]bool{}
	for _, stmt := range scope.file.Stmt {
		load, ok := stmt.(*build.LoadStmt)
		if !ok {
			continue
		}
		for _, id := range load.To {
			name := id.Name
			if seen[name] || name == prefix || !strings.HasPrefix(name, prefix) {
				continue
			}
			for _, enclosing := range scope.chain {
				binding := scope.binds[enclosing][name]
				if binding == nil {
					continue
				}
				if binding == load {
					items = append(items, completionItem(name, protocol.CompletionItemKindVariable, "loaded symbol", false))
					seen[name] = true
				}
				break
			}
		}
	}
	return items
}

// parameterIdent returns the name declared by a parameter, or nil for a bare *.
func parameterIdent(param build.Expr) *build.Ident {
	switch p := param.(type) {
	case *build.Ident:
		return p
	case *build.TypedIdent:
		return p.GetIdent()
	case *build.AssignExpr: // default value
		return parameterIdent(p.LHS)
	case *build.UnaryExpr: // *args or **kwargs
		return parameterIdent(p.X)
	}
	return nil
}

// getDocumentSymbolCompletions extracts top-level symbols defined in the
// document. While the document does not parse, it uses the repaired tree.
func (s *Server) getDocumentSymbolCompletions(doc *Document, scope *completionScope, prefix string) []protocol.CompletionItem {
	var items []protocol.CompletionItem

	// Parse the document to find defined symbols
	path := uriToPath(doc.URI)
	f, err := doc.parse(path, classify(s.classifier, path).FileKind)
	if err != nil {
		if scope == nil {
			return items
		}
		f = scope.file
	}

	// A later binding of a name replaces the earlier one.
	byName := map[string]int{}
	add := func(item protocol.CompletionItem) {
		if !strings.HasPrefix(item.Label, prefix) || item.Label == prefix {
			return
		}
		if i, exists := byName[item.Label]; exists {
			items[i] = item
			return
		}
		byName[item.Label] = len(items)
		items = append(items, item)
	}
	for _, stmt := range f.Stmt {
		switch st := stmt.(type) {
		case *build.DefStmt:
			add(completionItem(st.Name, protocol.CompletionItemKindFunction, "function", true))
		case *build.AssignExpr:
			for _, ident := range index.AssignmentIdentifiers(st.LHS) {
				if at, _ := ident.Span(); err != nil && at.Byte == scope.start {
					continue // the placeholder
				}
				add(completionItem(ident.Name, protocol.CompletionItemKindVariable, "variable", false))
			}
		}
	}

	return items
}
