package lsp

import (
	"cmp"
	"slices"
	"strings"

	"github.com/albertocavalcante/starlark-cst-go/ast"
	"github.com/albertocavalcante/starlark-cst-go/parser"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
	hir "github.com/albertocavalcante/starlark-hir-go"
	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/protocol"
)

type loadSymbolSlot struct {
	module, prefix, alias string
	word                  protocol.Range
	taken                 map[string]bool
}

// loadSymbolSlotAt identifies the source string in a direct or aliased
// binding. The module string and other strings never qualify.
func (s *Server) loadSymbolSlotAt(doc *Document, start, cursor int) *loadSymbolSlot {
	text := doc.Content
	if text[start] == '#' || !strings.Contains(text[:start], "load") {
		return nil
	}
	quote := text[start : start+1]
	if triple := strings.Repeat(quote, 3); strings.HasPrefix(text[start:], triple) {
		quote = triple
	}
	from := start + len(quote)
	if cursor < from || strings.IndexFunc(text[from:cursor], func(r rune) bool { return !isIdentRune(r) }) >= 0 {
		return nil
	}
	end := len(text) - len(strings.TrimLeftFunc(text[cursor:], isIdentRune))
	// Repair only the closing quote in the parse used for this request.
	// The edit never touches either delimiter.
	if !strings.HasPrefix(text[end:], quote) {
		if end < len(text) && !strings.ContainsRune(")\r\n", rune(text[end])) {
			return nil
		}
		text = text[:end] + quote + text[end:]
	}
	src := withoutBOM(text)
	bom := len(text) - len(src)
	tree := parser.ParseFile([]byte(src))
	file, ok := ast.AsFile(tree.Root())
	if !ok {
		return nil
	}
	for _, load := range file.LoadStatements() {
		span := load.Node().Span()
		if start-bom < span.Start || start-bom >= span.End {
			continue
		}
		for _, d := range tree.Diagnostics() {
			if d.Span.Start >= span.Start && d.Span.Start < span.End && d.Code != syntax.CodeLoadMissingCloseParen {
				return nil
			}
		}
		module, ok := load.Module()
		if !ok {
			return nil
		}
		path, ok := syntax.Unquote(module.Text())
		if !ok {
			return nil
		}
		binding, ok := loadSourceBinding(load, syntax.Span{Start: start - bom, End: end + len(quote) - bom})
		if !ok {
			return nil
		}
		lines := doc.lineIndex()
		slot := &loadSymbolSlot{
			module: path,
			prefix: text[from:cursor],
			word:   protocol.Range{Start: lines.position(from), End: lines.position(end)},
			taken:  otherBindings(hir.New(file, "", s.hostFor(doc.URI)), span, binding),
		}
		if binding.Token.Kind() == syntax.KindIdentifier {
			slot.alias = binding.Name
		}
		return slot
	}
	return nil
}

// TokenSpan identifies the local name, which may be an alias. Match
// the source string itself so the edit cannot cover the alias or '='.
func loadSourceBinding(load ast.LoadStatement, quoted syntax.Span) (ast.LoadBinding, bool) {
	for _, binding := range load.Bindings() {
		for child := range binding.Node().Children() {
			if tok, ok := child.Token(); ok && tok.Kind() == syntax.KindString && tok.Span() == quoted {
				return binding, true
			}
		}
	}
	return ast.LoadBinding{}, false
}

// Allow the current name unless another declaration binds it as well.
func otherBindings(model *hir.Model, span syntax.Span, current ast.LoadBinding) map[string]bool {
	taken := map[string]bool{}
	for _, sym := range model.NamesInScope(span) {
		if sym.Kind == hir.SymbolBuiltin {
			continue
		}
		if sym.Name == current.Name {
			defs := model.Definitions(sym)
			if len(defs) == 1 && defs[0].Span == current.TokenSpan() {
				continue
			}
		}
		taken[sym.Name] = true
	}
	return taken
}

func (s *Server) loadSymbolCompletions(snap *definitionSnapshot, start, cursor int) ([]protocol.CompletionItem, error) {
	if snap.workspace == nil {
		return nil, nil
	}
	slot := s.loadSymbolSlotAt(snap.caller, start, cursor)
	if slot == nil || (slot.alias != "" && slot.taken[slot.alias]) {
		return nil, nil
	}
	var items []protocol.CompletionItem
	err := s.withLoadedDocument(snap, slot.module, func(doc *Document, path string) {
		tree, err := doc.parse(path, classify(s.classifier, path).FileKind)
		if err != nil {
			return
		}
		for name, kind := range directExports(tree) {
			if kind == 0 || strings.HasPrefix(name, "_") || !strings.HasPrefix(name, slot.prefix) || (slot.alias == "" && slot.taken[name]) {
				continue
			}
			items = append(items, protocol.CompletionItem{
				Label: name, Kind: kind,
				TextEdit: protocol.Or_InsertReplaceEdit_TextEdit{Value: protocol.TextEdit{Range: slot.word, NewText: name}},
			})
		}
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(items, func(a, b protocol.CompletionItem) int { return cmp.Compare(a.Label, b.Label) })
	return items, nil
}

// An imported or multiply declared name is ambiguous for navigation.
// Keep it in the map with kind zero so a later assignment cannot revive it.
func directExports(tree *build.File) map[string]protocol.CompletionItemKind {
	names := map[string]protocol.CompletionItemKind{}
	for _, stmt := range tree.Stmt {
		if load, ok := stmt.(*build.LoadStmt); ok {
			for _, id := range load.To {
				names[id.Name] = 0
			}
		}
	}
	eachDeclaration(tree, func(name string, kind protocol.SymbolKind, _ build.Expr) {
		if _, seen := names[name]; seen {
			names[name] = 0
			return
		}
		if kind == protocol.SymbolKindFunction {
			names[name] = protocol.CompletionItemKindFunction
		} else {
			names[name] = protocol.CompletionItemKindVariable
		}
	})
	return names
}
