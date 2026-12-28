package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
)

func (w *WorkspaceIndex) build(scan *workspaceScan) {
	w.buildContext(context.Background(), scan)
}

func (w *WorkspaceIndex) Search(query string) []SymbolDef {
	return w.search(context.Background(), query)
}

// publishFile publishes symbols that do not come from a file on disk.
func (w *WorkspaceIndex) publishFile(path string, defs []SymbolDef, scan *workspaceScan) {
	w.publish(path, func() indexedContent { return indexedContent{symbols: defs} }, scan)
}

// buildWorkspaceIndexSync fills missing files during startup. Clear the
// index first if a full rescan is needed.
func (s *Server) buildWorkspaceIndexSync() {
	wsIndex := s.ensureWorkspace()
	if wsIndex == nil {
		return
	}
	wsIndex.build(wsIndex.startScan())
}

// TestWorkspaceSymbol_FindFunction tests searching for a function by exact name.
func TestWorkspaceSymbol_FindFunction(t *testing.T) {
	// Create temp workspace with test files
	tmpDir := t.TempDir()
	createTestFile(t, tmpDir, "utils.bzl", `
def helper_function(arg1, arg2):
    """A helper function."""
    return arg1 + arg2

def another_func():
    pass
`)
	createTestFile(t, tmpDir, "lib/rules.bzl", `
def my_rule(name, srcs):
    """Custom rule definition."""
    pass
`)

	server := NewServer(nil)

	// Initialize with workspace root
	initParams, _ := json.Marshal(protocol.InitializeParams{
		XInitializeParams: protocol.XInitializeParams{RootUri: ptrString("file://" + tmpDir)},
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialize",
		ID:     rawID(1),
		Params: initParams,
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialized",
		Params: json.RawMessage("{}"),
	})

	// Wait for workspace index to be built (in tests we build synchronously)
	server.buildWorkspaceIndexSync()

	// Search for "helper_function"
	symbolParams, _ := json.Marshal(protocol.WorkspaceSymbolParams{
		Query: "helper_function",
	})
	result, err := server.Handle(context.Background(), &Request{
		Method: "workspace/symbol",
		ID:     rawID(2),
		Params: symbolParams,
	})

	if err != nil {
		t.Fatalf("workspace/symbol failed: %v", err)
	}

	symbols, ok := result.([]protocol.SymbolInformation)
	if !ok {
		t.Fatalf("result is not []SymbolInformation: %T", result)
	}

	if len(symbols) != 1 {
		t.Fatalf("expected 1 symbol, got %d", len(symbols))
	}

	if symbols[0].Name != "helper_function" {
		t.Errorf("expected name 'helper_function', got %q", symbols[0].Name)
	}
	if symbols[0].Kind != protocol.SymbolKindFunction {
		t.Errorf("expected Function kind, got %v", symbols[0].Kind)
	}
}

// TestWorkspaceSymbol_PartialMatch tests searching with partial name.
func TestWorkspaceSymbol_PartialMatch(t *testing.T) {
	tmpDir := t.TempDir()
	createTestFile(t, tmpDir, "utils.bzl", `
def build_binary(name):
    pass

def build_library(name):
    pass

def test_helper():
    pass
`)

	server := NewServer(nil)

	initParams, _ := json.Marshal(protocol.InitializeParams{
		XInitializeParams: protocol.XInitializeParams{RootUri: ptrString("file://" + tmpDir)},
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialize",
		ID:     rawID(1),
		Params: initParams,
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialized",
		Params: json.RawMessage("{}"),
	})

	// Wait for workspace index to be built (in tests we build synchronously)
	server.buildWorkspaceIndexSync()

	// Search for "build" - should match both build_binary and build_library
	symbolParams, _ := json.Marshal(protocol.WorkspaceSymbolParams{
		Query: "build",
	})
	result, err := server.Handle(context.Background(), &Request{
		Method: "workspace/symbol",
		ID:     rawID(2),
		Params: symbolParams,
	})

	if err != nil {
		t.Fatalf("workspace/symbol failed: %v", err)
	}

	symbols, ok := result.([]protocol.SymbolInformation)
	if !ok {
		t.Fatalf("result is not []SymbolInformation: %T", result)
	}

	if len(symbols) != 2 {
		t.Fatalf("expected 2 symbols, got %d", len(symbols))
	}

	names := make(map[string]bool)
	for _, s := range symbols {
		names[s.Name] = true
	}

	if !names["build_binary"] || !names["build_library"] {
		t.Errorf("expected build_binary and build_library, got %v", names)
	}
}

// TestWorkspaceSymbol_NoMatch tests searching with no results.
func TestWorkspaceSymbol_NoMatch(t *testing.T) {
	tmpDir := t.TempDir()
	createTestFile(t, tmpDir, "utils.bzl", `
def some_function():
    pass
`)

	server := NewServer(nil)

	initParams, _ := json.Marshal(protocol.InitializeParams{
		XInitializeParams: protocol.XInitializeParams{RootUri: ptrString("file://" + tmpDir)},
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialize",
		ID:     rawID(1),
		Params: initParams,
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialized",
		Params: json.RawMessage("{}"),
	})

	// Wait for workspace index to be built (in tests we build synchronously)
	server.buildWorkspaceIndexSync()

	// Search for "nonexistent"
	symbolParams, _ := json.Marshal(protocol.WorkspaceSymbolParams{
		Query: "nonexistent",
	})
	result, err := server.Handle(context.Background(), &Request{
		Method: "workspace/symbol",
		ID:     rawID(2),
		Params: symbolParams,
	})

	if err != nil {
		t.Fatalf("workspace/symbol failed: %v", err)
	}

	symbols, ok := result.([]protocol.SymbolInformation)
	if !ok {
		t.Fatalf("result is not []SymbolInformation: %T", result)
	}

	if len(symbols) != 0 {
		t.Errorf("expected 0 symbols, got %d", len(symbols))
	}
}

