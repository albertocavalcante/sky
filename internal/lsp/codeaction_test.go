package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

// TestCodeAction_NoFixes tests that no code actions are returned when there are no fixable issues.
func TestCodeAction_NoFixes(t *testing.T) {
	server := NewServer(nil)
	initializeServer(t, server)

	// Open a document with no lint issues
	content := `def hello(name):
    """Greet someone."""
    return "Hello, " + name
`
	openDocument(t, server, "file:///test.star", content)

	// Request code actions
	result := requestCodeActions(t, server, "file:///test.star", protocol.Range{
		Start: protocol.Position{Line: 0, Character: 0},
		End:   protocol.Position{Line: 2, Character: 0},
	})

	// Should return empty list (no fixable issues)
	if len(result) != 0 {
		t.Errorf("expected 0 code actions, got %d", len(result))
	}
}

// TestCodeAction_SingleFix tests that a code action is returned for a single fixable issue.
func TestCodeAction_SingleFix(t *testing.T) {
	server := NewServer(nil)
	initializeServer(t, server)

	// Create a mock finding with a replacement
	finding := linter.Finding{
		FilePath:  "/test.star",
		Line:      1,
		Column:    1,
		EndLine:   1,
		EndColumn: 10,
		Rule:      "test-rule",
		Message:   "Test issue",
		Severity:  linter.SeverityWarning,
		Replacement: &linter.Replacement{
			Content: "fixed_code",
			Start:   0,
			End:     9,
		},
	}

	// Test the conversion function directly
	content := "old_code\nmore content"
	actions, err := findingsToCodeActions(t.Context(), "file:///test.star", []linter.Finding{finding}, newLineIndex(content))
	if err != nil {
		t.Fatal(err)
	}

	if len(actions) != 1 {
		t.Fatalf("expected 1 code action, got %d", len(actions))
	}

	action := actions[0]
	if action.Title != "Fix: test-rule" {
		t.Errorf("Title = %q, want %q", action.Title, "Fix: test-rule")
	}
	if action.Kind != protocol.CodeActionKindQuickFix {
		t.Errorf("Kind = %v, want QuickFix", action.Kind)
	}
	if action.Edit.Changes == nil && action.Edit.DocumentChanges == nil {
		t.Fatal("Edit should not be nil")
	}

	changes := action.Edit.Changes
	if changes == nil {
		t.Fatal("Changes should not be nil")
	}

	edits, ok := changes["file:///test.star"]
	if !ok || len(edits) != 1 {
		t.Fatalf("expected 1 edit for URI, got %d", len(edits))
	}

	edit := edits[0]
	if edit.NewText != "fixed_code" {
		t.Errorf("NewText = %q, want %q", edit.NewText, "fixed_code")
	}
}

// TestCodeAction_MultipleFixes tests that multiple code actions are returned for multiple fixable issues.
func TestCodeAction_MultipleFixes(t *testing.T) {
	server := NewServer(nil)
	initializeServer(t, server)

	// Create mock findings with replacements
	findings := []linter.Finding{
		{
			FilePath:  "/test.star",
			Line:      1,
			Column:    1,
			EndLine:   1,
			EndColumn: 5,
			Rule:      "rule-one",
			Message:   "First issue",
			Severity:  linter.SeverityWarning,
			Replacement: &linter.Replacement{
				Content: "FIX1",
				Start:   0,
				End:     4,
			},
		},
		{
			FilePath:  "/test.star",
			Line:      2,
			Column:    1,
			EndLine:   2,
			EndColumn: 5,
			Rule:      "rule-two",
			Message:   "Second issue",
			Severity:  linter.SeverityWarning,
			Replacement: &linter.Replacement{
				Content: "FIX2",
				Start:   10,
				End:     14,
			},
		},
		{
			// Finding without replacement - should not produce code action
			FilePath: "/test.star",
			Line:     3,
			Column:   1,
			Rule:     "rule-three",
			Message:  "Third issue (no fix)",
			Severity: linter.SeverityWarning,
		},
	}

	content := "test\nline\nmore"
	actions, err := findingsToCodeActions(t.Context(), "file:///test.star", findings, newLineIndex(content))
	if err != nil {
		t.Fatal(err)
	}

	// Should have 2 code actions (only for findings with replacements)
	if len(actions) != 2 {
		t.Fatalf("expected 2 code actions, got %d", len(actions))
	}

	// Verify titles
	titles := make(map[string]bool)
	for _, action := range actions {
		titles[action.Title] = true
	}

	if !titles["Fix: rule-one"] {
		t.Error("missing code action for rule-one")
	}
	if !titles["Fix: rule-two"] {
		t.Error("missing code action for rule-two")
	}
}

