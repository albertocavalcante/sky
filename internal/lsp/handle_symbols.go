package lsp

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/query/index"
	"github.com/bazel-contrib/buildtools/v10/build"
)

func (s *Server) handleDocumentSymbol(ctx context.Context, params json.RawMessage) (any, error) {
	var p protocol.DocumentSymbolParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}

	s.mu.RLock()
	doc, ok := s.documents[p.TextDocument.Uri]
	s.mu.RUnlock()

	if !ok {
		return []protocol.DocumentSymbol{}, nil
	}

	path := uriToPath(p.TextDocument.Uri)
	s.logger.Printf("documentSymbol: %s", path)

	classification := classify(s.classifier, path)

	// Parse the document
	file, err := doc.parse(path, classification.FileKind)
	if err != nil {
		s.logger.Printf("documentSymbol parse error: %v", err)
		return []protocol.DocumentSymbol{}, nil
	}

	// Keep the index's parameter display while deriving positions from the AST.
	indexed := index.ExtractFile(file, path, classification.FileKind)
	lines := doc.lineIndex()
	fullRange := func(expr build.Expr) protocol.Range {
		start, end := expr.Span()
		pos := func(p build.Position) protocol.Position {
			return protocol.Position{Line: uint32(p.Line - 1), Character: uint32(lines.utf16Col(p.Line-1, p.LineRune-1))}
		}
		return protocol.Range{Start: pos(start), End: pos(end)}
	}
	var symbols []protocol.DocumentSymbol
	defIndex := 0
	for _, stmt := range file.Stmt {
		def, ok := stmt.(*build.DefStmt)
		if !ok {
			continue
		}
		indexedDef := indexed.Defs[defIndex]
		defIndex++
		symbols = append(symbols, protocol.DocumentSymbol{
			Name: def.Name, Kind: protocol.SymbolKindFunction,
			Detail: "def " + def.Name + "(" + strings.Join(indexedDef.Params, ", ") + ")",
			Range:  fullRange(def), SelectionRange: definitionRange(lines, def),
		})
	}
	for _, stmt := range file.Stmt {
		assign, ok := stmt.(*build.AssignExpr)
		if !ok {
			continue
		}
		for _, id := range index.AssignmentIdentifiers(assign.LHS) {
			symbols = append(symbols, protocol.DocumentSymbol{Name: id.Name, Kind: protocol.SymbolKindVariable, Range: fullRange(assign), SelectionRange: definitionRange(lines, id)})
		}
	}

	return symbols, nil
}
