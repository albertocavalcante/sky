package lsp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"go.starlark.net/syntax"
)

// checkerDiagnosticToLSP converts a checker diagnostic to an LSP diagnostic.
// Columns are treated as already being LSP columns.
func checkerDiagnosticToLSP(d checker.Diagnostic) protocol.Diagnostic {
	return checkerDiagnosticToLSPIn(newLineIndex(""), d)
}

// lintFindingToDiagnostic converts a linter finding to an LSP diagnostic.
// Columns are treated as already being LSP columns.
func lintFindingToDiagnostic(f linter.Finding) protocol.Diagnostic {
	return lintFindingToDiagnosticIn(newLineIndex(""), f)
}

func TestServerInitialize(t *testing.T) {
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

	serverInfo, ok := initResult["serverInfo"].(map[string]string)
	if !ok {
		t.Fatal("expected serverInfo map")
	}

	if serverInfo["name"] != "skyls" {
		t.Errorf("ServerInfo.Name = %q, want %q", serverInfo["name"], "skyls")
	}

	capabilities, ok := initResult["capabilities"].(map[string]interface{})
	if !ok {
		t.Fatal("expected capabilities map")
	}

	if capabilities["hoverProvider"] != true {
		t.Error("HoverProvider should be true")
	}
}

func TestServerNotInitialized(t *testing.T) {
	server := NewServer(nil)

	// Try to call a method before initialization
	params, _ := json.Marshal(protocol.HoverParams{})
	_, err := server.Handle(context.Background(), &Request{
		JSONRPC: "2.0",
		ID:      rawID(1),
		Method:  "textDocument/hover",
		Params:  params,
	})

	if err == nil {
		t.Fatal("expected error for uninitialized server")
	}

	rpcErr, ok := err.(*ResponseError)
	if !ok {
		t.Fatalf("expected ResponseError, got %T", err)
	}

	if rpcErr.Code != -32002 {
		t.Errorf("Code = %d, want %d", rpcErr.Code, -32002)
	}
}

func TestServerLifecycle(t *testing.T) {
	exitCalled := false
	server := NewServer(func() { exitCalled = true })

	// Initialize
	initParams, _ := json.Marshal(protocol.InitializeParams{})
	_, err := server.Handle(context.Background(), &Request{
		Method: "initialize",
		ID:     rawID(1),
		Params: initParams,
	})
	if err != nil {
		t.Fatalf("initialize failed: %v", err)
	}

	// Initialized notification (no ID)
	_, err = server.Handle(context.Background(), &Request{
		Method: "initialized",
		Params: json.RawMessage("{}"),
	})
	if err != nil {
		t.Fatalf("initialized failed: %v", err)
	}

	// Shutdown
	_, err = server.Handle(context.Background(), &Request{
		Method: "shutdown",
		ID:     rawID(2),
	})
	if err != nil {
		t.Fatalf("shutdown failed: %v", err)
	}

	// After shutdown, only exit is allowed
	_, err = server.Handle(context.Background(), &Request{
		Method: "textDocument/hover",
		ID:     rawID(3),
		Params: json.RawMessage("{}"),
	})
	if err == nil {
		t.Error("expected error after shutdown")
	}

	// Exit
	_, err = server.Handle(context.Background(), &Request{
		Method: "exit",
	})
	if err != nil {
		t.Fatalf("exit failed: %v", err)
	}

	if !exitCalled {
		t.Error("exit callback was not called")
	}
}

func TestServerDocumentSync(t *testing.T) {
	server := NewServer(nil)

	// Initialize first
	initParams, _ := json.Marshal(protocol.InitializeParams{})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialize",
		ID:     rawID(1),
		Params: initParams,
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialized",
		Params: json.RawMessage("{}"),
	})

	// Open document
	openParams, _ := json.Marshal(protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			Uri:        "file:///test.star",
			LanguageId: "starlark",
			Version:    1,
			Text:       "def hello():\n    pass\n",
		},
	})
	_, err := server.Handle(context.Background(), &Request{
		Method: "textDocument/didOpen",
		Params: openParams,
	})
	if err != nil {
		t.Fatalf("didOpen failed: %v", err)
	}

	// Verify document is tracked
	server.mu.RLock()
	doc, ok := server.documents["file:///test.star"]
	server.mu.RUnlock()

	if !ok {
		t.Fatal("document not found after didOpen")
	}
	if doc.Version != 1 {
		t.Errorf("Version = %d, want 1", doc.Version)
	}

	// Close document
	closeParams, _ := json.Marshal(protocol.DidCloseTextDocumentParams{
		TextDocument: protocol.TextDocumentIdentifier{
			Uri: "file:///test.star",
		},
	})
	_, err = server.Handle(context.Background(), &Request{
		Method: "textDocument/didClose",
		Params: closeParams,
	})
	if err != nil {
		t.Fatalf("didClose failed: %v", err)
	}

	// Verify document is removed
	server.mu.RLock()
	_, ok = server.documents["file:///test.star"]
	server.mu.RUnlock()

	if ok {
		t.Error("document should be removed after didClose")
	}
}

