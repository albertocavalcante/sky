package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

func (s *Server) handleFormatting(ctx context.Context, params json.RawMessage) (any, error) {
	var p protocol.DocumentFormattingParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}

	s.mu.RLock()
	doc, ok := s.documents[p.TextDocument.Uri]
	s.mu.RUnlock()

	if !ok {
		return nil, nil
	}

	// Detect the file kind from the document name and the dialects of the
	// project, like skyfmt, so the result is byte-identical to `skyfmt FILE`.
	path := documentName(p.TextDocument.Uri)
	s.logger.Printf("formatting: %s", path)

	kind, err := s.formatKind(p.TextDocument.Uri)
	if err != nil {
		// The user has been told with the diagnostics.
		s.logger.Printf("not formatting: %v", err)
		return []protocol.TextEdit{}, nil
	}
	result := formatter.FormatSource(formatter.Default, []byte(doc.Content), path, kind)
	if err := result.Err; err != nil {
		s.logger.Printf("formatting error: %v", err)
		if errors.Is(err, formatter.ErrInvalidFormattedOutput) {
			return nil, err
		}
		// A syntax error, or tab indentation the formatter does not accept,
		// is already published as a diagnostic: return no edits instead of
		// interrupting the editor with an error on every save.
		return []protocol.TextEdit{}, nil
	}

	// If no changes, return empty edits
	s.showFormatNote(ctx, p.TextDocument.Uri, result)
	formattedStr := string(result.Formatted)
	if formattedStr == doc.Content {
		return []protocol.TextEdit{}, nil
	}

	// Return a single edit that replaces the entire document
	endLine, endChar := offsetToPosition(doc.Content, len(doc.Content))

	return []protocol.TextEdit{
		{
			Range: protocol.Range{
				Start: protocol.Position{Line: 0, Character: 0},
				End:   protocol.Position{Line: endLine, Character: endChar},
			},
			NewText: formattedStr,
		},
	}, nil
}

// showFormatNote tells the user once per file that it is not fully formatted.
func (s *Server) showFormatNote(ctx context.Context, uri string, result *formatter.Result) {
	if result.Note == "" {
		return
	}
	s.mu.Lock()
	shown := s.formatNotes[uri]
	if s.formatNotes == nil {
		s.formatNotes = make(map[string]bool)
	}
	s.formatNotes[uri] = true
	s.mu.Unlock()
	if conn := s.getConn(); conn != nil && !shown {
		const info = 3 // LSP MessageType
		params := map[string]any{"type": info, "message": filepath.Base(result.Path) + ": " + result.Note}
		if err := conn.Notify(ctx, "window/showMessage", params); err != nil {
			s.logger.Printf("failed to show a note: %v", err)
		}
	}
}

// documentName returns the name used to classify a document. A file URI
// yields its file path; any other URI (untitled:..., vscode-vfs://...,
// https://...) yields its path without scheme, host, query or fragment. An
// untitled buffer has no recognisable name and classifies as plain Starlark.
func documentName(uri string) string {
	if strings.HasPrefix(uri, "file://") {
		return uriToPath(uri)
	}
	u, err := url.Parse(uri)
	if err != nil || u.Scheme == "" {
		return uri
	}
	if u.Path != "" {
		return u.Path
	}
	return u.Opaque
}
