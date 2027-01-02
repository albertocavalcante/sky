package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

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

type watchedFileChange struct {
	URI  string `json:"uri"`
	Type int    `json:"type"`
}

func initWorkspaceServer(t *testing.T, files map[string]string) (*Server, string) {
	t.Helper()

	root := t.TempDir()
	writeFiles(t, root, files)

	server := NewServer(nil)
	initParams := protocol.InitializeParams{
		XInitializeParams: protocol.XInitializeParams{
			RootUri: ptrString(pathToURI(root)),
		},
	}
	callLSP(t, server, "initialize", initParams)
	sendNotification(t, server, "initialized", json.RawMessage("{}"))
	server.buildWorkspaceIndexSync()

	return server, root
}

func newWorkspaceServer(t *testing.T, files map[string]string) (*Server, string) {
	t.Helper()

	root := t.TempDir()
	writeFiles(t, root, files)

	server := NewServer(nil)
	server.rootURI = pathToURI(root)
	server.buildWorkspaceIndexSync()

	return server, root
}

func sendNotification(t *testing.T, s *Server, method string, params any) {
	t.Helper()

	var raw json.RawMessage
	switch v := params.(type) {
	case json.RawMessage:
		raw = v
	default:
		var err error
		raw, err = json.Marshal(params)
		if err != nil {
			t.Fatalf("marshal %s params: %v", method, err)
		}
	}

	req := &Request{
		Method: method,
		Params: raw,
	}
	if _, err := s.Handle(t.Context(), req); err != nil {
		t.Fatalf("%s failed: %v", method, err)
	}
}

func sendDidOpen(t *testing.T, s *Server, uri, text string) {
	t.Helper()

	params := protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			Uri:        uri,
			LanguageId: "starlark",
			Version:    1,
			Text:       text,
		},
	}
	sendNotification(t, s, "textDocument/didOpen", params)
}

func replaceWorkspaceDoc(t *testing.T, s *Server, uri string, version int32, text string) {
	t.Helper()

	params := map[string]any{
		"textDocument": protocol.VersionedTextDocumentIdentifier{
			TextDocumentIdentifier: protocol.TextDocumentIdentifier{Uri: uri},
			Version:                version,
		},
		"contentChanges": []map[string]any{
			{"text": text},
		},
	}
	sendNotification(t, s, "textDocument/didChange", params)
}

func sendDidSave(t *testing.T, s *Server, uri string, text *string) {
	t.Helper()

	params := map[string]any{
		"textDocument": protocol.TextDocumentIdentifier{Uri: uri},
	}
	if text != nil {
		params["text"] = *text
	}
	sendNotification(t, s, "textDocument/didSave", params)
}

func sendDidClose(t *testing.T, s *Server, uri string) {
	t.Helper()

	params := protocol.DidCloseTextDocumentParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
	}
	sendNotification(t, s, "textDocument/didClose", params)
}

func workspaceSymbols(t *testing.T, s *Server, query string) []protocol.SymbolInformation {
	t.Helper()

	result := callLSP(t, s, "workspace/symbol", protocol.WorkspaceSymbolParams{Query: query})
	symbols, ok := result.([]protocol.SymbolInformation)
	if !ok {
		t.Fatalf("result is not []SymbolInformation: %T", result)
	}
	return symbols
}

func symbolNames(symbols []protocol.SymbolInformation) []string {
	names := make([]string, 0, len(symbols))
	for _, s := range symbols {
		names = append(names, s.Name)
	}
	slices.Sort(names)
	return names
}

func definitionParams(uri string, line, char uint32) protocol.DefinitionParams {
	return protocol.DefinitionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position: protocol.Position{
				Line:      line,
				Character: char,
			},
		},
	}
}

func prepareDefinitionRequest(t *testing.T, s *Server, uri string, line, char uint32) *Request {
	t.Helper()

	raw, err := json.Marshal(definitionParams(uri, line, char))
	if err != nil {
		t.Fatalf("marshal definition params: %v", err)
	}

	req := &Request{
		Method: "textDocument/definition",
		ID:     rawID(1),
		Params: raw,
	}
	s.PrepareRequest(req)
	return req
}