func TestServerFormatting(t *testing.T) {
	server := NewServer(nil)

	// Initialize
	initParams, _ := json.Marshal(protocol.InitializeParams{})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialize",
		ID:     rawID(1),
		Params: initParams,
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialized",
		Params: json.RawMessage("{}"),
	})

	// Open document with badly formatted code
	unformatted := "def   foo(  x,y ):\n  return x+y\n"
	openParams, _ := json.Marshal(protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			Uri:        "file:///test.star",
			LanguageId: "starlark",
			Version:    1,
			Text:       unformatted,
		},
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "textDocument/didOpen",
		Params: openParams,
	})

	// Request formatting
	fmtParams, _ := json.Marshal(protocol.DocumentFormattingParams{
		TextDocument: protocol.TextDocumentIdentifier{
			Uri: "file:///test.star",
		},
	})
	result, err := server.Handle(context.Background(), &Request{
		Method: "textDocument/formatting",
		ID:     rawID(2),
		Params: fmtParams,
	})

	if err != nil {
		t.Fatalf("formatting failed: %v", err)
	}

	edits, ok := result.([]protocol.TextEdit)
	if !ok {
		t.Fatalf("result is not []TextEdit: %T", result)
	}

	// Should have exactly one edit (whole document replacement)
	if len(edits) != 1 {
		t.Fatalf("expected 1 edit, got %d", len(edits))
	}

	// The edit should produce formatted code
	formatted := edits[0].NewText
	if formatted == unformatted {
		t.Error("formatted text should differ from original")
	}

	// Check that the formatted code is cleaner
	if !containsSubstring(formatted, "def foo(x, y):") {
		t.Errorf("formatted code doesn't look right: %q", formatted)
	}
}

func TestServerFormattingNoChange(t *testing.T) {
	server := NewServer(nil)

	// Initialize
	initParams, _ := json.Marshal(protocol.InitializeParams{})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialize",
		ID:     rawID(1),
		Params: initParams,
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialized",
		Params: json.RawMessage("{}"),
	})

	// Open document with already formatted code
	formatted := "def foo(x, y):\n    return x + y\n"
	openParams, _ := json.Marshal(protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			Uri:        "file:///test.star",
			LanguageId: "starlark",
			Version:    1,
			Text:       formatted,
		},
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "textDocument/didOpen",
		Params: openParams,
	})

	// Request formatting
	fmtParams, _ := json.Marshal(protocol.DocumentFormattingParams{
		TextDocument: protocol.TextDocumentIdentifier{
			Uri: "file:///test.star",
		},
	})
	result, err := server.Handle(context.Background(), &Request{
		Method: "textDocument/formatting",
		ID:     rawID(2),
		Params: fmtParams,
	})

	if err != nil {
		t.Fatalf("formatting failed: %v", err)
	}

	edits, ok := result.([]protocol.TextEdit)
	if !ok {
		t.Fatalf("result is not []TextEdit: %T", result)
	}

	// Should have no edits since code is already formatted
	if len(edits) != 0 {
		t.Errorf("expected 0 edits for already formatted code, got %d", len(edits))
	}
}

