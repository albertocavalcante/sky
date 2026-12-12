package lsp

import (
	"context"
	"encoding/json"
	"log"

	"github.com/bazelbuild/buildtools/build"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func (s *Server) handleDefinition(ctx context.Context, params json.RawMessage) (any, error) {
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

	// Classify and parse the file
	cls := classifier.NewDefaultClassifier()
	classification, err := cls.Classify(path)
	if err != nil {
		classification.FileKind = filekind.KindStarlark
	}

	file, err := parseStarlarkFile([]byte(doc.Content), path, classification.FileKind)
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
		r := definitionRange(doc.Content, lines, use.node)
		if r.Start.Line != p.Position.Line || p.Position.Character < r.Start.Character || p.Position.Character > r.End.Character {
			continue
		}
		for _, scope := range use.scope {
			target := binds[scope][word]
			if target == nil {
				continue
			}
			if load, loaded := target.(*build.LoadStmt); loaded {
				alias, loc := loadedDefinition(load, word, path, workspace)
				if loc != nil {
					return []protocol.Location{*loc}, nil
				}
				if alias == nil {
					return nil, nil
				}
				target = alias
			}
			return []protocol.Location{{Uri: p.TextDocument.Uri, Range: definitionRange(doc.Content, lines, target)}}, nil
		}
		break
	}
	return nil, nil
}

func definitionRange(content string, lines *lineIndex, node build.Expr) protocol.Range {
	start, end := node.Span()
	if def, ok := node.(*build.DefStmt); ok {
		start, end = defNamePosition(content, def)
	}
	pos := func(p build.Position) protocol.Position {
		return protocol.Position{Line: uint32(p.Line - 1), Character: uint32(lines.utf16Col(p.Line-1, p.LineRune-1))}
	}
	return protocol.Range{Start: pos(start), End: pos(end)}
}

// loadedDefinition uses the current request's syntax tree even when a
// subsequent edit has already changed the server's open document.
func loadedDefinition(load *build.LoadStmt, word, path string, workspace *WorkspaceIndex) (*build.Ident, *protocol.Location) {
	for i, id := range load.To {
		if id.Name != word {
			continue
		}
		if workspace == nil || i >= len(load.From) {
			return id, nil
		}
		source := workspace.ResolveLoadPath(load.Module.Value, path)
		if source == "" {
			return id, nil
		}
		return id, workspace.FindDefinitionInFile(load.From[i].Name, source)
	}
	return nil, nil
}