func definitionLocations(t *testing.T, s *Server, uri string, line, char uint32) []protocol.Location {
	t.Helper()

	result := callLSP(t, s, "textDocument/definition", definitionParams(uri, line, char))
	if result == nil {
		return nil
	}
	locations, ok := result.([]protocol.Location)
	if !ok {
		t.Fatalf("result is not []Location: %T", result)
	}
	return locations
}

func sendWatchedChanges(t *testing.T, s *Server, changes ...watchedFileChange) {
	t.Helper()

	params := map[string]any{"changes": changes}
	sendNotification(t, s, "workspace/didChangeWatchedFiles", params)
}

func handleWatchedChanges(t *testing.T, s *Server, changes ...watchedFileChange) {
	t.Helper()

	raw, err := json.Marshal(map[string]any{"changes": changes})
	if err != nil {
		t.Fatalf("marshal watched changes: %v", err)
	}
	if _, err := s.handleWatchedFiles(raw); err != nil {
		t.Fatalf("handleWatchedFiles failed: %v", err)
	}
}

func assertResponseErrorCode(t *testing.T, got any, err error, wantCode int) {
	t.Helper()

	re, ok := err.(*ResponseError)
	if !ok || re.Code != wantCode || got != nil {
		t.Fatalf("got %+v, %v; want ResponseError code %d with nil result", got, err, wantCode)
	}
}

func lineRange(line, startChar, endChar uint32) protocol.Range {
	return protocol.Range{
		Start: protocol.Position{Line: line, Character: startChar},
		End:   protocol.Position{Line: line, Character: endChar},
	}
}

// TestWorkspaceSymbol_FindFunction tests searching for a function by exact name.
func TestWorkspaceSymbol_FindFunction(t *testing.T) {
	server, _ := initWorkspaceServer(t, map[string]string{
		"utils.bzl": dedent(`
			def helper_function(arg1, arg2):
			    """A helper function."""
			    return arg1 + arg2

			def another_func():
			    pass
		`),
		"lib/rules.bzl": dedent(`
			def my_rule(name, srcs):
			    """Custom rule definition."""
			    pass
		`),
	})

	symbols := workspaceSymbols(t, server, "helper_function")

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
	server, _ := initWorkspaceServer(t, map[string]string{
		"utils.bzl": dedent(`
			def build_binary(name):
			    pass

			def build_library(name):
			    pass

			def test_helper():
			    pass
		`),
	})

	symbols := workspaceSymbols(t, server, "build")

	want := []string{"build_binary", "build_library"}
	if diff := cmp.Diff(want, symbolNames(symbols)); diff != "" {
		t.Errorf("workspace/symbol mismatch (-want +got):\n%s", diff)
	}
}

// TestWorkspaceSymbol_NoMatch tests searching with no results.
func TestWorkspaceSymbol_NoMatch(t *testing.T) {
	server, _ := initWorkspaceServer(t, map[string]string{
		"utils.bzl": dedent(`
			def some_function():
			    pass
		`),
	})

	symbols := workspaceSymbols(t, server, "nonexistent")

	if len(symbols) != 0 {
		t.Errorf("expected 0 symbols, got %d", len(symbols))
	}
}

// TestWorkspaceIndex_BuildOnInit verifies the index is built on initialization.
func TestWorkspaceIndex_BuildOnInit(t *testing.T) {
	server, _ := initWorkspaceServer(t, map[string]string{
		"main.bzl": dedent(`
			def main_function():
			    pass
		`),
		"pkg/helper.star": dedent(`
			def pkg_helper():
			    pass

			CONFIG = "value"
		`),
	})

	symbols := workspaceSymbols(t, server, "main")

	if len(symbols) != 1 {
		t.Fatalf("expected 1 symbol (main_function), got %d", len(symbols))
	}
	if symbols[0].Name != "main_function" {
		t.Errorf("expected 'main_function', got %q", symbols[0].Name)
	}
}

// TestWorkspaceSymbol_Variables tests searching for variables/assignments.
func TestWorkspaceSymbol_Variables(t *testing.T) {
	server, _ := initWorkspaceServer(t, map[string]string{
		"config.bzl": dedent(`
			VERSION = "1.0.0"
			DEBUG_MODE = True
			CONFIG_MAP = {"key": "value"}
		`),
	})

	symbols := workspaceSymbols(t, server, "VERSION")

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
	server, _ := initWorkspaceServer(t, map[string]string{
		"utils.bzl": dedent(`
			def MyFunction():
			    pass

			def myfunction():
			    pass

			MYFUNCTION = "value"
		`),
	})

	symbols := workspaceSymbols(t, server, "myfunction")

	if len(symbols) != 3 {
		t.Errorf("expected 3 symbols (case-insensitive match), got %d", len(symbols))
	}
}