func TestServerDefinition(t *testing.T) {
	server := NewServer(nil)

	// Initialize
	initParams, _ := json.Marshal(protocol.InitializeParams{})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialize",
		ID:     rawID(1),
		Params: initParams,
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialized",
		Params: json.RawMessage("{}"),
	})

	// Open document with function definitions and usage
	code := `VERSION = "1.0"

def helper():
    return "help"

def main():
    x = helper()
    return x
`
	openParams, _ := json.Marshal(protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			Uri:        "file:///test.star",
			LanguageId: "starlark",
			Version:    1,
			Text:       code,
		},
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "textDocument/didOpen",
		Params: openParams,
	})

	// Go to definition of "helper" on line 6 (0-indexed)
	// Line 6 is: "    x = helper()"
	defParams, _ := json.Marshal(protocol.DefinitionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{
				Uri: "file:///test.star",
			},
			Position: protocol.Position{Line: 6, Character: 10}, // "helper" in "    x = helper()"
		},
	})
	result, err := server.Handle(context.Background(), &Request{
		Method: "textDocument/definition",
		ID:     rawID(2),
		Params: defParams,
	})

	if err != nil {
		t.Fatalf("definition failed: %v", err)
	}

	locations, ok := result.([]protocol.Location)
	if !ok {
		t.Fatalf("result is not []Location: %T", result)
	}

	if len(locations) != 1 {
		t.Fatalf("expected 1 location, got %d", len(locations))
	}

	// Should point to line 2 (0-indexed) where "def helper():" is defined
	if locations[0].Range.Start.Line != 2 {
		t.Errorf("expected definition at line 2, got %d", locations[0].Range.Start.Line)
	}
}

func TestServerHover(t *testing.T) {
	server := NewServer(nil)

	// Initialize
	initParams, _ := json.Marshal(protocol.InitializeParams{})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialize",
		ID:     rawID(1),
		Params: initParams,
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialized",
		Params: json.RawMessage("{}"),
	})

	// Open document with a documented function
	code := `"""Module docstring."""

def greet(name, greeting="Hello"):
    """Greet someone with a message.

    Args:
        name: The person's name.
        greeting: The greeting to use.

    Returns:
        A greeting string.
    """
    return greeting + ", " + name
`
	openParams, _ := json.Marshal(protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			Uri:        "file:///test.star",
			LanguageId: "starlark",
			Version:    1,
			Text:       code,
		},
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "textDocument/didOpen",
		Params: openParams,
	})

	// Hover over "greet" function name (line 2, character 4)
	hoverParams, _ := json.Marshal(protocol.HoverParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{
				Uri: "file:///test.star",
			},
			Position: protocol.Position{Line: 2, Character: 5}, // "greet"
		},
	})
	result, err := server.Handle(context.Background(), &Request{
		Method: "textDocument/hover",
		ID:     rawID(2),
		Params: hoverParams,
	})

	if err != nil {
		t.Fatalf("hover failed: %v", err)
	}

	hover, ok := result.(*protocol.Hover)
	if !ok {
		t.Fatalf("result is not *Hover: %T", result)
	}

	// Check that we got markdown content
	if hover.Contents.Value.(protocol.MarkupContent).Kind != protocol.MarkupKindMarkdown {
		t.Errorf("expected Markdown, got %v", hover.Contents.Value.(protocol.MarkupContent).Kind)
	}

	// Check that the content includes the function signature
	if !containsSubstring(hover.Contents.Value.(protocol.MarkupContent).Value, "def greet(") {
		t.Errorf("hover content missing function signature: %s", hover.Contents.Value.(protocol.MarkupContent).Value)
	}

	// Check that docstring summary is included
	if !containsSubstring(hover.Contents.Value.(protocol.MarkupContent).Value, "Greet someone") {
		t.Errorf("hover content missing docstring: %s", hover.Contents.Value.(protocol.MarkupContent).Value)
	}
}

