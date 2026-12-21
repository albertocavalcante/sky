package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/bazelbuild/buildtools/build"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func (s *Server) handleCompletion(ctx context.Context, params json.RawMessage) (any, error) {
	var p protocol.CompletionParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, fmt.Errorf("parsing completion params: %w", err)
	}

	// Copy document content while holding lock to avoid race conditions
	s.mu.RLock()
	doc, ok := s.documents[p.TextDocument.Uri]
	snippetSupport := s.snippetSupport
	var content string
	var docURI string
	if ok {
		content = doc.Content
		docURI = doc.URI
	}
	s.mu.RUnlock()

	if !ok {
		return &protocol.CompletionList{Items: []protocol.CompletionItem{}}, nil
	}

	offset := lineCharToOffset(content, int(p.Position.Line), int(p.Position.Character))
	if offset >= 0 && completionInCommentOrString(content, offset) {
		return &protocol.CompletionList{Items: []protocol.CompletionItem{}}, nil
	}

	// Reuse the immutable snapshot captured above.
	docSnapshot := doc

	// Get the prefix being typed
	prefix := getCompletionPrefix(content, int(p.Position.Line), int(p.Position.Character))

	var items []protocol.CompletionItem
	modules := s.documentModules(docURI)
	scope := sync.OnceValue(func() *completionScope {
		return s.completionScopeAt(docURI, content, p.Position, prefix)
	})
	bound := func(name string) bool { return scope().bound(name) }

	// Check if we're completing a module member (e.g., "json.")
	if dotIdx := strings.LastIndex(prefix, "."); dotIdx >= 0 {
		moduleName := prefix[:dotIdx]
		memberPrefix := prefix[dotIdx+1:]
		if i := slices.IndexFunc(modules, func(m builtins.TypeDef) bool { return m.Name == moduleName }); i >= 0 && !bound(moduleName) {
			items = getModuleMemberCompletions(modules[i], memberPrefix)
		}
	} else {
		// Complete keywords, builtins, and document symbols
		// Use provider-aware keyword completions to avoid duplicates
		providerItems := s.getProviderBuiltinCompletions(prefix, p.TextDocument.Uri)
		items = slices.Concat(
			keywordCompletionsFiltered(prefix, providerItems),
			providerItems,
			getModuleCompletions(modules, prefix, bound),
			getParameterCompletions(scope(), prefix),
			s.getDocumentSymbolCompletions(docSnapshot, scope(), prefix),
		)
		// A loaded binding shadows a builtin of the same name. Keep only
		// the visible local binding, including when it is renamed by load().
		loaded := getLoadedCompletions(scope(), prefix)
		items = mergeLoadedCompletions(items, loaded)
	}

	if !snippetSupport {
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
	if s.builtins == nil {
		return getBuiltinCompletions(prefix)
	}

	// Get dialect and file kind from URI
	dialect, kind := s.getDialectAndKind(uri)

	// Get builtins from provider for this dialect/kind
	b, err := s.builtins.Builtins(dialect, kind)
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
	provider, ok := s.builtins.(builtins.ModuleProvider)
	if !ok {
		return nil
	}
	dialect, kind := s.getDialectAndKind(uri)
	return provider.Modules(dialect, kind)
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
func (s *Server) completionScopeAt(uri, content string, pos protocol.Position, prefix string) *completionScope {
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
	// Any identifier works: its scope chain, not its name, is what matters.
	// A fixed one avoids prefixes such as "in" that parse as keywords.
	const ident = "_"
	head := content[:start] + ident
	closers := missingClosers(content[:start])
	closed := head + closers
	path := uriToPath(uri)
	for _, candidate := range []string{
		// The rest of the word after the cursor is not part of the prefix.
		head + strings.TrimLeftFunc(content[cursor:], isIdentRune),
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
		case '(':
			closers = append(closers, ')')
		case '[':
			closers = append(closers, ']')
		case '{':
			closers = append(closers, '}')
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

// getParameterCompletions returns the parameters of the functions and lambdas
// enclosing the completion, innermost first.
func getParameterCompletions(scope *completionScope, prefix string) []protocol.CompletionItem {
	if scope == nil {
		return nil
	}
	var items []protocol.CompletionItem
	seen := map[string]bool{}
	for _, enclosing := range scope.chain {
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
			id := parameterIdent(param)
			if id == nil || seen[id.Name] || id.Name == prefix || !strings.HasPrefix(id.Name, prefix) {
				continue
			}
			seen[id.Name] = true
			items = append(items, completionItem(id.Name, protocol.CompletionItemKindVariable, "parameter", false))
		}
	}
	return items
}

// mergeLoadedCompletions gives loaded bindings precedence over builtins and
// modules of the same name without repeatedly scanning the completion list.
func mergeLoadedCompletions(items, loaded []protocol.CompletionItem) []protocol.CompletionItem {
	if len(loaded) == 0 {
		return items
	}
	names := make(map[string]struct{}, len(loaded))
	for _, item := range loaded {
		names[item.Label] = struct{}{}
	}
	items = slices.DeleteFunc(items, func(item protocol.CompletionItem) bool {
		_, exists := names[item.Label]
		return exists
	})
	return append(items, loaded...)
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
		return p.Ident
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
	f, err := doc.parse(uriToPath(doc.URI), filekind.KindStarlark)
	if err != nil {
		if scope == nil {
			return items
		}
		f = scope.file
	}

	// Find all assignments and function definitions
	for _, stmt := range f.Stmt {
		switch st := stmt.(type) {
		case *build.DefStmt:
			// Add the function name itself as a completion
			name := st.Name
			if strings.HasPrefix(name, prefix) && name != prefix {
				items = append(items, protocol.CompletionItem{
					Label:            name,
					Kind:             protocol.CompletionItemKindFunction,
					Detail:           "function",
					InsertText:       name + "($0)",
					InsertTextFormat: protocol.InsertTextFormatSnippet,
				})
			}
		case *build.AssignExpr:
			if ident, ok := st.LHS.(*build.Ident); ok {
				if at, _ := ident.Span(); err != nil && at.Byte == scope.start {
					continue // the placeholder
				}
				name := ident.Name
				if strings.HasPrefix(name, prefix) && name != prefix {
					items = append(items, protocol.CompletionItem{
						Label:  name,
						Kind:   protocol.CompletionItemKindVariable,
						Detail: "variable",
					})
				}
			}
		}
	}

	return items
}