// TestWorkspaceIndex_BuildOnInit verifies the index is built on initialization.
func TestWorkspaceIndex_BuildOnInit(t *testing.T) {
	tmpDir := t.TempDir()
	createTestFile(t, tmpDir, "main.bzl", `
def main_function():
    pass
`)
	createTestFile(t, tmpDir, "pkg/helper.star", `
def pkg_helper():
    pass

CONFIG = "value"
`)

	server := NewServer(nil)

	initParams, _ := json.Marshal(protocol.InitializeParams{
		XInitializeParams: protocol.XInitializeParams{RootUri: ptrString("file://" + tmpDir)},
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialize",
		ID:     rawID(1),
		Params: initParams,
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialized",
		Params: json.RawMessage("{}"),
	})

	// Wait for workspace index to be built (in tests we build synchronously)
	server.buildWorkspaceIndexSync()

	// After initialization, the workspace index should be built
	// Search for symbols to verify
	symbolParams, _ := json.Marshal(protocol.WorkspaceSymbolParams{
		Query: "main",
	})
	result, err := server.Handle(context.Background(), &Request{
		Method: "workspace/symbol",
		ID:     rawID(2),
		Params: symbolParams,
	})

	if err != nil {
		t.Fatalf("workspace/symbol failed: %v", err)
	}

	symbols, ok := result.([]protocol.SymbolInformation)
	if !ok {
		t.Fatalf("result is not []SymbolInformation: %T", result)
	}

	if len(symbols) != 1 {
		t.Fatalf("expected 1 symbol (main_function), got %d", len(symbols))
	}

	if symbols[0].Name != "main_function" {
		t.Errorf("expected 'main_function', got %q", symbols[0].Name)
	}
}

// TestWorkspaceSymbol_Variables tests searching for variables/assignments.
func TestWorkspaceSymbol_Variables(t *testing.T) {
	tmpDir := t.TempDir()
	createTestFile(t, tmpDir, "config.bzl", `
VERSION = "1.0.0"
DEBUG_MODE = True
CONFIG_MAP = {"key": "value"}
`)

	server := NewServer(nil)

	initParams, _ := json.Marshal(protocol.InitializeParams{
		XInitializeParams: protocol.XInitializeParams{RootUri: ptrString("file://" + tmpDir)},
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialize",
		ID:     rawID(1),
		Params: initParams,
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialized",
		Params: json.RawMessage("{}"),
	})

	// Wait for workspace index to be built (in tests we build synchronously)
	server.buildWorkspaceIndexSync()

	// Search for "VERSION"
	symbolParams, _ := json.Marshal(protocol.WorkspaceSymbolParams{
		Query: "VERSION",
	})
	result, err := server.Handle(context.Background(), &Request{
		Method: "workspace/symbol",
		ID:     rawID(2),
		Params: symbolParams,
	})

	if err != nil {
		t.Fatalf("workspace/symbol failed: %v", err)
	}

	symbols, ok := result.([]protocol.SymbolInformation)
	if !ok {
		t.Fatalf("result is not []SymbolInformation: %T", result)
	}

	if len(symbols) != 1 {
		t.Fatalf("expected 1 symbol, got %d", len(symbols))
	}

	if symbols[0].Name != "VERSION" {
		t.Errorf("expected 'VERSION', got %q", symbols[0].Name)
	}
	if symbols[0].Kind != protocol.SymbolKindVariable {
		t.Errorf("expected Variable kind, got %v", symbols[0].Kind)
	}
}

// TestWorkspaceSymbol_CaseInsensitive tests case-insensitive searching.
func TestWorkspaceSymbol_CaseInsensitive(t *testing.T) {
	tmpDir := t.TempDir()
	createTestFile(t, tmpDir, "utils.bzl", `
def MyFunction():
    pass

def myfunction():
    pass

MYFUNCTION = "value"
`)

	server := NewServer(nil)

	initParams, _ := json.Marshal(protocol.InitializeParams{
		XInitializeParams: protocol.XInitializeParams{RootUri: ptrString("file://" + tmpDir)},
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialize",
		ID:     rawID(1),
		Params: initParams,
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialized",
		Params: json.RawMessage("{}"),
	})

	// Wait for workspace index to be built (in tests we build synchronously)
	server.buildWorkspaceIndexSync()

	// Search for "myfunction" (lowercase) - should match all three
	symbolParams, _ := json.Marshal(protocol.WorkspaceSymbolParams{
		Query: "myfunction",
	})
	result, err := server.Handle(context.Background(), &Request{
		Method: "workspace/symbol",
		ID:     rawID(2),
		Params: symbolParams,
	})

	if err != nil {
		t.Fatalf("workspace/symbol failed: %v", err)
	}

	symbols, ok := result.([]protocol.SymbolInformation)
	if !ok {
		t.Fatalf("result is not []SymbolInformation: %T", result)
	}

	if len(symbols) != 3 {
		t.Errorf("expected 3 symbols (case-insensitive match), got %d", len(symbols))
	}
}