// TestCodeAction_InitializeCapability tests that the server advertises code action capability.
func TestCodeAction_InitializeCapability(t *testing.T) {
	server := NewServer(nil)

	params, _ := json.Marshal(protocol.InitializeParams{
		XInitializeParams: protocol.XInitializeParams{ProcessId: ptrInt32(1234), RootUri: ptrString("file:///test")},
	})

	result, err := server.Handle(context.Background(), &Request{
		JSONRPC: "2.0",
		ID:      rawID(1),
		Method:  "initialize",
		Params:  params,
	})
	if err != nil {
		t.Fatalf("initialize failed: %v", err)
	}

	// Server returns map[string]interface{} to support LSP fields not in protocol v0.12.0
	initResult, ok := result.(map[string]interface{})
	if !ok {
		t.Fatalf("result is not map[string]interface{}: %T", result)
	}

	capabilities, ok := initResult["capabilities"].(map[string]interface{})
	if !ok {
		t.Fatal("expected capabilities map")
	}

	// Check CodeActionProvider capability
	if capabilities["codeActionProvider"] == nil {
		t.Error("CodeActionProvider should not be nil")
	}
}

// TestCodeAction_ByteOffsetToPosition tests the byte offset to line/column conversion.
func TestCodeAction_ByteOffsetToPosition(t *testing.T) {
	tests := []struct {
		name       string
		content    string
		offset     int
		wantLine   uint32
		wantColumn uint32
	}{
		{
			name:       "start of content",
			content:    "hello\nworld",
			offset:     0,
			wantLine:   0,
			wantColumn: 0,
		},
		{
			name:       "middle of first line",
			content:    "hello\nworld",
			offset:     3,
			wantLine:   0,
			wantColumn: 3,
		},
		{
			name:       "start of second line",
			content:    "hello\nworld",
			offset:     6,
			wantLine:   1,
			wantColumn: 0,
		},
		{
			name:       "middle of second line",
			content:    "hello\nworld",
			offset:     8,
			wantLine:   1,
			wantColumn: 2,
		},
		{
			name:       "end of content",
			content:    "hello\nworld",
			offset:     11,
			wantLine:   1,
			wantColumn: 5,
		},
		{
			name:       "three lines",
			content:    "abc\ndef\nghi",
			offset:     8, // 'g'
			wantLine:   2,
			wantColumn: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := newLineIndex(tt.content).position(tt.offset)
			if want := (protocol.Position{Line: tt.wantLine, Character: tt.wantColumn}); got != want {
				t.Errorf("position = %+v, want %+v", got, want)
			}
		})
	}
}