func TestServerDocumentSymbol(t *testing.T) {
	server := NewServer(nil)

	// Initialize
	initParams, _ := json.Marshal(protocol.InitializeParams{})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialize",
		ID:     rawID(1),
		Params: initParams,
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialized",
		Params: json.RawMessage("{}"),
	})

	// Open document with functions and variables
	code := `"""Module docstring."""

VERSION = "1.0.0"

def hello(name):
    """Say hello."""
    return "Hello, " + name

def add(a, b):
    return a + b

CONFIG = {"key": "value"}
`
	openParams, _ := json.Marshal(protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			Uri:        "file:///test.star",
			LanguageId: "starlark",
			Version:    1,
			Text:       code,
		},
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "textDocument/didOpen",
		Params: openParams,
	})

	// Request document symbols
	symbolParams, _ := json.Marshal(protocol.DocumentSymbolParams{
		TextDocument: protocol.TextDocumentIdentifier{
			Uri: "file:///test.star",
		},
	})
	result, err := server.Handle(context.Background(), &Request{
		Method: "textDocument/documentSymbol",
		ID:     rawID(2),
		Params: symbolParams,
	})

	if err != nil {
		t.Fatalf("documentSymbol failed: %v", err)
	}

	symbols, ok := result.([]protocol.DocumentSymbol)
	if !ok {
		t.Fatalf("result is not []DocumentSymbol: %T", result)
	}

	// Should have 4 symbols: VERSION, hello, add, CONFIG
	if len(symbols) != 4 {
		t.Errorf("expected 4 symbols, got %d", len(symbols))
		for _, s := range symbols {
			t.Logf("  symbol: %s (%v)", s.Name, s.Kind)
		}
	}

	// Check we have the expected symbols
	names := make(map[string]protocol.SymbolKind)
	for _, s := range symbols {
		names[s.Name] = s.Kind
	}

	if kind, ok := names["hello"]; !ok || kind != protocol.SymbolKindFunction {
		t.Errorf("expected hello as Function, got %v", kind)
	}
	if kind, ok := names["add"]; !ok || kind != protocol.SymbolKindFunction {
		t.Errorf("expected add as Function, got %v", kind)
	}
	if kind, ok := names["VERSION"]; !ok || kind != protocol.SymbolKindVariable {
		t.Errorf("expected VERSION as Variable, got %v", kind)
	}
	if kind, ok := names["CONFIG"]; !ok || kind != protocol.SymbolKindVariable {
		t.Errorf("expected CONFIG as Variable, got %v", kind)
	}
}

func containsSubstring(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsSubstringHelper(s, substr))
}

func containsSubstringHelper(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

func rawID(n int) *json.RawMessage {
	raw := json.RawMessage([]byte{byte('0' + n)})
	return &raw
}

func TestLintFindingToDiagnostic(t *testing.T) {
	tests := []struct {
		name     string
		finding  linter.Finding
		wantLine uint32
		wantChar uint32
		wantSev  protocol.DiagnosticSeverity
	}{
		{
			name: "error at line 5 col 10",
			finding: linter.Finding{
				Line:     5,
				Column:   10,
				Severity: linter.SeverityError,
				Message:  "test error",
				Rule:     "test-rule",
			},
			wantLine: 4, // 0-based
			wantChar: 9, // 0-based
			wantSev:  protocol.DiagnosticSeverityError,
		},
		{
			name: "warning at line 1 col 1",
			finding: linter.Finding{
				Line:     1,
				Column:   1,
				Severity: linter.SeverityWarning,
				Message:  "test warning",
				Rule:     "warn-rule",
			},
			wantLine: 0,
			wantChar: 0,
			wantSev:  protocol.DiagnosticSeverityWarning,
		},
		{
			name: "info severity",
			finding: linter.Finding{
				Line:     10,
				Column:   5,
				Severity: linter.SeverityInfo,
				Message:  "info",
				Rule:     "info-rule",
			},
			wantLine: 9,
			wantChar: 4,
			wantSev:  protocol.DiagnosticSeverityInformation,
		},
		{
			name: "hint severity",
			finding: linter.Finding{
				Line:     2,
				Column:   3,
				Severity: linter.SeverityHint,
				Message:  "hint",
				Rule:     "hint-rule",
			},
			wantLine: 1,
			wantChar: 2,
			wantSev:  protocol.DiagnosticSeverityHint,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diag := lintFindingToDiagnostic(tt.finding)

			if diag.Range.Start.Line != tt.wantLine {
				t.Errorf("Line = %d, want %d", diag.Range.Start.Line, tt.wantLine)
			}
			if diag.Range.Start.Character != tt.wantChar {
				t.Errorf("Character = %d, want %d", diag.Range.Start.Character, tt.wantChar)
			}
			if diag.Severity != tt.wantSev {
				t.Errorf("Severity = %v, want %v", diag.Severity, tt.wantSev)
			}
			if diag.Source != "skylint" {
				t.Errorf("Source = %q, want %q", diag.Source, "skylint")
			}
			if diag.Message != tt.finding.Message {
				t.Errorf("Message = %q, want %q", diag.Message, tt.finding.Message)
			}
		})
	}
}

