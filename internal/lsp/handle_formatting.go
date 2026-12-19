package lsp

import (
	"context"
	"encoding/json"
	"log"
	"net/url"
	"strconv"
	"strings"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

func (s *Server) handleFormatting(ctx context.Context, params json.RawMessage) (any, error) {
	var p protocol.DocumentFormattingParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}

	s.mu.RLock()
	doc, ok := s.documents[p.TextDocument.Uri]
	s.mu.RUnlock()

	if !ok {
		return nil, nil
	}

	// Detect the file kind from the document name with the classifier skyfmt
	// uses, so a BUILD file is formatted as a BUILD file and the result is
	// byte-identical to `skyfmt FILE`.
	path := documentName(p.TextDocument.Uri)
	log.Printf("formatting: %s", path)

	formatted, err := formatter.Format([]byte(doc.Content), path, formatter.DetectKind(path))
	if err != nil {
		log.Printf("formatting error: %v", err)
		if msg := indentationFormattingError(doc.Content, path); msg != "" {
			return nil, &ResponseError{Code: CodeRequestFailed, Message: msg}
		}
		// A syntax error is already published as a diagnostic: return no
		// edits instead of interrupting the editor with an error.
		return []protocol.TextEdit{}, nil
	}

	// If no changes, return empty edits
	formattedStr := string(formatted)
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

// indentationFormattingError explains a formatting failure caused by tab
// indentation, or returns "" when indentation is not the cause. The
// formatter, like skyfmt, uses the buildtools parser, which does not accept
// tabs as indentation; the file is valid Starlark, so the editor is told why
// nothing was formatted instead of receiving silent empty edits.
func indentationFormattingError(content, path string) string {
	ind := analyzeIndentation([]byte(content))
	switch {
	case ind.Unsupported:
		return "cannot format: the file mixes tab and space indentation (line " + strconv.Itoa(ind.Line+1) +
			"); the formatter needs consistent indentation, use spaces"
	case ind.HasTabs:
		if _, err := parseStarlarkFile([]byte(content), path, formatter.DetectKind(path)); err == nil {
			return "cannot format: the formatter does not accept tab indentation (skyfmt rejects it too); " +
				"indent with spaces to format this file"
		}
	}
	return ""
}