// TestCrossFileDefinition tests go-to-definition for symbols imported via load().
func TestCrossFileDefinition(t *testing.T) {
	tmpDir := t.TempDir()

	// Create a file that exports a function
	createTestFile(t, tmpDir, "lib/utils.bzl", `
def  exported_helper(arg):
    """Helper function to be loaded elsewhere."""
    return arg + 1
(first,
    second) = (1, 2)
label = "💡"; third = 3
def \
    continued():
    pass
`)

	// Create a file that loads and uses the function
	createTestFile(t, tmpDir, "main.bzl", `
load("//lib:utils.bzl", "exported_helper")

def main():
    return exported_helper(42)
`)

	server := NewServer(nil)

	// Initialize with workspace root
	initParams, _ := json.Marshal(protocol.InitializeParams{
		XInitializeParams: protocol.XInitializeParams{RootUri: ptrString(pathToURI(tmpDir))},
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialize",
		ID:     rawID(1),
		Params: initParams,
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "initialized",
		Params: json.RawMessage("{}"),
	})

	// Wait for workspace index to be built (in tests we build synchronously)
	server.buildWorkspaceIndexSync()

	// Open the main file
	mainContent, _ := os.ReadFile(filepath.Join(tmpDir, "main.bzl"))
	openParams, _ := json.Marshal(protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			Uri:        pathToURI(filepath.Join(tmpDir, "main.bzl")),
			LanguageId: "starlark",
			Version:    1,
			Text:       string(mainContent),
		},
	})
	_, _ = server.Handle(context.Background(), &Request{
		Method: "textDocument/didOpen",
		Params: openParams,
	})

	// Go to definition of "exported_helper" on line 4 (0-indexed)
	// File content with leading newline:
	// Line 0: (empty)
	// Line 1: load("//lib:utils.bzl", "exported_helper")
	// Line 2: (empty)
	// Line 3: def main():
	// Line 4:     return exported_helper(42)
	defParams, _ := json.Marshal(protocol.DefinitionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{
				Uri: pathToURI(filepath.Join(tmpDir, "main.bzl")),
			},
			Position: protocol.Position{Line: 4, Character: 15}, // on "exported_helper"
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

	// Should point to lib/utils.bzl where exported_helper is defined
	expectedURI := pathToURI(filepath.Join(tmpDir, "lib/utils.bzl"))
	if string(locations[0].Uri) != expectedURI {
		t.Errorf("expected URI %q, got %q", expectedURI, locations[0].Uri)
	}

	want := protocol.Range{Start: protocol.Position{Line: 1, Character: 5}, End: protocol.Position{Line: 1, Character: 20}}
	if locations[0].Range != want {
		t.Errorf("loaded function: got %+v, want %+v", locations[0].Range, want)
	}
	// The second import is aliased in the unsaved buffer. Resolving the
	// local name or the first exported name would miss the actual target.
	uri := pathToURI(filepath.Join(tmpDir, "main.bzl"))
	sendDidChange(t, server, uri, 2, `[{"text":"load('//lib:utils.bzl', 'other', alias = 'exported_helper')\nvalue = alias(42)\n"}]`)
	query, err := json.Marshal(protocol.DefinitionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 1, Character: 9},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err = server.Handle(t.Context(), &Request{Method: "textDocument/definition", ID: rawID(3), Params: query})
	locations, ok = result.([]protocol.Location)
	if err != nil || !ok || len(locations) != 1 || locations[0].Uri != expectedURI || locations[0].Range != want {
		t.Errorf("second alias: expected exported_helper in %s on line 1, got %+v, %v", expectedURI, result, err)
	}

	server.mu.RLock()
	ws := server.workspace
	server.mu.RUnlock()
	for _, tc := range []struct {
		name           string
		line, col, end uint32
	}{
		{"first", 4, 1, 6},
		{"second", 5, 4, 10},
		{"third", 6, 14, 19},
		{"continued", 8, 4, 13},
	} {
		got := ws.FindDefinitionInFile(tc.name, filepath.Join(tmpDir, "lib/utils.bzl"))
		target := protocol.Range{Start: protocol.Position{Line: tc.line, Character: tc.col}, End: protocol.Position{Line: tc.line, Character: tc.end}}
		if got == nil || got.Uri != expectedURI || got.Range != target {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, target)
		}
	}
}

// createTestFile creates a test file in the given directory.
func createTestFile(t *testing.T, dir, relPath, content string) {
	t.Helper()
	fullPath := filepath.Join(dir, relPath)
	if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
		t.Fatalf("failed to create directory: %v", err)
	}
	if err := os.WriteFile(fullPath, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write file: %v", err)
	}
}

func TestDefinitionOpenLoadTarget(t *testing.T) {
	root := t.TempDir()
	createTestFile(t, root, "my lib.bzl", "answer = 42\n")
	s := NewServer(nil)
	s.rootURI = pathToURI(root)
	s.buildWorkspaceIndexSync()
	main := pathToURI(filepath.Join(root, "main.bzl"))
	target := pathToURI(filepath.Join(root, "my lib.bzl"))
	openDoc(s, main, "load(':my lib.bzl', alias = 'answer')\nx = alias\n")
	params, err := json.Marshal(protocol.DefinitionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: main},
			Position:     protocol.Position{Line: 1, Character: 5},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	check := func(stage string, want *protocol.Range) {
		t.Helper()
		req := &Request{Method: "textDocument/definition", ID: rawID(1), Params: params}
		s.PrepareRequest(req)
		got, err := s.Handle(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if want == nil {
			if got != nil {
				t.Errorf("%s: got %+v, want no target", stage, got)
			}
			return
		}
		loc, ok := got.([]protocol.Location)
		if !ok || len(loc) != 1 || loc[0].Uri != target || loc[0].Range != *want {
			t.Errorf("%s: got %+v, want %s %+v", stage, got, target, *want)
		}
	}
	disk := protocol.Range{End: protocol.Position{Character: 6}}
	check("disk", &disk)
	openDoc(s, target, "\nlabel = \"💡\"; answer = 42\n")
	check("open", &protocol.Range{Start: protocol.Position{Line: 1, Character: 14}, End: protocol.Position{Line: 1, Character: 20}})
	sendDidChange(t, s, target, 2, `[{"text":"renamed = 42\n"}]`)
	check("removed", nil)
	sendDidChange(t, s, target, 3, `[{"text":"def answer("}]`)
	check("incomplete", nil)
	sendDidChange(t, s, target, 4, `[{"text":"\n\ndef answer():\n    pass\n"}]`)
	check("restored", &protocol.Range{Start: protocol.Position{Line: 2, Character: 4}, End: protocol.Position{Line: 2, Character: 10}})
	closeParams, err := json.Marshal(protocol.DidCloseTextDocumentParams{TextDocument: protocol.TextDocumentIdentifier{Uri: target}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Handle(t.Context(), &Request{Method: "textDocument/didClose", Params: closeParams}); err != nil {
		t.Fatal(err)
	}
	check("discarded", &disk)

	// Equivalent file URIs may differ from the index's serialization.
	target = strings.Replace(target, "file://", "file://localhost", 1)
	target = strings.Replace(target, "/my%20lib.bzl", "/pkg/../my%20lib.bzl", 1)
	openDoc(s, target, "answer = 1\nanswer = 2\n")
	check("ambiguous", nil)
	sendDidChange(t, s, target, 2, `[{"text":"\nanswer = 2\n"}]`)
	check("alternate URI", &protocol.Range{Start: protocol.Position{Line: 1}, End: protocol.Position{Line: 1, Character: 6}})

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	result, err := s.Handle(ctx, &Request{Method: "textDocument/definition", ID: rawID(2), Params: params})
	if re, ok := err.(*ResponseError); !ok || re.Code != CodeRequestCancelled || result != nil {
		t.Errorf("cancelled lookup: got %+v, %v", result, err)
	}

	openDoc(s, pathToURI(filepath.Join(root, "my lib.bzl")), "answer = 3\n")
	check("conflicting buffers", nil)
	if _, err := s.Handle(t.Context(), &Request{Method: "textDocument/didClose", Params: closeParams}); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 50; i++ {
			openDoc(s, target, "answer = 0\n")
			openDoc(s, target, "\nanswer = 1\n")
		}
	}()
	for range 50 {
		got, err := s.Handle(t.Context(), &Request{Method: "textDocument/definition", ID: rawID(3), Params: params})
		if re, ok := err.(*ResponseError); ok && re.Code == CodeContentModified && got == nil {
			continue
		}
		loc, ok := got.([]protocol.Location)
		if err != nil || !ok || len(loc) != 1 || loc[0].Uri != target || loc[0].Range.Start.Line > 1 {
			t.Errorf("concurrent edit: got %+v, %v", got, err)
			break
		}
	}
	<-done

	openDoc(s, main, "load('../outside.bzl', alias = 'answer')\nx = alias\n")
	openDoc(s, pathToURI(filepath.Join(root, "..", "outside.bzl")), "answer = 1\n")
	check("outside workspace", nil)
}

func TestSavedWorkspaceDeclarations(t *testing.T) {
	root := t.TempDir()
	createTestFile(t, root, "defs.bzl", "answer = 1\nold = 0\n")
	createTestFile(t, root, "other.bzl", "answer = 2\n")
	s := NewServer(nil)
	s.rootURI = pathToURI(root)
	s.buildWorkspaceIndexSync()
	path := filepath.Join(root, "defs.bzl")
	uri := pathToURI(path)
	main := pathToURI(filepath.Join(root, "main.bzl"))
	openDoc(s, main, "load(':defs.bzl', 'answer')\nx = answer\n")
	save := func(content string, include bool) {
		t.Helper()
		openDoc(s, uri, content)
		createTestFile(t, root, "defs.bzl", content)
		p := map[string]any{"textDocument": protocol.TextDocumentIdentifier{Uri: uri}}
		if include {
			p["text"] = content
		}
		for _, method := range []string{"textDocument/didSave", "textDocument/didClose"} {
			params, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Handle(t.Context(), &Request{Method: method, Params: params}); err != nil {
				t.Fatal(err)
			}
		}
	}
	ws := s.workspace
	old := ws.FindDefinitionInFile("answer", path)
	if old == nil {
		t.Fatal("missing initial definition")
	}
	before := *old
	for i := range 2 {
		save("\n\ndef answer():\n    pass\nnew_name = 1\n", i == 0)
		params, err := json.Marshal(protocol.DefinitionParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: main}, Position: protocol.Position{Line: 1, Character: 5},
		}})
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.Handle(t.Context(), &Request{Method: "textDocument/definition", ID: rawID(7), Params: params})
		loc, ok := got.([]protocol.Location)
		want := protocol.Range{Start: protocol.Position{Line: 2, Character: 4}, End: protocol.Position{Line: 2, Character: 10}}
		if err != nil || !ok || len(loc) != 1 || loc[0].Uri != uri || loc[0].Range != want {
			t.Errorf("saved target: %+v %v", got, err)
		}
		if len(ws.Search("old")) != 0 || len(ws.Search("new_name")) != 1 || len(ws.Search("answer")) != 2 {
			t.Errorf("stale or duplicate exports: %+v", ws.Search("answer"))
		}
		if *old != before {
			t.Errorf("previous result mutated: %+v", old)
		}
	}
	for _, content := range []string{"def incomplete(", ""} {
		save(content, true)
		if ws.FindDefinitionInFile("answer", path) != nil || len(ws.Search("answer")) != 1 || len(ws.Search("new_name")) != 0 {
			t.Errorf("stale exports after saving %q", content)
		}
	}
}