func TestCheckerDiagnosticToLSP(t *testing.T) {
	tests := []struct {
		name     string
		diag     checker.Diagnostic
		wantLine uint32
		wantChar uint32
		wantSev  protocol.DiagnosticSeverity
	}{
		{
			name: "error at line 3 col 5",
			diag: checker.Diagnostic{
				Pos:      posAt(3, 5),
				Severity: checker.SeverityError,
				Code:     "undefined",
				Message:  "undefined: foo",
			},
			wantLine: 2,
			wantChar: 4,
			wantSev:  protocol.DiagnosticSeverityError,
		},
		{
			name: "warning",
			diag: checker.Diagnostic{
				Pos:      posAt(1, 1),
				Severity: checker.SeverityWarning,
				Code:     "unused",
				Message:  "unused variable",
			},
			wantLine: 0,
			wantChar: 0,
			wantSev:  protocol.DiagnosticSeverityWarning,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lspDiag := checkerDiagnosticToLSP(tt.diag)

			if lspDiag.Range.Start.Line != tt.wantLine {
				t.Errorf("Line = %d, want %d", lspDiag.Range.Start.Line, tt.wantLine)
			}
			if lspDiag.Range.Start.Character != tt.wantChar {
				t.Errorf("Character = %d, want %d", lspDiag.Range.Start.Character, tt.wantChar)
			}
			if lspDiag.Severity != tt.wantSev {
				t.Errorf("Severity = %v, want %v", lspDiag.Severity, tt.wantSev)
			}
			if lspDiag.Source != "skycheck" {
				t.Errorf("Source = %q, want %q", lspDiag.Source, "skycheck")
			}
		})
	}
}

// posAt creates a syntax.Position for testing.
// Note: syntax.Position uses 1-based line and column.
func posAt(line, col int) syntax.Position {
	return syntax.MakePosition(nil, int32(line), int32(col))
}

func checkDefinition(t *testing.T, s *Server, line, col int, wantLine, wantCol int) {
	t.Helper()
	const uri = "file:///defs.bzl"
	params, err := json.Marshal(protocol.DefinitionParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}, Position: protocol.Position{Line: uint32(line), Character: uint32(col)}}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Handle(t.Context(), &Request{Method: "textDocument/definition", ID: rawID(2), Params: params})
	if err != nil {
		t.Fatal(err)
	}
	if wantLine < 0 {
		if got != nil {
			t.Errorf("at %d:%d expected no location, got %+v", line, col, got)
		}
		return
	}
	want := protocol.Range{Start: protocol.Position{Line: uint32(wantLine), Character: uint32(wantCol)}, End: protocol.Position{Line: uint32(wantLine), Character: uint32(wantCol + 1)}}
	locs, ok := got.([]protocol.Location)
	if !ok || len(locs) != 1 || locs[0].Uri != uri || locs[0].Range != want {
		t.Errorf("at %d:%d want %+v, got %+v", line, col, want, got)
	}
}

func TestDefinitionDefaultEditUndo(t *testing.T) {
	const uri = "file:///defs.bzl"
	const original = "x = 1\ndef f(x = x):\n    return x\n"
	const edited = "x = 1\ndef f():\n    return x\n"
	s := NewServer(nil)
	initializeServer(t, s)
	openDocument(t, s, uri, original)
	checkDefinition(t, s, 1, 10, 0, 0)
	checkDefinition(t, s, 2, 11, 1, 6)
	for i, src := range []string{edited, original} {
		data, err := json.Marshal([]map[string]string{{"text": src}})
		if err != nil {
			t.Fatal(err)
		}
		sendDidChange(t, s, uri, i+2, string(data))
		if i == 0 {
			checkDefinition(t, s, 2, 11, 0, 0)
		} else {
			checkDefinition(t, s, 2, 11, 1, 6)
		}
	}
	fresh := NewServer(nil)
	initializeServer(t, fresh)
	openDocument(t, fresh, uri, edited)
	checkDefinition(t, fresh, 2, 11, 0, 0)
}

