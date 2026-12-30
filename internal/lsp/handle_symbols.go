package lsp

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/albertocavalcante/starlark-cst-go/ast"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
	hir "github.com/albertocavalcante/starlark-hir-go"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/hirhost"
	"github.com/albertocavalcante/sky/internal/starlark/query/index"
	"github.com/bazel-contrib/buildtools/v10/build"
)

// An outline depends on the open buffer and host selection, but never
// needs a copy of the entire workspace index.
type outlineSnapshot struct {
	uri       string
	doc       *Document
	workspace *WorkspaceIndex
	config    uint64
}

func (s *Server) handleDocumentSymbol(ctx context.Context, params json.RawMessage) (any, error) {
	return s.documentSymbol(ctx, params, nil)
}

func (s *Server) documentSymbol(ctx context.Context, params json.RawMessage, snap *outlineSnapshot) (any, error) {
	var p protocol.DocumentSymbolParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}

	var doc *Document
	var workspace *WorkspaceIndex
	if snap != nil {
		doc, workspace = snap.doc, snap.workspace
	} else {
		s.mu.RLock()
		doc = s.documents[p.TextDocument.Uri]
		workspace = s.workspace
		s.mu.RUnlock()
	}

	if doc == nil {
		return []protocol.DocumentSymbol{}, nil
	}

	path := uriToPath(p.TextDocument.Uri)
	s.logger.Printf("documentSymbol: %s", path)

	classification := classify(s.classifier, path)

	// Buildtools treats the BOM as part of the first identifier.
	src, bom := strings.CutPrefix(doc.Content, "\ufeff")
	if bom {
		doc = &Document{URI: doc.URI, Content: src}
	}
	// EOF cancels the connection context while accepted requests drain.
	// Only an explicit client cancellation should discard this outline.
	if context.Cause(ctx) == errClientCancelled {
		return nil, &ResponseError{Code: CodeRequestCancelled, Message: errClientCancelled.Error()}
	}
	file, err := doc.parse(path, classification.FileKind)
	symbols := []protocol.DocumentSymbol{}
	if err != nil {
		s.logger.Printf("documentSymbol parse error: %v", err)
	} else {
		symbols = outlineBindings(doc, file, path, classification.FileKind)
	}
	lines := doc.lineIndex()
	for _, target := range s.outlineTargets(doc, path, classification, workspace, err == nil) {
		symbols = append(symbols, protocol.DocumentSymbol{
			Name: target.name, Kind: protocol.SymbolKindObject, Detail: target.rule,
			Range:          protocol.Range{Start: lines.position(target.call.Start), End: lines.position(target.call.End)},
			SelectionRange: protocol.Range{Start: lines.position(target.selection.Start), End: lines.position(target.selection.End)},
		})
	}
	if context.Cause(ctx) == errClientCancelled {
		return nil, &ResponseError{Code: CodeRequestCancelled, Message: errClientCancelled.Error()}
	}
	slices.SortStableFunc(symbols, func(a, b protocol.DocumentSymbol) int {
		x, y := a.Range.Start, b.Range.Start
		return cmp.Or(cmp.Compare(x.Line, y.Line), cmp.Compare(x.Character, y.Character))
	})
	if bom {
		for i := range symbols {
			addOutlineBOM(&symbols[i].Range)
			addOutlineBOM(&symbols[i].SelectionRange)
		}
	}
	return symbols, nil
}

func outlineBindings(doc *Document, file *build.File, path string, kind filekind.Kind) []protocol.DocumentSymbol {
	symbols := []protocol.DocumentSymbol{}
	// Keep the index's parameter display while deriving positions from the AST.
	indexed := index.ExtractFile(file, path, kind)
	lines := doc.lineIndex()
	fullRange := func(expr build.Expr) protocol.Range {
		start, end := expr.Span()
		pos := func(p build.Position) protocol.Position {
			return protocol.Position{Line: uint32(p.Line - 1), Character: uint32(lines.utf16Col(p.Line-1, p.LineRune-1))}
		}
		return protocol.Range{Start: pos(start), End: pos(end)}
	}

	defIndex := 0
	for _, stmt := range file.Stmt {
		switch node := stmt.(type) {
		case *build.DefStmt:
			indexedDef := indexed.Defs[defIndex]
			defIndex++
			symbols = append(symbols, protocol.DocumentSymbol{
				Name: node.Name, Kind: protocol.SymbolKindFunction,
				Detail: "def " + node.Name + "(" + strings.Join(indexedDef.Params, ", ") + ")",
				Range:  fullRange(node), SelectionRange: definitionRange(lines, node),
			})
		case *build.AssignExpr:
			for _, id := range index.AssignmentIdentifiers(node.LHS) {
				symbols = append(symbols, protocol.DocumentSymbol{
					Name: id.Name, Kind: protocol.SymbolKindVariable,
					Range: fullRange(node), SelectionRange: definitionRange(lines, id),
				})
			}
		}
	}
	return symbols
}

