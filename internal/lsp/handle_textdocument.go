package lsp

import (
	"context"
	"encoding/json"

	"github.com/albertocavalcante/sky/internal/protocol"
)

// --- Text document sync ---

func (s *Server) handleDidOpen(ctx context.Context, params json.RawMessage) (any, error) {
	// An absent version must remain distinct from an explicit version zero.
	var p struct {
		TextDocument struct {
			protocol.OptionalVersionedTextDocumentIdentifier
			LanguageID protocol.LanguageKind `json:"languageId"`
			Text       string                `json:"text"`
		} `json:"textDocument"`
	}
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}

	s.mu.Lock()
	doc := editorDocument(p.TextDocument.OptionalVersionedTextDocumentIdentifier, p.TextDocument.Text, s.documents[p.TextDocument.Uri])
	s.documents[p.TextDocument.Uri] = doc
	s.addOpenURILocked(p.TextDocument.Uri)
	s.invalidateWorkspaceLocked(p.TextDocument.Uri)
	s.scheduleDiagnosticsLocked(ctx, doc)
	others := s.otherOpenDocumentsLocked(p.TextDocument.Uri)
	s.mu.Unlock()
	s.rescheduleWorkspaceDiagnostics(ctx, others, s.recheckLocked)

	s.logger.Printf("didOpen: %s", p.TextDocument.Uri)

	return nil, nil
}

// contentChange is a single textDocument/didChange content change. It is
// decoded locally (rather than via the generated protocol union) so that a
// missing "range" (full-document replacement) can be told apart from an
// explicit zero range. It is deliberately lenient: an explicit "range":null is
// treated as a whole-document replacement, whereas the generated
// protocol.TextDocumentContentChangeEvent rejects it (the spec does not allow
// null there). No server params currently decode through that strict union.
type contentChange struct {
	Range *protocol.Range `json:"range"`
	Text  string          `json:"text"`
}

type didChangeParams struct {
	TextDocument   protocol.OptionalVersionedTextDocumentIdentifier `json:"textDocument"`
	ContentChanges []contentChange                                  `json:"contentChanges"`
}

func editorDocument(id protocol.OptionalVersionedTextDocumentIdentifier, text string, previous *Document) *Document {
	doc := &Document{URI: id.Uri, Content: text, unreliableVersion: id.Version == nil}
	if id.Version != nil {
		doc.Version = *id.Version
	}
	if previous != nil && (previous.unreliableVersion || doc.Version <= previous.Version) {
		doc.unreliableVersion = true
	}
	return doc
}

// applyContentChange applies one change to content. A change without a range
// replaces the whole document; otherwise the range (UTF-16 positions) is
// replaced with the change text.
func applyContentChange(content string, c contentChange) string {
	if c.Range == nil {
		return c.Text
	}
	start := positionToOffset(content, int(c.Range.Start.Line), int(c.Range.Start.Character))
	end := positionToOffset(content, int(c.Range.End.Line), int(c.Range.End.Character))
	if end < start {
		start, end = end, start
	}
	return content[:start] + c.Text + content[end:]
}

func (s *Server) handleDidChange(ctx context.Context, params json.RawMessage) (any, error) {
	var p didChangeParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}

	uri := p.TextDocument.Uri
	var content string

	var others []*Document
	s.mu.Lock()
	if doc, ok := s.documents[uri]; ok {
		content = doc.Content
		for _, c := range p.ContentChanges {
			content = applyContentChange(content, c)
		}
		// Documents are immutable snapshots: readers may hold the old
		// pointer outside the lock, so publish a fresh value.
		updated := editorDocument(p.TextDocument, content, doc)
		s.documents[uri] = updated
		s.scheduleDiagnosticsLocked(ctx, updated)
		if !onlyExistenceMatters(uriToPath(uri)) {
			s.invalidateWorkspaceLocked(uri)
			others = s.otherOpenDocumentsLocked(uri)
		}
	}
	s.mu.Unlock()
	s.rescheduleWorkspaceDiagnostics(ctx, others, s.recheckLocked)

	if p.TextDocument.Version != nil {
		s.logger.Printf("didChange: %s v%d", uri, *p.TextDocument.Version)
	}

	return nil, nil
}

func (s *Server) handleDidClose(ctx context.Context, params json.RawMessage) (any, error) {
	var p protocol.DidCloseTextDocumentParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}

	s.mu.Lock()
	delete(s.documents, p.TextDocument.Uri)
	delete(s.fileResults, p.TextDocument.Uri)
	s.removeOpenURILocked(p.TextDocument.Uri)
	s.invalidateWorkspaceLocked(p.TextDocument.Uri)
	if job := s.diagnosticJobs[p.TextDocument.Uri]; job != nil {
		job.cancel()
		delete(s.diagnosticJobs, p.TextDocument.Uri)
	}
	// Enqueue the clear while holding the same lock used for publication, so
	// an older result cannot appear after this notification.
	if conn := s.getConn(); conn != nil {
		if err := conn.Notify(ctx, "textDocument/publishDiagnostics", protocol.PublishDiagnosticsParams{Uri: p.TextDocument.Uri, Diagnostics: []protocol.Diagnostic{}}); err != nil {
			s.logger.Printf("failed to clear diagnostics: %v", err)
		}
	}
	others := s.otherOpenDocumentsLocked(p.TextDocument.Uri)
	s.mu.Unlock()
	s.rescheduleWorkspaceDiagnostics(ctx, others, s.recheckLocked)
	s.logger.Printf("didClose: %s", p.TextDocument.Uri)

	return nil, nil
}

func (s *Server) handleDidSave(ctx context.Context, params json.RawMessage) (any, error) {
	// The generated string field cannot distinguish an empty save from
	// omitted content. Only the latter should use the current buffer.
	var p struct {
		TextDocument protocol.TextDocumentIdentifier `json:"textDocument"`
		Text         *string                         `json:"text"`
	}
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}

	s.logger.Printf("didSave: %s", p.TextDocument.Uri)

	// The saved bytes can differ from an open editor snapshot. Index the
	// saved bytes, but diagnose only the current version of an open document.
	var content string
	var known bool
	var others []*Document
	s.mu.Lock()
	doc := s.documents[p.TextDocument.Uri]
	if p.Text != nil {
		content = *p.Text
		known = true
	} else if doc != nil {
		content = doc.Content
		known = true
	}
	s.invalidateWorkspaceLocked(p.TextDocument.Uri)
	if isLintConfigURI(p.TextDocument.Uri) {
		s.configChangedLocked(ctx)
	} else {
		if doc != nil {
			s.scheduleDiagnosticsLocked(ctx, doc)
		}
		others = s.otherOpenDocumentsLocked(p.TextDocument.Uri)
	}
	s.mu.Unlock()
	if known {
		s.indexSavedDocument(p.TextDocument.Uri, content)
	}
	s.rescheduleWorkspaceDiagnostics(ctx, others, s.scheduleDiagnosticsLocked) // lint rules read files on disk

	return nil, nil
}