func TestSaveWinsAgainstStartupScan(t *testing.T) {
	root := t.TempDir()
	s := NewServer(nil)
	s.rootURI = pathToURI(root)
	path := filepath.Join(root, "defs.bzl")
	uri := pathToURI(path)
	openDoc(s, uri, "stale = 1\n")
	// The scan may have read old bytes before the first save was dispatched.
	createTestFile(t, root, "defs.bzl", "stale = 1\n")
	params, err := json.Marshal(map[string]any{"textDocument": protocol.TextDocumentIdentifier{Uri: uri}, "text": ""})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Handle(t.Context(), &Request{Method: "textDocument/didSave", Params: params}); err != nil {
		t.Fatal(err)
	}
	s.buildWorkspaceIndexSync()
	ws := s.workspace
	if ws == nil || len(ws.Search("stale")) != 0 {
		t.Fatal("late scan restored stale declaration after empty save")
	}
	for _, name := range []string{"../outside.bzl", ".hidden/file.bzl", "other.txt"} {
		s.indexSavedDocument(pathToURI(filepath.Join(root, name)), "ignored = 1\n")
	}
	if len(ws.Search("ignored")) != 0 {
		t.Fatal("save bypassed workspace discovery restrictions")
	}
	createTestFile(t, root, "defs.bzl", "answer = 0\n")
	s.indexSavedDocument(uri, "answer = 1\n")
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 50 {
			s.indexSavedDocument(uri, "\nanswer = 1\n")
			s.indexSavedDocument(uri, "answer = 2\n")
		}
	}()
	for range 100 {
		if len(ws.Search("answer")) != 1 {
			t.Error("partial file update")
			break
		}
		if loc := ws.FindDefinitionInFile("answer", path); loc == nil || loc.Uri != uri || loc.Range.Start.Line > 1 {
			t.Errorf("invalid concurrent lookup: %+v", loc)
			break
		}
	}
	<-done
}

func TestStartupPublishesCompleteFiles(t *testing.T) {
	root := t.TempDir()
	s := NewServer(nil)
	s.rootURI = pathToURI(root)
	path := filepath.Join(root, "edited.bzl")
	uri := pathToURI(path)
	createTestFile(t, root, "other.bzl", "other = 1\n")
	createTestFile(t, root, "edited.bzl", "from_disk = 1\n")
	s.indexSavedDocument(uri, "from_save = 1\n")
	w := s.workspace
	if w == nil || len(w.Search("from_save")) != 1 || len(w.Search("other")) != 0 {
		t.Fatal("expected only the complete saved file before discovery")
	}
	// Race the startup scan with another save. Whichever publishes first,
	// the final view must reflect the save and the independent disk file.
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.buildWorkspaceIndexSync()
	}()
	s.indexSavedDocument(uri, "updated = 1\n")
	<-done
	if len(w.Search("from_")) != 0 || len(w.Search("updated")) != 1 || len(w.Search("other")) != 1 {
		t.Fatal("startup lost a save or skipped a separate file")
	}
}