// TestCodeAction_FilterByRange tests that code actions are filtered by the requested range.
func TestCodeAction_FilterByRange(t *testing.T) {
	// Findings at different lines
	findings := []linter.Finding{
		{
			FilePath:    "/test.star",
			Line:        2,
			Column:      1,
			EndLine:     2,
			EndColumn:   5,
			Rule:        "rule-in-range",
			Message:     "In range",
			Severity:    linter.SeverityWarning,
			Replacement: &linter.Replacement{Content: "FIX", Start: 5, End: 9},
		},
		{
			FilePath:    "/test.star",
			Line:        10,
			Column:      1,
			EndLine:     10,
			EndColumn:   5,
			Rule:        "rule-out-of-range",
			Message:     "Out of range",
			Severity:    linter.SeverityWarning,
			Replacement: &linter.Replacement{Content: "FIX", Start: 50, End: 54},
		},
	}

	content := "line1\ntest\nline3"

	// Request range covering only line 2 (0-indexed: line 1)
	requestRange := protocol.Range{
		Start: protocol.Position{Line: 1, Character: 0},
		End:   protocol.Position{Line: 1, Character: 10},
	}

	all, err := findingsToCodeActions(t.Context(), "file:///test.star", findings, newLineIndex(content))
	if err != nil {
		t.Fatal(err)
	}
	actions := filterCodeActionsByRange(all, requestRange)

	// Should only have 1 code action (the one in range)
	if len(actions) != 1 {
		t.Fatalf("expected 1 code action in range, got %d", len(actions))
	}

	if actions[0].Title != "Fix: rule-in-range" {
		t.Errorf("expected action for rule-in-range, got %q", actions[0].Title)
	}
}

func TestRangesIntersectCollapsedCursor(t *testing.T) {
	for _, width := range []uint32{1, 6} {
		diagnostic := protocol.Range{
			Start: protocol.Position{Line: 5, Character: 4},
			End:   protocol.Position{Line: 5, Character: 4 + width},
		}
		for _, tc := range []struct {
			column uint32
			want   bool
		}{
			{3, false},
			{4, true},
			{4 + width, true},
			{5 + width, false},
		} {
			pos := protocol.Position{Line: 5, Character: tc.column}
			cursor := protocol.Range{Start: pos, End: pos}
			if got := rangesIntersect(diagnostic, cursor); got != tc.want {
				t.Errorf("width %d, cursor at %d: got %v, want %v", width, tc.column, got, tc.want)
			}
			if got := rangesIntersect(cursor, diagnostic); got != tc.want {
				t.Errorf("reversed: width %d, cursor at %d: got %v, want %v", width, tc.column, got, tc.want)
			}
		}
	}
}

func TestCodeAction_Only(t *testing.T) {
	server := newBazelLintServer()
	initializeServer(t, server)
	const uri = "file:///defs.bzl"
	openDocument(t, server, uri, "X = attr.label(cfg = \"host\")\n")
	rng := protocol.Range{End: protocol.Position{Line: 1}}
	if actions := requestCodeActions(t, server, uri, rng); len(actions) == 0 {
		t.Fatal("expected at least one quick fix")
	}
	for _, tc := range []struct {
		name string
		only []protocol.CodeActionKind
		want bool
	}{
		{"quickfix", []protocol.CodeActionKind{protocol.CodeActionKindQuickFix}, true},
		{"all kinds", []protocol.CodeActionKind{protocol.CodeActionKindEmpty}, true},
		{"source only", []protocol.CodeActionKind{protocol.CodeActionKindSourceOrganizeImports}, false},
		{"mixed", []protocol.CodeActionKind{protocol.CodeActionKindRefactor, protocol.CodeActionKindQuickFix}, true},
		{"specific quickfix", []protocol.CodeActionKind{"quickfix.custom"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if actions := requestCodeActions(t, server, uri, rng, tc.only...); (len(actions) > 0) != tc.want {
				t.Errorf("got %d actions, want quick fixes = %v", len(actions), tc.want)
			}
		})
	}
}

// The edit must hit its place in the file, also below other lines.
func TestCodeActionEditBelowOtherLines(t *testing.T) {
	server := newBazelLintServer()
	initializeServer(t, server)
	const (
		uri    = "file:///defs.bzl"
		before = "# é\n\nX = attr.label(cfg = \"host\")\n"
		after  = "# é\n\nX = attr.label(cfg = \"exec\")\n"
	)
	openDocument(t, server, uri, before)

	var results []string
	for _, action := range requestCodeActions(t, server, uri, protocol.Range{End: protocol.Position{Line: 3}}) {
		results = append(results, applyEdits(t, before, action.Edit.Changes[uri]))
	}
	if !slices.Contains(results, after) {
		t.Errorf("fixes give %q, want %q", results, after)
	}
}

// Helper function for code action tests
// Note: initializeServer and openDocument are defined in rename_test.go