// TestCrossFileDefinition tests go-to-definition for symbols imported via load().
func TestCrossFileDefinition(t *testing.T) {
	mainSource := dedent(`
		load("//lib:utils.bzl", "exported_helper")

		def main():
		    return exported_helper(42)
	`)
	server, tmpDir := initWorkspaceServer(t, map[string]string{
		"lib/utils.bzl": dedent(`
			def  exported_helper(arg):
			    """Helper function to be loaded elsewhere."""
			    return arg + 1
			(first,
			    second) = (1, 2)
			label = "💡"; third = 3
			def \
			    continued():
			    pass
		`),
		"main.bzl": mainSource,
	})

	mainURI := pathToURI(filepath.Join(tmpDir, "main.bzl"))
	utilsPath := filepath.Join(tmpDir, "lib/utils.bzl")
	expectedURI := pathToURI(utilsPath)

	sendDidOpen(t, server, mainURI, mainSource)

	wantHelper := []protocol.Location{
		{Uri: expectedURI, Range: lineRange(0, 5, 20)},
	}
	got := definitionLocations(t, server, mainURI, 3, 15)
	if diff := cmp.Diff(wantHelper, got); diff != "" {
		t.Errorf("loaded function mismatch (-want +got):\n%s", diff)
	}

	// The second import is aliased in the unsaved buffer. Resolving the
	// local name or the first exported name would miss the actual target.
	aliasedSource := dedent(`
		load('//lib:utils.bzl', 'other', alias = 'exported_helper')
		value = alias(42)
	`)
	replaceWorkspaceDoc(t, server, mainURI, 2, aliasedSource)

	got = definitionLocations(t, server, mainURI, 1, 9)
	if diff := cmp.Diff(wantHelper, got); diff != "" {
		t.Errorf("second alias mismatch (-want +got):\n%s", diff)
	}

	server.mu.RLock()
	ws := server.workspace
	server.mu.RUnlock()

	cases := []struct {
		name string
		line uint32
		col  uint32
		end  uint32
	}{
		{name: "first", line: 3, col: 1, end: 6},
		{name: "second", line: 4, col: 4, end: 10},
		{name: "third", line: 5, col: 14, end: 19},
		{name: "continued", line: 7, col: 4, end: 13},
	}
	for _, tc := range cases {
		gotDef := ws.FindDefinitionInFile(tc.name, utilsPath)
		wantDef := &protocol.Location{
			Uri:   expectedURI,
			Range: lineRange(tc.line, tc.col, tc.end),
		}
		if diff := cmp.Diff(wantDef, gotDef); diff != "" {
			t.Errorf("%s mismatch (-want +got):\n%s", tc.name, diff)
		}
	}
}