func TestDefinitionLexicalPositions(t *testing.T) {
	for _, tc := range []struct {
		name, src                    string
		line, col, wantLine, wantCol int
	}{
		{"continued declaration", "def \\\n    x():\n    pass\n", 1, 4, 1, 4},
		{"cursor after name", "x = 1\ny = x\n", 1, 5, 0, 0},
		{"before punctuation", "x = 1\nf(x)\n", 1, 3, 0, 0},
		{"past end", "x = 1\ny = x\n", 1, 6, -1, 0},
		{"loaded name", "load(':lib.bzl', 'x')\ny = x\n", 1, 4, 0, 18},
		{"loaded alias", "load(':lib.bzl', x = 'z')\ny = x\n", 1, 4, 0, 17},
		{"lambda default", "x = 1\nf = lambda x=x: x\n", 1, 13, 0, 0},
		{"lambda body", "x = 1\nf = lambda x=x: x\n", 1, 16, 1, 11},
		{"undefined default", "def f(x = x):\n    return x\n", 0, 10, -1, 0},
		{"comprehension outer", "x = [1]\na = [x for x in x]\n", 1, 16, 0, 0},
		{"comprehension inner", "x = [1]\na = [x for x in x]\n", 1, 5, 1, 11},
		{"local", "x = 1\ndef f():\n    x = 2\n    return x\n", 3, 11, 2, 4},
		{"keyword", "x = 1\nf(x=2)\n", 1, 2, -1, 0},
		{"attribute", "x = 1\na.x\n", 1, 2, -1, 0},
		{"comment", "x = 1\n# x\n", 1, 2, -1, 0},
		{"string", "x = 1\ny = 'x'\n", 1, 5, -1, 0},
		{"unicode", "def f(a='💡', x=2):\n    return x\n", 1, 11, 0, 14},
		{"malformed", "x = 1\nf(x\n", 1, 2, 0, 0},
		{"malformed unresolvable", "f(x\n", 0, 2, -1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewServer(nil)
			initializeServer(t, s)
			openDocument(t, s, "file:///defs.bzl", tc.src)
			checkDefinition(t, s, tc.line, tc.col, tc.wantLine, tc.wantCol)
		})
	}
}

func TestSecondInitializeRejectedRegression(t *testing.T) {
	server := NewServer(nil)
	for _, req := range []*Request{{Method: "initialize", Params: json.RawMessage(`{}`)}, {Method: "initialized", Params: json.RawMessage(`{}`)}} {
		if _, err := server.Handle(context.Background(), req); err != nil {
			t.Fatal(err)
		}
	}
	_, err := server.Handle(context.Background(), &Request{Method: "initialize", Params: json.RawMessage(`{}`)})
	responseError, ok := err.(*ResponseError)
	if !ok || responseError.Code != CodeInvalidRequest {
		t.Fatalf("second initialize: %v", err)
	}
}

func TestDuplicateInitializeBeforeInitializedNotification(t *testing.T) {
	server := NewServer(nil)
	req := &Request{Method: "initialize", Params: json.RawMessage(`{}`)}
	if _, err := server.Handle(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	_, err := server.Handle(context.Background(), req)
	response, ok := err.(*ResponseError)
	if !ok || response.Code != CodeInvalidRequest {
		t.Fatalf("duplicate initialize: %v", err)
	}
}

func TestCheckerDiagnostic_RuneColumns(t *testing.T) {
	// "s = \"😀\"; missing": 'missing' starts at rune col 10 (1-based), which
	// is UTF-16 col 10 (the emoji takes 2 units): 0-based rune 9 -> 10.
	content := "s = \"😀\"; missing\n"
	d := checker.Diagnostic{
		Pos:      posAt(1, 10),
		End:      posAt(1, 17),
		Severity: checker.SeverityError,
	}
	got := checkerDiagnosticToLSPIn(newLineIndex(content), d)
	if got.Range.Start.Character != 10 || got.Range.End.Character != 17 {
		t.Errorf("range = %+v, want 10..17", got.Range)
	}
}

func TestCheckerDiagnosticUnknownEndKeepsVisibleRange(t *testing.T) {
	pos := posAt(1, 2)
	d := checker.Diagnostic{Pos: pos, End: pos}
	got := checkerDiagnosticToLSPIn(newLineIndex("abc"), d)
	if got.Range.Start.Character != 1 || got.Range.End.Character != 2 {
		t.Errorf("range = %+v, want 1..2", got.Range)
	}
}

func TestCheckerBOMDiagnosticRange(t *testing.T) {
	content := "\ufeffmissing\n"
	diags, err := checker.New(checker.DefaultOptions()).CheckFile("test.star", []byte(content))
	if err != nil || len(diags) != 1 {
		t.Fatalf("diagnostics=%+v err=%v", diags, err)
	}
	got := checkerDiagnosticToLSPIn(newLineIndex(content), diags[0])
	if got.Range.Start.Character != 1 || got.Range.End.Character != 8 {
		t.Fatalf("range=%+v, want 1..8", got.Range)
	}
}