func requestCodeActions(t *testing.T, server *Server, uri string, rng protocol.Range, only ...protocol.CodeActionKind) []protocol.CodeAction {
	t.Helper()

	params, _ := json.Marshal(protocol.CodeActionParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: string(uri)},
		Range:        rng,
		Context:      protocol.CodeActionContext{Only: only},
	})

	result, err := server.Handle(context.Background(), &Request{
		Method: "textDocument/codeAction",
		ID:     rawID(2),
		Params: params,
	})
	if err != nil {
		t.Fatalf("codeAction failed: %v", err)
	}

	actions, ok := result.([]protocol.CodeAction)
	if !ok {
		t.Fatalf("result is not []CodeAction: %T", result)
	}

	return actions
}

// manyFixes returns a file with n lines and a finding with a fix on each of them.
func manyFixes(n int) (content string, findings []linter.Finding) {
	const line = "x = \"é\"\n"
	for i := range n {
		start := i * len(line)
		findings = append(findings, linter.Finding{
			Rule:      "r",
			Line:      i + 1,
			Column:    5,
			EndLine:   i + 1,
			EndColumn: 8,
			Replacement: &linter.Replacement{
				Content: "1",
				Start:   start + 4,
				End:     start + len(line) - 1,
			},
		})
	}
	return strings.Repeat(line, n), findings
}

func TestFindingsToCodeActionsLinear(t *testing.T) {
	checkLinear(t, 200, func(n int) func() {
		content, findings := manyFixes(n)
		return func() {
			actions, err := findingsToCodeActions(t.Context(), "file:///a.bzl", findings, newLineIndex(content))
			if err != nil {
				t.Fatal(err)
			}
			last := actions[len(actions)-1]
			line := uint32(n - 1)
			want := protocol.Range{
				Start: protocol.Position{Line: line, Character: 4},
				End:   protocol.Position{Line: line, Character: 7},
			}
			if got := last.Edit.Changes["file:///a.bzl"][0].Range; len(actions) != n || got != want || last.Diagnostics[0].Range != want {
				t.Fatalf("%d actions, last %+v, want %d and %+v", len(actions), last, n, want)
			}
		}
	})
}

func TestLintDiagnosticsLinear(t *testing.T) {
	checkLinear(t, 200, func(n int) func() {
		content, findings := manyFixes(n)
		return func() {
			lines := newLineIndex(content)
			for _, f := range findings {
				lintFindingToDiagnosticIn(lines, f)
			}
		}
	})
}

// A replacement is safe if it touches no indentation, looked up here line by line.
func TestReplacementSafeOnTabIndentedEveryRange(t *testing.T) {
	content := "if x:\n\ty = 1\n\n\tif z:\n\t\tw = 2\n"
	lines := indentLines([]byte(content))
	for start := range len(content) {
		for end := start; end <= len(content); end++ {
			want := true
			for _, l := range lines {
				want = want && (start >= l.end || end <= l.start)
			}
			if got := replacementSafeOnTabIndented(lines, start, end, "z"); got != want {
				t.Errorf("bytes %d to %d: safe %v, want %v", start, end, got, want)
			}
		}
	}
}

func TestReplacementSafeOnTabIndentedLinear(t *testing.T) {
	checkLinear(t, 500, func(n int) func() {
		lines := indentLines([]byte(strings.Repeat("if x:\n\ty = 1\n", n)))
		return func() {
			for i := range n {
				start := i * len("if x:\n\ty = 1\n")
				if replacementSafeOnTabIndented(lines, start+6, start+7, "") {
					t.Fatalf("replacement %d of an indentation is safe", i)
				}
				if !replacementSafeOnTabIndented(lines, start+7, start+8, "z") {
					t.Fatalf("replacement %d behind an indentation is not safe", i)
				}
			}
		}
	})
}

// cancelAfter is cancelled once it was asked a number of times.
type cancelAfter struct {
	context.Context
	left      int
	cancelled bool
}

func (c *cancelAfter) Err() error {
	if c.left == 0 {
		c.cancelled = true
		return context.Canceled
	}
	c.left--
	return nil
}