func TestDefinitionTargetAtDispatch(t *testing.T) {
	for _, tc := range []struct {
		name     string
		initial  bool
		change   string
		local    bool
		modified bool
	}{
		{"target deleted", false, "delete", false, true},
		{"other deleted", false, "delete-other", false, false},
		{"target edited", true, "edit", false, true},
		{"target reopened", true, "reopen", false, true},
		{"target opened", false, "open", false, true},
		{"target saved and closed", false, "saveclose", false, true},
		{"target opened and discarded", false, "discard", false, false},
		{"alias opened", true, "alias", false, true},
		{"unrelated edit", true, "unrelated", false, false},
		{"local definition", true, "edit", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			createTestFile(t, root, "my lib.bzl", "answer = 1\n")
			s := NewServer(nil)
			s.rootURI = pathToURI(root)
			s.buildWorkspaceIndexSync()
			main := pathToURI(filepath.Join(root, "main.bzl"))
			target := pathToURI(filepath.Join(root, "my lib.bzl"))
			content := "load(':my lib.bzl', 'answer')\nx = answer\n"
			if tc.local {
				content = "answer = 1\nx = answer\n"
			}
			openDoc(s, main, content)
			if tc.initial {
				openDoc(s, target, "answer = 1\n")
			}
			params, err := json.Marshal(protocol.DefinitionParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{Uri: main}, Position: protocol.Position{Line: 1, Character: 5},
			}})
			if err != nil {
				t.Fatal(err)
			}
			req := &Request{Method: "textDocument/definition", ID: rawID(1), Params: params}
			s.PrepareRequest(req)
			switch tc.change {
			case "delete", "delete-other":
				uri := target
				if tc.change == "delete-other" {
					uri = pathToURI(filepath.Join(root, "other.bzl"))
				}
				params, err := json.Marshal(map[string]any{"changes": []map[string]any{{"uri": uri, "type": 3}}})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.handleWatchedFiles(params); err != nil {
					t.Fatal(err)
				}
			case "edit":
				sendDidChange(t, s, target, 2, `[{"text":"\nanswer = 2\n"}]`)
			case "reopen":
				closeParams, err := json.Marshal(protocol.DidCloseTextDocumentParams{TextDocument: protocol.TextDocumentIdentifier{Uri: target}})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.Handle(t.Context(), &Request{Method: "textDocument/didClose", Params: closeParams}); err != nil {
					t.Fatal(err)
				}
				openDoc(s, target, "answer = 1\n")
			case "open":
				openDoc(s, target, "\nanswer = 2\n")
			case "saveclose", "discard":
				openDoc(s, target, "\nanswer = 2\n")
				if tc.change == "saveclose" {
					saveParams, err := json.Marshal(protocol.DidSaveTextDocumentParams{TextDocument: protocol.TextDocumentIdentifier{Uri: target}})
					if err != nil {
						t.Fatal(err)
					}
					if _, err := s.Handle(t.Context(), &Request{Method: "textDocument/didSave", Params: saveParams}); err != nil {
						t.Fatal(err)
					}
				}
				closeParams, err := json.Marshal(protocol.DidCloseTextDocumentParams{TextDocument: protocol.TextDocumentIdentifier{Uri: target}})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.Handle(t.Context(), &Request{Method: "textDocument/didClose", Params: closeParams}); err != nil {
					t.Fatal(err)
				}
			case "alias":
				openDoc(s, strings.Replace(target, "file://", "file://localhost", 1), "answer = 2\n")
			case "unrelated":
				openDoc(s, pathToURI(filepath.Join(root, "other.bzl")), "other = 1\n")
			}
			got, err := s.Handle(t.Context(), req)
			if tc.modified {
				if re, ok := err.(*ResponseError); !ok || re.Code != CodeContentModified || got != nil {
					t.Fatalf("got %v, %v; want ContentModified", got, err)
				}
			} else if err != nil || got == nil {
				t.Fatalf("got %v, %v; want definition", got, err)
			}
		})
	}
}

func TestDefinitionBeforeCallerOpened(t *testing.T) {
	s := NewServer(nil)
	s.initialized = true
	req := &Request{Method: "textDocument/definition", ID: rawID(1), Params: json.RawMessage(`{"textDocument":{"uri":"file:///later.bzl"},"position":{"line":1,"character":5}}`)}
	s.PrepareRequest(req)
	openDoc(s, "file:///later.bzl", "answer = 1\nx = answer\n")
	got, err := s.Handle(t.Context(), req)
	if got != nil {
		t.Fatalf("request observed a future document: %v, %v", got, err)
	}
}

func TestWatchedFilesRefreshWorkspace(t *testing.T) {
	root := t.TempDir()
	s := NewServer(nil)
	s.initialized = true
	s.rootURI = pathToURI(root)
	path := filepath.Join(root, "my lib.bzl")
	uri := pathToURI(path)
	main := pathToURI(filepath.Join(root, "main.bzl"))
	openDoc(s, main, "load(':my lib.bzl', 'answer')\nx = answer\n")
	createTestFile(t, root, "other.bzl", "answer = 0\n")
	s.buildWorkspaceIndexSync()
	w := s.workspace
	notify := func(uri string, kinds ...int) {
		t.Helper()
		var changes []map[string]any
		for _, kind := range kinds {
			changes = append(changes, map[string]any{"uri": uri, "type": kind})
		}
		params, err := json.Marshal(map[string]any{"changes": changes})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Handle(t.Context(), &Request{Method: "workspace/didChangeWatchedFiles", Params: params}); err != nil {
			t.Fatal(err)
		}
	}
	query := func() *Request {
		t.Helper()
		params, err := json.Marshal(protocol.DefinitionParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: main}, Position: protocol.Position{Line: 1, Character: 5},
		}})
		if err != nil {
			t.Fatal(err)
		}
		req := &Request{Method: "textDocument/definition", ID: rawID(1), Params: params}
		s.PrepareRequest(req)
		return req
	}
	check := func(req *Request, line uint32) {
		t.Helper()
		got, err := s.Handle(t.Context(), req)
		loc, ok := got.([]protocol.Location)
		if err != nil || !ok || len(loc) != 1 || loc[0].Uri != uri || loc[0].Range.Start.Line != line || loc[0].Range.End.Character != 6 {
			t.Errorf("want answer at %s line %d, got %v, %v", uri, line, got, err)
		}
	}
	createTestFile(t, root, "my lib.bzl", "answer = 1\n")
	notify(uri, 1)
	check(query(), 0)
	stale := query()
	createTestFile(t, root, "my lib.bzl", "\nanswer = 2\n")
	notify(uri, 2)
	if got, err := s.Handle(t.Context(), stale); err == nil || got != nil {
		t.Errorf("stale reply: %v, %v", got, err)
	} else if re, ok := err.(*ResponseError); !ok || re.Code != CodeContentModified {
		t.Error(err)
	}
	check(query(), 1)
	openDoc(s, uri, "\n\nanswer = 3\n")
	live := query()
	createTestFile(t, root, "my lib.bzl", "\n\n\nanswer = 4\n")
	notify(uri, 3, 1, 2)
	check(live, 2)
	closeParams, _ := json.Marshal(protocol.DidCloseTextDocumentParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}})
	if _, err := s.Handle(t.Context(), &Request{Method: "textDocument/didClose", Params: closeParams}); err != nil {
		t.Fatal(err)
	}
	check(query(), 3)
	if len(w.Search("answer")) != 2 {
		t.Error("replacement duplicated or lost a symbol")
	}
	createTestFile(t, root, "my lib.bzl", "def broken(")
	notify(uri, 2)
	if len(w.Search("answer")) != 1 {
		t.Error("malformed file retained a stale symbol")
	}
	createTestFile(t, root, "my lib.bzl", "answer = 5\n")
	notify(uri, 2)
	check(query(), 0)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	scan := w.startScan()
	notify(uri, 3)
	w.publishFile(path, []SymbolDef{{Name: "answer"}}, scan)
	if w.FindDefinitionInFile("answer", path) != nil || len(w.Search("answer")) != 1 {
		t.Fatal("late startup scan resurrected deleted symbol")
	}
}

