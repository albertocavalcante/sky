package lsp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/bazelbuild/buildtools/build"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
)

func (s *Server) handleDefinition(ctx context.Context, params json.RawMessage, snap *definitionSnapshot) (any, error) {
	if ctx.Err() != nil {
		return nil, &ResponseError{Code: CodeRequestCancelled, Message: "definition request cancelled"}
	}
	result, err := s.definition(params, snap)
	if ctx.Err() != nil {
		return nil, &ResponseError{Code: CodeRequestCancelled, Message: "definition request cancelled"}
	}
	return result, err
}

func (s *Server) definition(params json.RawMessage, snap *definitionSnapshot) (any, error) {
	var p protocol.DefinitionParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}

	if snap == nil {
		// Direct callers may bypass the transport's PrepareRequest.
		snap = s.captureDefinition(p.TextDocument.Uri)
	}
	doc := snap.caller
	if doc == nil {
		return nil, nil
	}

	path := uriToPath(p.TextDocument.Uri)

	// Find the word at the cursor position
	word := getWordAtPosition(doc.Content, int(p.Position.Line), int(p.Position.Character))
	if word == "" {
		return nil, nil
	}

	s.logger.Printf("definition: %s @ %d:%d -> %q", path, p.Position.Line, p.Position.Character, word)

	file, err := doc.parse(path, classify(s.classifier, path).FileKind)
	if err != nil {
		s.logger.Printf("definition: parse error: %v", err)
		return nil, nil
	}

	lines := doc.lineIndex()
	target, _, _ := bindingAt(file, lines, word, p.Position)
	if target == nil {
		return nil, nil
	}
	if load, loaded := target.(*build.LoadStmt); loaded {
		alias, loc, err := s.loadedDefinition(load, word, path, snap)
		if err != nil {
			return nil, err
		}
		if loc != nil {
			return []protocol.Location{*loc}, nil
		}
		if alias == nil {
			return nil, nil
		}
		target = alias
	}
	return []protocol.Location{{Uri: p.TextDocument.Uri, Range: definitionRange(lines, target)}}, nil
}

// bindingAt returns the range of the identifier at pos even if it has no
// binding. A nil occurrence means the cursor is outside lexical lookup.
func bindingAt(file *build.File, lines *lineIndex, word string, pos protocol.Position) (target build.Expr, local bool, occurrence *protocol.Range) {
	binds, uses := lexicalBindings(file, word, "")
	for _, use := range uses {
		start, end := use.node.Span()
		// A continued def can put the name on a later line than the keyword.
		if line := int(pos.Line) + 1; line < start.Line || line > end.Line {
			continue
		}
		r := definitionRange(lines, use.node)
		if r.Start.Line != pos.Line || pos.Character < r.Start.Character || pos.Character > r.End.Character {
			continue
		}
		for _, scope := range use.scope {
			target := binds[scope][word]
			if target == nil {
				continue
			}
			return target, scope != file, &r
		}
		return nil, false, &r
	}
	return nil, false, nil
}

func definitionRange(lines *lineIndex, node build.Expr) protocol.Range {
	start, end := node.Span()
	if def, ok := node.(*build.DefStmt); ok {
		start, end = defNamePosition(lines, def)
	}
	pos := func(p build.Position) protocol.Position {
		return protocol.Position{Line: uint32(p.Line - 1), Character: uint32(lines.utf16Col(p.Line-1, p.LineRune-1))}
	}
	return protocol.Range{Start: pos(start), End: pos(end)}
}

// loadedDefinition uses the current request's syntax tree even when a
// subsequent edit has already changed the server's open document.
func (s *Server) loadedDefinition(load *build.LoadStmt, word, path string, snap *definitionSnapshot) (*build.Ident, *protocol.Location, error) {
	workspace := snap.workspace
	for i, id := range load.To {
		if id.Name != word {
			continue
		}
		if workspace == nil || i >= len(load.From) {
			return id, nil, nil
		}
		source := resolveLoadPath(load.Module.Value, path, workspace.root, s.repositoryMarkers(path)...)
		if source == "" {
			module := load.Module.Value
			if strings.HasPrefix(module, "@") && !strings.HasPrefix(module, "@//") && !strings.HasPrefix(module, "@@//") {
				return id, nil, nil
			}
			return nil, nil, nil
		}
		// Keep open-buffer lookup within the lexical workspace root.
		rel, err := filepath.Rel(workspace.root, source)
		if err != nil || !filepath.IsLocal(rel) {
			return nil, nil, nil
		}
		name := load.From[i].Name
		doc, unique := loadTarget(snap.documents, source)
		var loc *protocol.Location
		switch {
		case !unique:
			// Multiple buffers for one path leave no reliable target.
			id = nil
		case doc == nil:
			loc = workspace.FindDefinitionInFile(name, source)
		default:
			// An open document shadows the disk, even if unparseable.
			loc = s.openDefinition(doc, source, name)
			id = nil
		}
		if s.targetChanged(source, snap, doc, unique) {
			return nil, nil, &ResponseError{Code: CodeContentModified, Message: "loaded document changed during definition lookup"}
		}
		return id, loc, nil
	}
	return nil, nil, nil
}

func parseDefinitionFile(cls classifier.Classifier, path, content string) (*build.File, error) {
	return parseStarlarkFile([]byte(content), path, classify(cls, path).FileKind)
}

func (s *Server) openDefinition(doc *Document, path, name string) *protocol.Location {
	tree, err := doc.parse(path, classify(s.classifier, path).FileKind)
	if err != nil {
		return nil
	}
	var match build.Expr
	ambiguous := false
	eachDeclaration(tree, func(candidate string, _ protocol.SymbolKind, node build.Expr) {
		if candidate == name {
			ambiguous = match != nil
			match = node
		}
	})
	if match == nil || ambiguous {
		return nil
	}
	return &protocol.Location{Uri: doc.URI, Range: definitionRange(doc.lineIndex(), match)}
}

// loadTarget compares decoded paths while preserving the client's URI.
func loadTarget(documents map[string]*Document, path string) (*Document, bool) {
	var target *Document
	for uri, doc := range documents {
		if filepath.Clean(uriToPath(uri)) == path {
			if target != nil {
				return nil, false
			}
			target = doc
		}
	}
	return target, true
}

// Check only this import. An unrelated edit cannot invalidate the answer.
// A save followed by close leaves no open document but advances the index.
func (s *Server) targetChanged(path string, snap *definitionSnapshot, doc *Document, unique bool) bool {
	s.mu.RLock()
	current, ok := loadTarget(s.documents, path)
	workspace := s.workspace
	s.mu.RUnlock()
	if ok != unique || current != doc || workspace != snap.workspace {
		return true
	}
	if doc != nil || !unique {
		return false
	}
	return snap.workspace.changedSince(path, snap.index)
}
