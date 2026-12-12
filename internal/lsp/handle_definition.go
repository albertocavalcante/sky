package lsp

import (
	"context"
	"encoding/json"
	"log"
	"path/filepath"

	"github.com/bazelbuild/buildtools/build"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func (s *Server) handleDefinition(ctx context.Context, params json.RawMessage) (any, error) {
	if ctx.Err() != nil {
		return nil, &ResponseError{Code: CodeRequestCancelled, Message: "definition request cancelled"}
	}
	result, err := s.definition(params)
	if ctx.Err() != nil {
		return nil, &ResponseError{Code: CodeRequestCancelled, Message: "definition request cancelled"}
	}
	return result, err
}

func (s *Server) definition(params json.RawMessage) (any, error) {
	var p protocol.DefinitionParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}

	s.mu.RLock()
	doc, ok := s.documents[p.TextDocument.Uri]
	workspace := s.workspace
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

	log.Printf("definition: %s @ %d:%d -> %q", path, p.Position.Line, p.Position.Character, word)

	file, err := parseDefinitionFile(path, doc.Content)
	if err != nil {
		log.Printf("definition: parse error: %v", err)
		return nil, nil
	}

	binds, uses := lexicalBindings(file, word, "")
	lines := newLineIndex(doc.Content)
	for _, use := range uses {
		start, _ := use.node.Span()
		if start.Line != int(p.Position.Line)+1 {
			continue
		}
		r := definitionRange(lines, use.node)
		if r.Start.Line != p.Position.Line || p.Position.Character < r.Start.Character || p.Position.Character > r.End.Character {
			continue
		}
		for _, scope := range use.scope {
			target := binds[scope][word]
			if target == nil {
				continue
			}
			if load, loaded := target.(*build.LoadStmt); loaded {
				alias, loc, err := s.loadedDefinition(load, word, path, workspace)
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
		break
	}
	return nil, nil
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
func (s *Server) loadedDefinition(load *build.LoadStmt, word, path string, workspace *WorkspaceIndex) (*build.Ident, *protocol.Location, error) {
	for i, id := range load.To {
		if id.Name != word {
			continue
		}
		if workspace == nil || i >= len(load.From) {
			return id, nil, nil
		}
		source := workspace.ResolveLoadPath(load.Module.Value, path)
		if source == "" {
			return id, nil, nil
		}
		// Keep open-buffer lookup within the lexical workspace root.
		rel, err := filepath.Rel(workspace.root, source)
		if err != nil || !filepath.IsLocal(rel) {
			return nil, nil, nil
		}
		name := load.From[i].Name
		doc, unique := s.loadTarget(source)
		if !unique {
			return nil, nil, nil
		}
		var loc *protocol.Location
		if doc == nil {
			loc = workspace.FindDefinitionInFile(name, source)
		} else {
			// An open document shadows even a valid disk declaration when an
			// edit removes it or leaves the target temporarily unparseable.
			loc = openDefinition(doc, source, name)
			id = nil
		}
		current, unique := s.loadTarget(source)
		if !unique || current != doc {
			return nil, nil, &ResponseError{Code: CodeContentModified, Message: "loaded document changed during definition lookup"}
		}
		return id, loc, nil
	}
	return nil, nil, nil
}

func parseDefinitionFile(path, content string) (*build.File, error) {
	// Classify and parse the file
	cls := classifier.NewDefaultClassifier()
	classification, err := cls.Classify(path)
	if err != nil {
		classification.FileKind = filekind.KindStarlark
	}

	return parseStarlarkFile([]byte(content), path, classification.FileKind)
}

func openDefinition(doc *Document, path, name string) *protocol.Location {
	tree, err := parseDefinitionFile(path, doc.Content)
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
	return &protocol.Location{Uri: doc.URI, Range: definitionRange(newLineIndex(doc.Content), match)}
}

// loadTarget matches decoded paths while preserving the client's URI in replies.
// Two open buffers for the same path leave no unique navigation target.
func (s *Server) loadTarget(path string) (*Document, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	path = filepath.Clean(path)
	var target *Document
	for uri, doc := range s.documents {
		if filepath.Clean(uriToPath(uri)) == path {
			if target != nil {
				return nil, false
			}
			target = doc
		}
	}
	return target, true
}