func TestWatchedFileRetryAndContainment(t *testing.T) {
	root := t.TempDir()
	s := NewServer(nil)
	s.rootURI = pathToURI(root)
	w := s.ensureWorkspace()
	changed := func(path string) {
		t.Helper()
		params, err := json.Marshal(map[string]any{"changes": []map[string]any{{"uri": pathToURI(path), "type": 2}}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.handleWatchedFiles(params); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(root, "busy.bzl")
	changed(path)
	if got := w.Search("ready"); len(got) != 0 {
		t.Fatal(got)
	}
	createTestFile(t, root, "busy.bzl", "ready = 1\n")
	if w.FindDefinitionInFile("ready", path) == nil {
		t.Error("missing file at first lookup poisoned future reads")
	}
	for _, name := range []string{".cache/private.bzl", "notes.txt"} {
		createTestFile(t, root, name, "ignored = 1\n")
		changed(filepath.Join(root, name))
	}
	outside := t.TempDir()
	createTestFile(t, outside, "outside.bzl", "ignored = 1\n")
	changed(filepath.Join(outside, "outside.bzl"))
	if got := w.Search("ignored"); len(got) != 0 {
		t.Fatal(got)
	}
	t.Run("symlink", func(t *testing.T) {
		link := filepath.Join(root, "link.bzl")
		if err := os.Symlink(filepath.Join(outside, "outside.bzl"), link); err != nil {
			t.Skip(err)
		}
		changed(link)
		if got := w.Search("ignored"); len(got) != 0 {
			t.Fatal(got)
		}
	})
}

// Use a miss to isolate snapshot costs from the size of the result set.
func BenchmarkWorkspaceSearchMiss(b *testing.B) {
	w := NewWorkspaceIndex("/workspace")
	defs := []SymbolDef{{Name: "value"}}
	for i := range 10_000 {
		w.publishFile(strconv.Itoa(i), defs, nil)
	}
	if got := len(w.Search("value")); got != 10_000 {
		b.Fatalf("indexed %d symbols, want 10000", got)
	}
	for _, name := range []string{"steady", "after-edit"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if name == "after-edit" {
					w.publishFile("0", defs, nil)
				}
				if len(w.Search("absent")) != 0 {
					b.Fatal("unexpected match")
				}
			}
		})
	}
}

func TestWatchedDeleteChurn(t *testing.T) {
	root := t.TempDir()
	s := NewServer(nil)
	s.rootURI = pathToURI(root)
	s.buildWorkspaceIndexSync()
	w := s.workspace
	keep := filepath.Join(root, "keep.bzl")
	createTestFile(t, root, "keep.bzl", "keep = 1\n")
	s.indexSavedDocument(pathToURI(keep), "keep = 1\n")
	var changes []map[string]any
	for i := range 10000 {
		uri := pathToURI(filepath.Join(root, strconv.Itoa(i)+".bzl"))
		for _, kind := range []int{1, 3} {
			changes = append(changes, map[string]any{"uri": uri, "type": kind})
		}
	}
	params, err := json.Marshal(map[string]any{"changes": changes})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.handleWatchedFiles(params); err != nil {
		t.Fatal(err)
	}
	if got := len(w.files); got != 1 {
		t.Fatalf("retained %d index entries, want only the live file", got)
	}
	if w.FindDefinitionInFile("keep", keep) == nil {
		t.Fatal("lost unrelated file")
	}
}

func TestWorkspaceDeletionSnapshots(t *testing.T) {
	w := NewWorkspaceIndex(t.TempDir())
	before := w.snapshot()
	first := w.startScan()
	w.remove("a")
	after := w.snapshot()
	second := w.startScan()
	w.remove("b")
	if !w.changedSince("a", before) || w.changedSince("a", after) || !w.changedSince("b", after) {
		t.Fatal("deletion history crossed a snapshot boundary")
	}
	w.publishFile("other", nil, first)
	w.publishFile("a", nil, first)
	w.publishFile("b", nil, second)
	if len(w.files) != 1 {
		t.Fatal("a delayed scan restored a deleted file")
	}
	w.publishFile("a", nil, second)
	if len(w.files) != 2 || !w.changedSince("a", after) {
		t.Fatal("fresh scan could not publish a recreated file")
	}
	w.Clear()
	w.publishFile("c", nil, second)
	if len(w.files) != 0 || !w.changedSince("other", before) {
		t.Fatal("clear did not invalidate old scans and requests")
	}
}

func TestWorkspaceConcurrentDeletes(t *testing.T) {
	w := NewWorkspaceIndex(t.TempDir())
	scan := w.startScan()
	before := w.snapshot()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 500 {
			w.remove(strconv.Itoa(i))
		}
	}()
	for i := range 500 {
		path := strconv.Itoa(i)
		w.publishFile(path, nil, scan)
		if w.changedSince("other", before) {
			t.Error("unrelated deletion changed target")
			break
		}
	}
	<-done
	if len(w.files) != 0 || !w.changedSince("499", before) {
		t.Fatal("missed a concurrent deletion")
	}
}