// A cancelled request must stop, wherever it is, and not answer as if there were no fix.
func TestCodeActionStopsWhenCancelled(t *testing.T) {
	const uri = "file:///ws/a.bzl"

	// checks cancels a request after 0, 1, 2 and more checks, until it ends before
	// the cancel. It returns how often the request looked whether it is cancelled.
	checks := func(fixes int) int {
		content := strings.Repeat("X = rule(attrs = {\"a\": attr.label(cfg = \"data\")})\n", fixes)
		params, err := json.Marshal(protocol.CodeActionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Range:        protocol.Range{End: protocol.Position{Line: uint32(fixes)}},
		})
		if err != nil {
			t.Fatal(err)
		}

		for n := range 10000 {
			s := newBazelLintServer()
			openDoc(s, uri, content)
			ctx := &cancelAfter{Context: t.Context(), left: n}
			got, err := s.handleCodeAction(ctx, params)

			if !ctx.cancelled {
				if actions, ok := got.([]protocol.CodeAction); err != nil || !ok || len(actions) < fixes {
					t.Errorf("not cancelled: %v, %v, want at least %d fixes", got, err, fixes)
				}
				return n
			}

			var response *ResponseError
			if !errors.As(err, &response) || response.Code != CodeRequestCancelled || got != nil {
				t.Fatalf("cancelled after %d checks: %v, %v, want code %d", n, got, err, CodeRequestCancelled)
			}
		}
		t.Fatal("the request does not end")
		return 0
	}

	one, five := checks(1), checks(5)
	if one < 10 {
		t.Errorf("%d checks for one fix, want one for each rule", one)
	}
	if five < one+4 {
		t.Errorf("%d checks for 5 fixes and %d for one, want one more for each fix", five, one)
	}
}

func TestCodeActionReusesCachedFileResultAndInvalidatesOnChange(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	path := filepath.Join(base, "defs.bzl")
	uri := pathToURI(path)
	src := "X = attr.label(cfg = \"host\")\n"
	s := newBazelLintServer()
	openDoc(s, uri, src)

	s.mu.RLock()
	doc := s.documents[uri]
	s.mu.RUnlock()

	// Seed fileResults with a cached finding for this exact doc & config so we
	// prove handleCodeAction reuses it without re-running the linter.
	cfg := s.checkConfigFor(t.Context(), path)
	s.mu.Lock()
	s.fileResults[uri] = &fileResult{
		doc:    doc,
		config: cfg,
		findings: []linter.Finding{{
			FilePath:  path,
			Line:      1,
			Column:    1,
			EndLine:   1,
			EndColumn: 2,
			Rule:      "cached-sentinel",
			Message:   "from cache",
			Severity:  linter.SeverityWarning,
			Replacement: &linter.Replacement{
				Content: "Y",
				Start:   0,
				End:     1,
			},
		}},
	}
	s.mu.Unlock()

	rng := protocol.Range{End: protocol.Position{Line: 1}}
	got := requestCodeActions(t, s, uri, rng)
	if len(got) != 1 || got[0].Title != "Fix: cached-sentinel" {
		t.Fatalf("cached hit = %+v, want Fix: cached-sentinel", got)
	}

	// Changing config on disk without a watch event must bypass the stale cache.
	createTestFile(t, base, ".skylint.json", `{}`)
	got = requestCodeActions(t, s, uri, rng)
	if len(got) == 0 || got[0].Title == "Fix: cached-sentinel" {
		t.Fatalf("after config change = %+v, want fresh linter fix", got)
	}

	// Editing the document must also bypass any cached result for the prior doc.
	newCfg := s.checkConfigFor(t.Context(), path)
	s.mu.Lock()
	s.fileResults[uri] = &fileResult{doc: doc, config: newCfg}
	s.mu.Unlock()
	openDoc(s, uri, src) // replaces *Document pointer
	got = requestCodeActions(t, s, uri, rng)
	if len(got) == 0 {
		t.Fatalf("after document replacement = %+v, want fresh linter fix", got)
	}
}