func TestDefinitionOpenLoadTarget(t *testing.T) {
	s, root := newWorkspaceServer(t, map[string]string{
		"my lib.bzl": "answer = 42\n",
	})

	main := pathToURI(filepath.Join(root, "main.bzl"))
	origTarget := pathToURI(filepath.Join(root, "my lib.bzl"))
	target := origTarget

	openDoc(s, main, dedent(`
		load(':my lib.bzl', alias = 'answer')
		x = alias
	`))

	check := func(stage string, want *protocol.Range) {
		t.Helper()

		req := prepareDefinitionRequest(t, s, main, 1, 5)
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

		wantLocs := []protocol.Location{
			{Uri: target, Range: *want},
		}
		gotLocs, ok := got.([]protocol.Location)
		if !ok {
			t.Errorf("%s: got %T (%+v), want []protocol.Location", stage, got, got)
			return
		}
		if diff := cmp.Diff(wantLocs, gotLocs); diff != "" {
			t.Errorf("%s mismatch (-want +got):\n%s", stage, diff)
		}
	}

	disk := lineRange(0, 0, 6)
	check("disk", &disk)

	openDoc(s, target, "\nlabel = \"💡\"; answer = 42\n")
	openRange := lineRange(1, 14, 20)
	check("open", &openRange)

	replaceWorkspaceDoc(t, s, target, 2, "renamed = 42\n")
	check("removed", nil)

	replaceWorkspaceDoc(t, s, target, 3, "def answer(")
	check("incomplete", nil)

	restoredSrc := "\n\n" + dedent(`
		def answer():
		    pass
	`)
	replaceWorkspaceDoc(t, s, target, 4, restoredSrc)
	restoredRange := lineRange(2, 4, 10)
	check("restored", &restoredRange)

	sendDidClose(t, s, origTarget)
	check("discarded", &disk)

	// Equivalent file URIs may differ from the index's serialization.
	target = strings.Replace(target, "file://", "file://localhost", 1)
	target = strings.Replace(target, "/my%20lib.bzl", "/pkg/../my%20lib.bzl", 1)
	openDoc(s, target, dedent(`
		answer = 1
		answer = 2
	`))
	check("ambiguous", nil)

	replaceWorkspaceDoc(t, s, target, 2, "\nanswer = 2\n")
	altRange := lineRange(1, 0, 6)
	check("alternate URI", &altRange)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cancelledReq := prepareDefinitionRequest(t, s, main, 1, 5)
	result, err := s.Handle(ctx, cancelledReq)
	assertResponseErrorCode(t, result, err, CodeRequestCancelled)

	openDoc(s, origTarget, "answer = 3\n")
	check("conflicting buffers", nil)
	sendDidClose(t, s, origTarget)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 50 {
			openDoc(s, target, "answer = 0\n")
			openDoc(s, target, "\nanswer = 1\n")
		}
	}()

	rawParams, err := json.Marshal(definitionParams(main, 1, 5))
	if err != nil {
		t.Fatal(err)
	}
	for range 50 {
		req := &Request{
			Method: "textDocument/definition",
			ID:     rawID(3),
			Params: rawParams,
		}
		got, err := s.Handle(t.Context(), req)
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

	openDoc(s, main, dedent(`
		load('../outside.bzl', alias = 'answer')
		x = alias
	`))
	openDoc(s, pathToURI(filepath.Join(root, "..", "outside.bzl")), "answer = 1\n")
	check("outside workspace", nil)
}