// VS Code can deliver two events for one write, including create + change
// for an atomic replacement. Preserve transitions and notification boundaries.
func TestWatchedFileBatches(t *testing.T) {
	root := t.TempDir()
	s := NewServer(nil)
	s.rootURI = pathToURI(root)
	w := s.ensureWorkspace()
	a := pathToURI(filepath.Join(root, "a.bzl"))
	b := pathToURI(filepath.Join(root, "b.bzl"))
	type event struct {
		URI  string `json:"uri"`
		Type int    `json:"type"`
	}
	check := func(writes uint64, deletes int, events ...event) {
		t.Helper()
		params, err := json.Marshal(map[string]any{"changes": events})
		if err != nil {
			t.Fatal(err)
		}
		before := w.snapshot()
		if _, err := s.handleWatchedFiles(params); err != nil {
			t.Fatal(err)
		}
		after := w.snapshot()
		n := 0
		for d := before.deletions; d != after.deletions; d = d.next {
			n++
		}
		if got := after.generation - before.generation; got != writes || n != deletes {
			t.Errorf("%v produced %d publications and %d deletions, want %d and %d", events, got, n, writes, deletes)
		}
	}
	check(1, 0, event{a, 1}, event{a, 1})
	check(1, 0, event{a, 2}, event{a, 2})
	check(1, 0, event{a, 1}, event{a, 2})
	check(0, 1, event{a, 3}, event{a, 3})
	check(0, 1, event{a, 3})
	check(2, 0, event{a, 2}, event{b, 2})
	check(1, 2, event{a, 3}, event{a, 1}, event{a, 3})
}

func TestWorkspaceScanCancellation(t *testing.T) {
	root := t.TempDir()
	createTestFile(t, root, "one.bzl", "def example():\n    pass\n")
	index := NewWorkspaceIndex(root)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	index.buildContext(ctx, index.startScan())
	if len(index.files) != 0 {
		t.Fatalf("cancelled scan published %d files", len(index.files))
	}
}

// Opening a workspace must not cost the reading and parsing of all its files. A
// file that changes after the scan shows whether the scan has read it.
func TestWorkspaceScanReadsNoFile(t *testing.T) {
	root := t.TempDir()
	createTestFile(t, root, "one.bzl", "scanned = 1\n")
	s := openFolders(t, pathToURI(root))
	createTestFile(t, root, "one.bzl", "queried = 1\n")
	if got := len(s.workspace.Search("scanned")); got != 0 {
		t.Errorf("the scan read the file: %d symbols of its old text", got)
	}
	if got := len(s.workspace.Search("queried")); got != 1 {
		t.Errorf("%d symbols of the text at the first search, want 1", got)
	}
}

func TestWorkspaceSearchCancellation(t *testing.T) {
	root := t.TempDir()
	createTestFile(t, root, "one.bzl", "example = 1\n")
	w := NewWorkspaceIndex(root)
	w.build(w.startScan())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := w.search(ctx, "example"); len(got) != 0 {
		t.Errorf("a cancelled search read %d symbols", len(got))
	}
	if got := w.Search("example"); len(got) != 1 {
		t.Errorf("the next search has %d symbols, want 1", len(got))
	}
}

// One file that breaks the parser must not end the server or the search.
func TestWorkspaceSearchSurvivesPanic(t *testing.T) {
	root := t.TempDir()
	createTestFile(t, root, "bad.bzl", "example = 1\n")
	createTestFile(t, root, "good.bzl", "example = 1\n")
	var logs bytes.Buffer
	w := NewWorkspaceIndex(root)
	w.logger = log.New(&logs, "", 0)
	w.classifier = classifier.ClassifierFunc(func(path string) (classifier.Classification, error) {
		if filepath.Base(path) == "bad.bzl" {
			panic("boom")
		}
		return classify(nil, path), nil
	})
	w.build(w.startScan())
	if got := w.Search("example"); len(got) != 1 || filepath.Base(uriToPath(got[0].Location.Uri)) != "good.bzl" {
		t.Errorf("symbols = %v, want the one of good.bzl", got)
	}
	if want := filepath.Join(root, "bad.bzl") + ": panic: boom"; !strings.Contains(logs.String(), want) {
		t.Errorf("log %q does not have %q", logs.String(), want)
	}
}

// The log names a file that exists and cannot be read, once.
func TestWorkspaceSearchLogsUnreadableFile(t *testing.T) {
	root := t.TempDir()
	createTestFile(t, root, "one.bzl", "example = 1\n")
	path := filepath.Join(root, "one.bzl")
	must(t, os.Chmod(path, 0))
	if _, err := os.ReadFile(path); err == nil {
		t.Skip("this user can read every file")
	}
	var logs bytes.Buffer
	w := NewWorkspaceIndex(root)
	w.logger = log.New(&logs, "", 0)
	w.build(w.startScan())
	for range 2 {
		w.Search("example")
	}
	if got := strings.Count(logs.String(), "workspace index error: "+path); got != 1 {
		t.Errorf("%d log lines, want 1:\n%s", got, logs.String())
	}
}

func TestWorkspaceScanCancelledOnLifecycle(t *testing.T) {
	for _, exit := range []bool{false, true} {
		server := NewServer(nil)
		ctx, cancel := context.WithCancel(context.Background())
		server.scanCancel = cancel
		if exit {
			_, _ = server.handleExit(context.Background())
		} else {
			_, _ = server.handleShutdown(context.Background())
			_, _ = server.handleShutdown(context.Background())
		}
		if ctx.Err() != context.Canceled {
			t.Fatal("workspace context was not canceled")
		}
	}
}

// lifecycleParent observes the child's cancellation through context's AfterFunc
// registration, without relying on scan timing.
type lifecycleParent struct {
	context.Context
	done     chan struct{}
	detached chan struct{}
}

func (p *lifecycleParent) Done() <-chan struct{} { return p.done }
func (p *lifecycleParent) AfterFunc(func()) func() bool {
	return func() bool { close(p.detached); return true }
}

func TestInitializedScanCancelledByShutdown(t *testing.T) {
	root := t.TempDir()
	createTestFile(t, root, "sample.bzl", "def sample():\n    pass\n")
	server := NewServer(nil)
	server.rootURI = pathToURI(root)
	parent := &lifecycleParent{Context: context.Background(), done: make(chan struct{}), detached: make(chan struct{})}
	if _, err := server.handleInitialized(parent, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := server.handleShutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-parent.detached:
	default:
		t.Fatal("shutdown did not cancel initialized scan context")
	}
}

