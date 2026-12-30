package lsp

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

// handleCodeAction returns code actions (quick fixes) for diagnostics in the given range.
func (s *Server) handleCodeAction(ctx context.Context, params json.RawMessage) (any, error) {
	return s.codeAction(ctx, params, nil)
}

func (s *Server) codeAction(ctx context.Context, params json.RawMessage, snap *Document) (any, error) {
	var p protocol.CodeActionParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}

	// This handler only provides quick fixes. An empty kind denotes all kinds.
	if len(p.Context.Only) > 0 && !slices.Contains(p.Context.Only, protocol.CodeActionKindQuickFix) &&
		!slices.Contains(p.Context.Only, protocol.CodeActionKindEmpty) {
		return []protocol.CodeAction{}, nil
	}

	doc := s.documentFor(p.TextDocument.Uri, snap)
	if doc == nil {
		return []protocol.CodeAction{}, nil
	}

	path := uriToPath(p.TextDocument.Uri)
	s.logger.Printf("codeAction: %s range=%v", path, p.Range)

	// Reuse the last diagnostic findings for this exact document snapshot and
	// live configuration when available; otherwise run the linter directly on
	// the in-memory buffer so replacement offsets match the document.
	cancelled := &ResponseError{
		Code:    CodeRequestCancelled,
		Message: "code action request cancelled",
	}
	if ctx.Err() != nil {
		return nil, cancelled
	}
	config := s.checkConfigFor(ctx, path)
	if ctx.Err() != nil {
		return nil, cancelled
	}
	s.mu.RLock()
	result := s.fileResults[p.TextDocument.Uri]
	s.mu.RUnlock()

	var findings []linter.Finding
	if result != nil && result.doc == doc && result.config == config {
		findings = result.findings
	} else {
		var err error
		findings, err = s.lintBufferWithDriver(ctx, config.linter, path, doc.Content)
		if ctx.Err() != nil {
			return nil, cancelled
		}
		if err != nil {
			s.logger.Printf("codeAction: linter error: %v", err)
			return []protocol.CodeAction{}, nil
		}
	}

	// Convert findings to code actions
	// The linter saw a rewritten copy of a tab-indented buffer (see
	// tabindent.go). Replacement text derived from it would re-indent the
	// original with spaces and break it, so only replacements that touch no
	// indentation and add no line break are offered there.
	if analyzeIndentation([]byte(doc.Content)).HasTabs {
		lines := indentLines([]byte(doc.Content))
		kept := findings[:0:0]
		for _, f := range findings {
			if f.Replacement == nil || replacementSafeOnTabIndented(lines, f.Replacement.Start, f.Replacement.End, f.Replacement.Content) {
				kept = append(kept, f)
			}
		}
		findings = kept
	}
	actions, err := findingsToCodeActions(ctx, string(p.TextDocument.Uri), findings, doc.lineIndex())
	if err != nil {
		return nil, cancelled
	}

	// Filter by requested range
	actions = filterCodeActionsByRange(actions, p.Range)

	s.logger.Printf("codeAction: returning %d actions", len(actions))
	return actions, nil
}

// findingsToCodeActions converts linter findings with replacements to LSP code
// actions. It fails only if ctx is cancelled.
func findingsToCodeActions(ctx context.Context, uri string, findings []linter.Finding, lines *lineIndex) ([]protocol.CodeAction, error) {
	var actions []protocol.CodeAction

	for _, f := range findings {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		// Skip findings without replacements (not fixable)
		if f.Replacement == nil {
			continue
		}

		// Create the text edit
		edit := protocol.TextEdit{
			Range: protocol.Range{
				Start: lines.position(f.Replacement.Start),
				End:   lines.position(f.Replacement.End),
			},
			NewText: f.Replacement.Content,
		}

		// Create the diagnostic that this action fixes
		diag := lintFindingToDiagnosticIn(lines, f)

		// Create the code action
		action := protocol.CodeAction{
			Title: "Fix: " + f.Rule,
			Kind:  protocol.CodeActionKindQuickFix,
			Diagnostics: []protocol.Diagnostic{
				diag,
			},
			Edit: protocol.WorkspaceEdit{
				Changes: map[string][]protocol.TextEdit{
					string(uri): {edit},
				},
			},
		}

		actions = append(actions, action)
	}

	return actions, nil
}

// filterCodeActionsByRange filters code actions to only include those
// whose diagnostic range intersects with the requested range.
func filterCodeActionsByRange(actions []protocol.CodeAction, rng protocol.Range) []protocol.CodeAction {
	var filtered []protocol.CodeAction

	for _, action := range actions {
		// Check if any of the action's diagnostics intersect with the range
		for _, diag := range action.Diagnostics {
			if rangesIntersect(diag.Range, rng) {
				filtered = append(filtered, action)
				break
			}
		}
	}

	return filtered
}

// rangesIntersect includes both boundaries so a cursor at either end of a
// diagnostic can request its fix.
func rangesIntersect(a, b protocol.Range) bool {
	// Range a is completely before range b
	if a.End.Line < b.Start.Line ||
		(a.End.Line == b.Start.Line && a.End.Character < b.Start.Character) {
		return false
	}

	// Range a is completely after range b
	if a.Start.Line > b.End.Line ||
		(a.Start.Line == b.End.Line && a.Start.Character > b.End.Character) {
		return false
	}

	return true
}