func TestSavedWorkspaceDeclarations(t *testing.T) {
	s, root := newWorkspaceServer(t, map[string]string{
		"defs.bzl": dedent(`
			answer = 1
			old = 0
		`),
		"other.bzl": "answer = 2\n",
	})

	path := filepath.Join(root, "defs.bzl")
	uri := pathToURI(path)
	main := pathToURI(filepath.Join(root, "main.bzl"))
	openDoc(s, main, dedent(`
		load(':defs.bzl', 'answer')
		x = answer
	`))

	save := func(content string, includeText bool) {
		t.Helper()

		openDoc(s, uri, content)
		createTestFile(t, root, "defs.bzl", content)
		var text *string
		if includeText {
			text = &content
		}
		sendDidSave(t, s, uri, text)
		sendDidClose(t, s, uri)
	}

	ws := s.workspace
	old := ws.FindDefinitionInFile("answer", path)
	if old == nil {
		t.Fatal("missing initial definition")
	}
	before := *old

	savedSource := "\n\n" + dedent(`
		def answer():
		    pass
		new_name = 1
	`)
	wantSaved := []protocol.Location{
		{Uri: uri, Range: lineRange(2, 4, 10)},
	}

	for _, includeText := range []bool{true, false} {
		save(savedSource, includeText)

		got := definitionLocations(t, s, main, 1, 5)
		if diff := cmp.Diff(wantSaved, got); diff != "" {
			t.Errorf("saved target mismatch (-want +got):\n%s", diff)
		}
		if len(ws.Search("old")) != 0 || len(ws.Search("new_name")) != 1 || len(ws.Search("answer")) != 2 {
			t.Errorf("stale or duplicate exports: %+v", ws.Search("answer"))
		}
		if diff := cmp.Diff(before, *old); diff != "" {
			t.Errorf("previous result mutated (-want +got):\n%s", diff)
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
	sendDidSave(t, s, uri, ptrString(""))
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
	cases := []struct {
		name     string
		initial  bool
		change   string
		local    bool
		modified bool
	}{
		{name: "target deleted", change: "delete", modified: true},
		{name: "other deleted", change: "delete-other"},
		{name: "target edited", initial: true, change: "edit", modified: true},
		{name: "target reopened", initial: true, change: "reopen", modified: true},
		{name: "target opened", change: "open", modified: true},
		{name: "target saved and closed", change: "saveclose", modified: true},
		{name: "target opened and discarded", change: "discard"},
		{name: "alias opened", initial: true, change: "alias", modified: true},
		{name: "unrelated edit", initial: true, change: "unrelated"},
		{name: "local definition", initial: true, change: "edit", local: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, root := newWorkspaceServer(t, map[string]string{
				"my lib.bzl": "answer = 1\n",
			})

			main := pathToURI(filepath.Join(root, "main.bzl"))
			target := pathToURI(filepath.Join(root, "my lib.bzl"))
			content := dedent(`
				load(':my lib.bzl', 'answer')
				x = answer
			`)
			if tc.local {
				content = dedent(`
					answer = 1
					x = answer
				`)
			}

			openDoc(s, main, content)
			if tc.initial {
				openDoc(s, target, "answer = 1\n")
			}

			req := prepareDefinitionRequest(t, s, main, 1, 5)

			switch tc.change {
			case "delete", "delete-other":
				uri := target
				if tc.change == "delete-other" {
					uri = pathToURI(filepath.Join(root, "other.bzl"))
				}
				handleWatchedChanges(t, s, watchedFileChange{URI: uri, Type: 3})
			case "edit":
				replaceWorkspaceDoc(t, s, target, 2, "\nanswer = 2\n")
			case "reopen":
				sendDidClose(t, s, target)
				openDoc(s, target, "answer = 1\n")
			case "open":
				openDoc(s, target, "\nanswer = 2\n")
			case "saveclose", "discard":
				openDoc(s, target, "\nanswer = 2\n")
				if tc.change == "saveclose" {
					sendDidSave(t, s, target, nil)
				}
				sendDidClose(t, s, target)
			case "alias":
				openDoc(s, strings.Replace(target, "file://", "file://localhost", 1), "answer = 2\n")
			case "unrelated":
				openDoc(s, pathToURI(filepath.Join(root, "other.bzl")), "other = 1\n")
			}

			got, err := s.Handle(t.Context(), req)
			if tc.modified {
				assertResponseErrorCode(t, got, err, CodeContentModified)
			} else if err != nil || got == nil {
				t.Fatalf("got %v, %v; want definition", got, err)
			}
		})
	}
}

func TestDefinitionBeforeCallerOpened(t *testing.T) {
	s := NewServer(nil)
	s.initialized = true

	req := prepareDefinitionRequest(t, s, "file:///later.bzl", 1, 5)
	openDoc(s, "file:///later.bzl", dedent(`
		answer = 1
		x = answer
	`))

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
	openDoc(s, main, dedent(`
		load(':my lib.bzl', 'answer')
		x = answer
	`))
	createTestFile(t, root, "other.bzl", "answer = 0\n")
	s.buildWorkspaceIndexSync()
	w := s.workspace

	notify := func(uri string, kinds ...int) {
		t.Helper()

		changes := make([]watchedFileChange, 0, len(kinds))
		for _, kind := range kinds {
			changes = append(changes, watchedFileChange{URI: uri, Type: kind})
		}
		sendWatchedChanges(t, s, changes...)
	}
	query := func() *Request {
		t.Helper()
		return prepareDefinitionRequest(t, s, main, 1, 5)
	}
	check := func(req *Request, line uint32) {
		t.Helper()

		got, err := s.Handle(t.Context(), req)
		if err != nil {
			t.Errorf("want answer at %s line %d, got error %v", uri, line, err)
			return
		}
		gotLocs, ok := got.([]protocol.Location)
		if !ok {
			t.Errorf("want []protocol.Location, got %T (%+v)", got, got)
			return
		}
		wantLocs := []protocol.Location{
			{Uri: uri, Range: lineRange(line, 0, 6)},
		}
		if diff := cmp.Diff(wantLocs, gotLocs); diff != "" {
			t.Errorf("definition mismatch (-want +got):\n%s", diff)
		}
	}

	createTestFile(t, root, "my lib.bzl", "answer = 1\n")
	notify(uri, 1)
	check(query(), 0)

	stale := query()
	createTestFile(t, root, "my lib.bzl", "\nanswer = 2\n")
	notify(uri, 2)
	got, err := s.Handle(t.Context(), stale)
	assertResponseErrorCode(t, got, err, CodeContentModified)
	check(query(), 1)

	openDoc(s, uri, "\n\nanswer = 3\n")
	live := query()
	createTestFile(t, root, "my lib.bzl", "\n\n\nanswer = 4\n")
	notify(uri, 3, 1, 2)
	check(live, 2)

	sendDidClose(t, s, uri)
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
		handleWatchedChanges(t, s, watchedFileChange{URI: pathToURI(path), Type: 2})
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
	s, root := newWorkspaceServer(t, nil)
	w := s.workspace

	keep := filepath.Join(root, "keep.bzl")
	createTestFile(t, root, "keep.bzl", "keep = 1\n")
	s.indexSavedDocument(pathToURI(keep), "keep = 1\n")

	changes := make([]watchedFileChange, 0, 20000)
	for i := range 10000 {
		uri := pathToURI(filepath.Join(root, strconv.Itoa(i)+".bzl"))
		for _, kind := range []int{1, 3} {
			changes = append(changes, watchedFileChange{URI: uri, Type: kind})
		}
	}

	handleWatchedChanges(t, s, changes...)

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

	check := func(writes uint64, deletes int, events ...watchedFileChange) {
		t.Helper()

		before := w.snapshot()
		handleWatchedChanges(t, s, events...)
		after := w.snapshot()

		n := 0
		for d := before.deletions; d != after.deletions; d = d.next {
			n++
		}
		if got := after.generation - before.generation; got != writes || n != deletes {
			t.Errorf("%v produced %d publications and %d deletions, want %d and %d", events, got, n, writes, deletes)
		}
	}

	ev := func(uri string, kind int) watchedFileChange {
		return watchedFileChange{URI: uri, Type: kind}
	}

	check(1, 0, ev(a, 1), ev(a, 1))
	check(1, 0, ev(a, 2), ev(a, 2))
	check(1, 0, ev(a, 1), ev(a, 2))
	check(0, 1, ev(a, 3), ev(a, 3))
	check(0, 1, ev(a, 3))
	check(2, 0, ev(a, 2), ev(b, 2))
	check(1, 2, ev(a, 3), ev(a, 1), ev(a, 3))
}

func TestWorkspaceScanCancellation(t *testing.T) {
	root := t.TempDir()
	createTestFile(t, root, "one.bzl", dedent(`
		def example():
		    pass
	`))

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
	return func() bool {
		close(p.detached)
		return true
	}
}

func TestInitializedScanCancelledByShutdown(t *testing.T) {
	root := t.TempDir()
	createTestFile(t, root, "sample.bzl", dedent(`
		def sample():
		    pass
	`))

	server := NewServer(nil)
	server.rootURI = pathToURI(root)
	parent := &lifecycleParent{
		Context:  context.Background(),
		done:     make(chan struct{}),
		detached: make(chan struct{}),
	}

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
	writeFiles(t, root, map[string]string{
		"BUILD.bazel":      "",
		name:               "root = 1\n",
		"pkg/" + name:      "def unfinished(",
		"pkg/dir/file.bzl": "",
	})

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

		result, err := lspCall(t, s, "textDocument/definition", definitionParams(caller, uint32(line), uint32(col)))
		if err != nil {
			t.Fatal(err)
		}
		if want == "" {
			if result != nil {
				t.Errorf("at %d,%d got %+v, want no target", line, col, result)
			}
			return
		}

		gotLocs, ok := result.([]protocol.Location)
		if !ok {
			t.Errorf("at %d,%d got %T (%+v), want []protocol.Location", line, col, result, result)
			return
		}
		wantLocs := []protocol.Location{
			{Uri: want},
		}
		if diff := cmp.Diff(wantLocs, gotLocs); diff != "" {
			t.Errorf("at %d,%d mismatch (-want +got):\n%s", line, col, diff)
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

	req := prepareDefinitionRequest(t, s, caller, 0, 8)
	openDoc(s, target, "x = 2\n")

	got, err := s.Handle(t.Context(), req)
	assertResponseErrorCode(t, got, err, CodeContentModified)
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