// A click on the module itself opens the file, even before it parses.
func TestLoadModuleDefinition(t *testing.T) {
	root := t.TempDir()
	const name = "💡 my lib.bzl"
	createTestFile(t, root, "BUILD.bazel", "")
	createTestFile(t, root, name, "root = 1\n")
	createTestFile(t, root, "pkg/"+name, "def unfinished(")
	createTestFile(t, root, "pkg/dir/file.bzl", "")
	s := bundledServer(root)
	s.buildWorkspaceIndexSync()
	caller := pathToURI(filepath.Join(root, "pkg", "BUCK"))
	target := pathToURI(filepath.Join(root, "pkg", name))
	const module = `":💡 my lib.bzl"`
	const content = "load(" + module + ", alias = \"emit\")\r\nprint(" + module + ")\r\n"
	if links := linkTargets(t, s, uriToPath(caller), content); len(links) != 1 || links[0] != uriToPath(target) {
		t.Fatalf("module link = %v, want %s", links, target)
	}
	check := func(line, col int, want string) {
		t.Helper()
		result, err := lspCall(t, s, "textDocument/definition", protocol.DefinitionParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{Uri: caller},
				Position:     protocol.Position{Line: uint32(line), Character: uint32(col)},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if want == "" {
			if result != nil {
				t.Errorf("at %d,%d got %+v, want no target", line, col, result)
			}
			return
		}
		loc, ok := result.([]protocol.Location)
		if !ok || len(loc) != 1 || loc[0].Uri != want || loc[0].Range != (protocol.Range{}) {
			t.Errorf("at %d,%d got %+v, want start of %s", line, col, result, want)
		}
	}
	end := utf16Len("load(" + module)
	check(0, 6, target) // colon
	check(0, 9, target) // space after the emoji
	check(0, end-1, target)
	check(0, end, "")    // comma
	check(0, end+12, "") // imported name
	check(1, 9, "")      // ordinary string
	for _, path := range []string{":missing.bzl", ":dir", "@unknown//:defs.bzl", "../../../outside.bzl"} {
		openDoc(s, caller, "load(\""+path+"\", \"emit\")\n")
		check(0, 7, "")
	}
	link := filepath.Join(root, "pkg", "link.bzl")
	if err := os.Symlink(uriToPath(target), link); err == nil {
		openDoc(s, caller, "load(\":link.bzl\", \"emit\")\n")
		check(0, 9, pathToURI(link))
	}
	outside := t.TempDir()
	createTestFile(t, outside, "outside.bzl", "")
	if err := os.Symlink(outside, filepath.Join(root, "pkg", "escape")); err == nil {
		openDoc(s, caller, "load(\":escape/outside.bzl\", \"emit\")\n")
		check(0, 9, "")
	}
	// Bazel's package marker selects the file one directory higher.
	caller = pathToURI(filepath.Join(root, "pkg", "caller.bzl"))
	openDoc(s, caller, content)
	check(0, 7, pathToURI(filepath.Join(root, name)))

	openDoc(s, caller, "load(\"//pkg:dir/file.bzl\", \"emit\")\n")
	check(0, 11, pathToURI(filepath.Join(root, "pkg", "dir", "file.bzl")))

	caller = pathToURI(filepath.Join(root, "pkg", "caller.star"))
	openDoc(s, caller, "load(\"draft.bzl\", \"emit\")\n")
	draft := pathToURI(filepath.Join(root, "pkg", "draft.bzl"))
	alternate := strings.Replace(draft, "file://", "file://localhost", 1)
	openDoc(s, alternate, "def unfinished(")
	check(0, 7, alternate)
	openDoc(s, draft, "")
	check(0, 7, "") // two buffers for one file
}

func TestLoadModuleDefinitionChanged(t *testing.T) {
	root := t.TempDir()
	s := bundledServer(root)
	s.buildWorkspaceIndexSync()
	caller := pathToURI(filepath.Join(root, "BUCK"))
	target := pathToURI(filepath.Join(root, "defs.bzl"))
	openDoc(s, caller, "load(\":defs.bzl\", \"x\")\n")
	openDoc(s, target, "x = 1\n")
	params, err := json.Marshal(protocol.DefinitionParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: caller}, Position: protocol.Position{Character: 8},
	}})
	if err != nil {
		t.Fatal(err)
	}
	req := &Request{Method: "textDocument/definition", ID: rawID(1), Params: params}
	s.PrepareRequest(req)
	openDoc(s, target, "x = 2\n")
	got, err := s.Handle(t.Context(), req)
	if re, ok := err.(*ResponseError); !ok || re.Code != CodeContentModified || got != nil {
		t.Fatalf("stale module destination: got %v, %v", got, err)
	}
}

// A delete-only watcher also reports build artifacts outside the index.
func BenchmarkUnrelatedWorkspaceDelete(b *testing.B) {
	w := NewWorkspaceIndex("/workspace")
	for i := range 10000 {
		w.publishFile(filepath.Join("/workspace", strconv.Itoa(i), "BUILD"), nil, nil)
	}
	b.ReportAllocs()
	for b.Loop() {
		w.remove("/workspace/out/generated.o")
	}
}

func TestWorkspaceDirectoryCounts(t *testing.T) {
	root := t.TempDir()
	w := NewWorkspaceIndex(root)
	dir := filepath.Join(root, "pkg")
	file := filepath.Join(dir, "lib.bzl")
	other := filepath.Join(root, "other.bzl")
	w.publishFile(file, nil, w.startScan())
	w.publishFile(file, nil, nil)
	w.storeRefreshed(other, indexedContent{}, w.snapshot())
	w.remove(filepath.Join(root, "unrelated.o"))
	if w.descendants[root] != 2 || w.descendants[dir] != 1 {
		t.Fatalf("incorrect counts after updates: %v", w.descendants)
	}
	w.remove(dir, dir)
	if len(w.files) != 1 || w.descendants[root] != 1 || w.descendants[dir] != 0 {
		t.Fatalf("incorrect counts after folder delete: %v", w.descendants)
	}
	w.remove(other)
	if len(w.descendants) != 0 {
		t.Fatalf("stale counts after last delete: %v", w.descendants)
	}
	w.publishFile(file, nil, nil)
	w.Clear()
	if len(w.descendants) != 0 {
		t.Fatalf("stale counts after clear: %v", w.descendants)
	}
}