func addOutlineBOM(r *protocol.Range) {
	if r.Start.Line == 0 {
		r.Start.Character++
	}
	if r.End.Line == 0 {
		r.End.Character++
	}
}

// A declaration keeps source offsets until the editor converts them to UTF-16.
type targetDeclaration struct {
	name, rule      string
	call, selection syntax.Span
}

func (s *Server) outlineTargets(doc *Document, path string, class classifier.Classification, workspace *WorkspaceIndex, parsed bool) []targetDeclaration {
	if class.Unsure || class.Ownership == "uncertain" || !strings.HasPrefix(doc.URI, "file://") {
		return nil
	}
	provider, ok := s.providerFor(doc.URI).(builtins.TargetRuleProvider)
	if !ok {
		return nil
	}
	root := ""
	if workspace != nil {
		if roots := workspace.containing(path); len(roots) > 0 {
			root = roots[0]
		}
	}
	env, key := provider.TargetRules(class.Dialect, class.FileKind, root, path)
	if len(env.Names) == 0 || key == "" {
		return nil
	}
	// Buildtools cannot parse Buck2 f-strings, including in unrelated arguments.
	if !parsed && !env.FStrings {
		return nil
	}
	host := hirhost.Of(env)
	// Only the provider's rules should resolve as builtins in this query.
	host.Names = env.Names
	return targetDeclarations(doc.syntaxTree(), host, key)
}

// Resolve each call at its own position. A later assignment hides an earlier
// builtin in some hosts, while others bind top-level names in source order.
func targetDeclarations(parsed documentSyntax, host hir.Host, key string) []targetDeclaration {
	if !parsed.ok || len(parsed.tree.Diagnostics()) != 0 {
		return nil
	}
	var model *hir.Model
	var targets []targetDeclaration
	for _, stmt := range parsed.file.Statements() {
		expr, ok := stmt.Expression()
		if !ok {
			continue
		}
		call, ok := expr.AsCall()
		if !ok {
			continue
		}
		callee, ok := call.Callee()
		if !ok || callee.Kind() != syntax.KindIdentifierExpr {
			continue
		}
		name, selection := targetLiteral(call, key)
		if name == "" {
			continue
		}
		if model == nil {
			model = hir.New(parsed.file, "", host)
		}
		sym, ok := model.SymbolAt(callee.Node().Span())
		if ok && sym.Kind == hir.SymbolBuiltin {
			targets = append(targets, targetDeclaration{name: name, rule: sym.Name, call: call.Node().Span(), selection: selection})
		}
	}
	return targets
}

// Reject argument expansions and duplicate names. The selection covers the
// quoted token, even when escape sequences change its decoded length.
func targetLiteral(call ast.CallExpression, key string) (string, syntax.Span) {
	var name string
	var span syntax.Span
	for _, arg := range call.ArgumentNodes() {
		id, ok := arg.Name()
		if !ok {
			return "", syntax.Span{}
		}
		if id.Text() != key {
			continue
		}
		value, ok := arg.Value()
		if !ok || name != "" || value.Kind() != syntax.KindLiteralExpr {
			return "", syntax.Span{}
		}
		token, ok := value.Node().FirstToken()
		if !ok || token.Kind() != syntax.KindString || token.Span() != value.Node().Span() {
			return "", syntax.Span{}
		}
		name, ok = syntax.Unquote(token.Text())
		if !ok || strings.TrimSpace(name) == "" || strings.ContainsAny(name, "\x00\r\n") {
			return "", syntax.Span{}
		}
		span = token.Span()
	}
	return name, span
}
