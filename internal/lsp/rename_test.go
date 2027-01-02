package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/dialects"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func TestRenameRefusesUnverifiedExports(t *testing.T) {
	for _, tc := range []struct {
		code, name string
		pos        protocol.Position
	}{
		{"def macro(name):\n    return name\n", "other", protocol.Position{Line: 0, Character: 5}},
		{"def macro(name):\n    return name\n", "label", protocol.Position{Line: 0, Character: 11}},
		{"def macro(name):\n    return name\n", "_macro", protocol.Position{Line: 0, Character: 5}},
	} {
		server := NewServer(nil)
		openDoc(server, "file:///defs.bzl", tc.code)
		openDoc(server, "file:///use.bzl", "load(\":defs.bzl\", alias = \"macro\")\n")
		params, _ := json.Marshal(protocol.RenameParams{TextDocument: protocol.TextDocumentIdentifier{Uri: "file:///defs.bzl"}, Position: tc.pos, NewName: tc.name})
		_, err := server.handleRename(context.Background(), params)
		if err == nil || !strings.Contains(err.Error(), "use.bzl") {
			t.Fatalf("expected refusal naming importer: %v", err)
		}
	}
}

func TestRenameRefusesWhenWorkspaceUnavailable(t *testing.T) {
	server := NewServer(nil)
	openDoc(server, "file:///defs.bzl", "def macro(name):\n    return name\n")
	params, _ := json.Marshal(protocol.RenameParams{TextDocument: protocol.TextDocumentIdentifier{Uri: "file:///defs.bzl"}, Position: protocol.Position{Line: 0, Character: 5}, NewName: "other"})
	if _, err := server.handleRename(context.Background(), params); err == nil {
		t.Fatal("expected refusal without workspace coverage")
	}
}

func TestRenameNamesUnresolvableOpenImporter(t *testing.T) {
	server := NewServer(nil)
	openDoc(server, "file:///defs.bzl", "def macro(name):\n    return name\n")
	openDoc(server, "file:///use.bzl", "load(\"@unknown//:defs.bzl\", alias = \"macro\")\n")
	params, _ := json.Marshal(protocol.RenameParams{TextDocument: protocol.TextDocumentIdentifier{Uri: "file:///defs.bzl"}, Position: protocol.Position{Line: 0, Character: 5}, NewName: "other"})
	if _, err := server.handleRename(context.Background(), params); err == nil || !strings.Contains(err.Error(), "use.bzl") {
		t.Fatalf("expected refusal naming unresolved possible importer: %v", err)
	}
}

func TestRenameNamesIndexedDiskImporter(t *testing.T) {
	root := t.TempDir()
	defs := filepath.Join(root, "defs.bzl")
	use := filepath.Join(root, "use.bzl")
	if err := os.WriteFile(use, []byte("load(\"//:defs.bzl\", local = \"macro\")\n"), 0644); err != nil {
		t.Fatal(err)
	}
	s := NewServer(nil)
	s.rootURI = pathToURI(root)
	s.workspace = NewWorkspaceIndex(root)
	s.workspace.publishFile(use, nil, nil)
	uri := pathToURI(defs)
	openDoc(s, uri, "def macro(name):\n    return name\n")
	params, _ := json.Marshal(protocol.RenameParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}, Position: protocol.Position{Line: 0, Character: 5}, NewName: "other"})
	if _, err := s.handleRename(context.Background(), params); err == nil || !strings.Contains(err.Error(), "use.bzl") {
		t.Fatalf("expected refusal naming indexed importer: %v", err)
	}
}

// The index also lists links to files outside the workspace. Rename must not
// read those.
func TestRenameIgnoresImporterLinkedFromOutside(t *testing.T) {
	outside, root := t.TempDir(), t.TempDir()
	const load = "load(\"//:defs.bzl\", local = \"macro\")\n"
	createTestFile(t, outside, "outside.bzl", load)
	createTestFile(t, root, "use.bzl", load)
	if err := os.Symlink(filepath.Join(outside, "outside.bzl"), filepath.Join(root, "link.bzl")); err != nil {
		t.Skip(err)
	}
	s := openFolders(t, pathToURI(root))
	importers := s.knownRenameImporters(t.Context(), filepath.Join(root, "defs.bzl"), "macro")
	if want := []string{filepath.Join(root, "use.bzl")}; !slices.Equal(importers, want) {
		t.Errorf("importers = %v, want %v", importers, want)
	}
}

func TestRename_Variable(t *testing.T) {
	server := NewServer(nil)
	initializeServer(t, server)

	// Code with a local variable used multiple times
	code := `_x = 10
y = _x + 5
z = _x * 2
`
	openDocument(t, server, "file:///test.star", code)

	// Rename 'x' to 'value' at line 0, char 0
	renameParams, _ := json.Marshal(protocol.RenameParams{

		TextDocument: protocol.TextDocumentIdentifier{
			Uri: "file:///test.star"},
		Position: protocol.Position{Line: 0, Character: 0},
		NewName:  "value",
	})

	result, err := server.Handle(context.Background(), &Request{
		Method: "textDocument/rename",
		ID:     rawID(1),
		Params: renameParams,
	})

	if err != nil {
		t.Fatalf("rename failed: %v", err)
	}

	workspaceEdit, ok := result.(*protocol.WorkspaceEdit)
	if !ok {
		t.Fatalf("result is not *WorkspaceEdit: %T", result)
	}

	edits := workspaceEdit.Changes["file:///test.star"]
	if len(edits) != 3 {
		t.Errorf("expected 3 edits, got %d", len(edits))
		for i, e := range edits {
			t.Logf("edit %d: line %d, char %d-%d, text=%q", i, e.Range.Start.Line, e.Range.Start.Character, e.Range.End.Character, e.NewText)
		}
	}

	// All edits should change to 'value'
	for _, e := range edits {
		if e.NewText != "value" {
			t.Errorf("expected NewText=%q, got %q", "value", e.NewText)
		}
	}
}

func TestRename_Function(t *testing.T) {
	server := NewServer(nil)
	initializeServer(t, server)

	// Code with a function definition and multiple calls
	code := `def _my_func(arg1, arg2):
    result = arg1 + arg2
    return result

x = _my_func(1, 2)
y = _my_func(3, 4)
`
	openDocument(t, server, "file:///test.star", code)

	// Rename 'my_func' to 'add_numbers' at function definition line 0
	renameParams, _ := json.Marshal(protocol.RenameParams{

		TextDocument: protocol.TextDocumentIdentifier{
			Uri: "file:///test.star"},
		Position: protocol.Position{Line: 0, Character: 5}, // on 'my_func'
		NewName:  "add_numbers",
	})

	result, err := server.Handle(context.Background(), &Request{
		Method: "textDocument/rename",
		ID:     rawID(1),
		Params: renameParams,
	})

	if err != nil {
		t.Fatalf("rename failed: %v", err)
	}

	workspaceEdit, ok := result.(*protocol.WorkspaceEdit)
	if !ok {
		t.Fatalf("result is not *WorkspaceEdit: %T", result)
	}

	edits := workspaceEdit.Changes["file:///test.star"]
	// Should rename: def line + 2 call sites = 3 edits
	if len(edits) != 3 {
		t.Errorf("expected 3 edits (1 def + 2 calls), got %d", len(edits))
		for i, e := range edits {
			t.Logf("edit %d: line %d, char %d-%d, text=%q", i, e.Range.Start.Line, e.Range.Start.Character, e.Range.End.Character, e.NewText)
		}
	}

	// All edits should change to 'add_numbers'
	for _, e := range edits {
		if e.NewText != "add_numbers" {
			t.Errorf("expected NewText=%q, got %q", "add_numbers", e.NewText)
		}
	}
}

func TestRename_Parameter(t *testing.T) {
	server := NewServer(nil)
	initializeServer(t, server)

	// Code with a function parameter used in the body
	code := `def outer():
    def greet(name):
        message = "Hello, " + name
        return message
    return greet("world")
`
	openDocument(t, server, "file:///test.star", code)

	// Rename 'name' parameter to 'person' at line 0
	renameParams, _ := json.Marshal(protocol.RenameParams{

		TextDocument: protocol.TextDocumentIdentifier{
			Uri: "file:///test.star"},
		Position: protocol.Position{Line: 1, Character: 15}, // on 'name' parameter
		NewName:  "person",
	})

	result, err := server.Handle(context.Background(), &Request{
		Method: "textDocument/rename",
		ID:     rawID(1),
		Params: renameParams,
	})

	if err != nil {
		t.Fatalf("rename failed: %v", err)
	}

	workspaceEdit, ok := result.(*protocol.WorkspaceEdit)
	if !ok {
		t.Fatalf("result is not *WorkspaceEdit: %T", result)
	}

	edits := workspaceEdit.Changes["file:///test.star"]
	// Should rename: parameter def + 1 usage in body = 2 edits
	if len(edits) != 2 {
		t.Errorf("expected 2 edits (param + usage), got %d", len(edits))
		for i, e := range edits {
			t.Logf("edit %d: line %d, char %d-%d, text=%q", i, e.Range.Start.Line, e.Range.Start.Character, e.Range.End.Character, e.NewText)
		}
	}

	// All edits should change to 'person'
	for _, e := range edits {
		if e.NewText != "person" {
			t.Errorf("expected NewText=%q, got %q", "person", e.NewText)
		}
	}
}

func TestPrepareRename_Valid(t *testing.T) {
	server := NewServer(nil)
	initializeServer(t, server)

	code := `my_variable = 42
`
	openDocument(t, server, "file:///test.star", code)

	// Prepare rename on valid identifier
	prepareParams, _ := json.Marshal(protocol.PrepareRenameParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{

		TextDocument: protocol.TextDocumentIdentifier{
			Uri: "file:///test.star"},
		Position: protocol.Position{Line: 0, Character: 5}, // on 'my_variable'
	}})

	result, err := server.Handle(context.Background(), &Request{
		Method: "textDocument/prepareRename",
		ID:     rawID(1),
		Params: prepareParams,
	})

	if err != nil {
		t.Fatalf("prepareRename failed: %v", err)
	}

	// Should return a Range indicating the symbol can be renamed
	rangeResult, ok := result.(*protocol.Range)
	if !ok {
		t.Fatalf("result is not *Range: %T", result)
	}

	// The range should cover 'my_variable' (chars 0-11)
	if rangeResult.Start.Line != 0 {
		t.Errorf("expected start line 0, got %d", rangeResult.Start.Line)
	}
	if rangeResult.Start.Character != 0 {
		t.Errorf("expected start char 0, got %d", rangeResult.Start.Character)
	}
	if rangeResult.End.Character != 11 {
		t.Errorf("expected end char 11, got %d", rangeResult.End.Character)
	}
}

func TestPrepareRename_Invalid_Keyword(t *testing.T) {
	server := NewServer(nil)
	initializeServer(t, server)

	code := `def my_func():
    return None
`
	openDocument(t, server, "file:///test.star", code)

	// Prepare rename on 'def' keyword - should return nil
	prepareParams, _ := json.Marshal(protocol.PrepareRenameParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{

		TextDocument: protocol.TextDocumentIdentifier{
			Uri: "file:///test.star"},
		Position: protocol.Position{Line: 0, Character: 1}, // on 'def'
	}})

	result, err := server.Handle(context.Background(), &Request{
		Method: "textDocument/prepareRename",
		ID:     rawID(1),
		Params: prepareParams,
	})

	if err != nil {
		t.Fatalf("prepareRename failed: %v", err)
	}

	// Should return nil for keywords (can't rename)
	if result != nil {
		t.Errorf("expected nil for keyword, got %T", result)
	}
}

func TestPrepareRename_Invalid_Builtin(t *testing.T) {
	server := NewServer(nil)
	initializeServer(t, server)

	code := `x = len([1, 2, 3])
`
	openDocument(t, server, "file:///test.star", code)

	// Prepare rename on 'len' builtin - should return nil
	prepareParams, _ := json.Marshal(protocol.PrepareRenameParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{

		TextDocument: protocol.TextDocumentIdentifier{
			Uri: "file:///test.star"},
		Position: protocol.Position{Line: 0, Character: 5}, // on 'len'
	}})

	result, err := server.Handle(context.Background(), &Request{
		Method: "textDocument/prepareRename",
		ID:     rawID(1),
		Params: prepareParams,
	})

	if err != nil {
		t.Fatalf("prepareRename failed: %v", err)
	}

	// Should return nil for builtins (can't rename)
	if result != nil {
		t.Errorf("expected nil for builtin, got %T", result)
	}
}

func TestRename_InitializeCapability(t *testing.T) {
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

	// Check that RenameProvider is advertised
	renameProvider := capabilities["renameProvider"]
	if renameProvider == nil {
		t.Fatal("RenameProvider capability should be set")
	}

	// It should be a *protocol.RenameOptions with PrepareProvider=true
	// Marshal and unmarshal to check
	renameBytes, _ := json.Marshal(renameProvider)
	var renameOpts protocol.RenameOptions
	if err := json.Unmarshal(renameBytes, &renameOpts); err != nil {
		t.Fatalf("failed to unmarshal RenameOptions: %v", err)
	}

	if !renameOpts.PrepareProvider {
		t.Error("RenameOptions.PrepareProvider should be true")
	}
}

func TestRename_NoDocument(t *testing.T) {
	server := NewServer(nil)
	initializeServer(t, server)

	// Rename on non-existent document
	renameParams, _ := json.Marshal(protocol.RenameParams{

		TextDocument: protocol.TextDocumentIdentifier{
			Uri: "file:///nonexistent.star"},
		Position: protocol.Position{Line: 0, Character: 0},
		NewName:  "newname",
	})

	result, err := server.Handle(context.Background(), &Request{
		Method: "textDocument/rename",
		ID:     rawID(1),
		Params: renameParams,
	})

	if err != nil {
		t.Fatalf("rename failed: %v", err)
	}

	// Should return nil for non-existent document
	if result != nil {
		t.Errorf("expected nil for non-existent document, got %T", result)
	}
}

func TestRename_EmptyPosition(t *testing.T) {
	server := NewServer(nil)
	initializeServer(t, server)

	code := `x = 10
`
	openDocument(t, server, "file:///test.star", code)

	// Rename at a position with no word (e.g., on '=')
	renameParams, _ := json.Marshal(protocol.RenameParams{

		TextDocument: protocol.TextDocumentIdentifier{
			Uri: "file:///test.star"},
		Position: protocol.Position{Line: 0, Character: 2}, // on '='
		NewName:  "newname",
	})

	result, err := server.Handle(context.Background(), &Request{
		Method: "textDocument/rename",
		ID:     rawID(1),
		Params: renameParams,
	})

	if err != nil {
		t.Fatalf("rename failed: %v", err)
	}

	// Should return nil when cursor is not on a word
	if result != nil {
		t.Errorf("expected nil for empty position, got %T", result)
	}
}

// Helper functions

func initializeServer(t *testing.T, server *Server) {
	t.Helper()

	initParams, _ := json.Marshal(protocol.InitializeParams{})
	_, err := server.Handle(context.Background(), &Request{
		Method: "initialize",
		ID:     rawID(1),
		Params: initParams,
	})
	if err != nil {
		t.Fatalf("initialize failed: %v", err)
	}

	_, err = server.Handle(context.Background(), &Request{
		Method: "initialized",
		Params: json.RawMessage("{}"),
	})
	if err != nil {
		t.Fatalf("initialized failed: %v", err)
	}
}

func openDocument(t *testing.T, server *Server, uri, content string) {
	t.Helper()

	openParams, _ := json.Marshal(protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			Uri:        string(uri),
			LanguageId: "starlark",
			Version:    1,
			Text:       content,
		},
	})
	_, err := server.Handle(context.Background(), &Request{
		Method: "textDocument/didOpen",
		Params: openParams,
	})
	if err != nil {
		t.Fatalf("didOpen failed: %v", err)
	}
}

func TestPrepareRenameSyntaxAndBindingRegression(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		line, col     uint32
		want          bool
	}{
		{"invalid syntax", "value = 1\nbroken = (\n", 0, 1, false},
		{"number", "value = 123\n", 0, 9, false},
		{"comment", "value = 1 # value\n", 0, 13, false},
		{"string", "value = \"value\"\n", 0, 10, false},
		{"attribute", "value = obj.value\n", 0, 13, false},
		{"reserved", "class = 1\n", 0, 1, false},
		{"shadow builtin", "def f(list):\n    return list\n", 0, 7, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := NewServer(nil)
			uri := "file:///test.bzl"
			server.documents[uri] = &Document{URI: uri, Content: tc.content}
			params, _ := json.Marshal(protocol.PrepareRenameParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}, Position: protocol.Position{Line: tc.line, Character: tc.col}}})
			result, err := server.handlePrepareRename(context.Background(), params)
			if err != nil || (result != nil) != tc.want {
				t.Errorf("got %v, %v; want present %v", result, err, tc.want)
			}
		})
	}
}

func TestRenameShadowedBuiltinUsesClassifier(t *testing.T) {
	server := NewServer(nil)
	calls := 0
	server.classifier = classifier.ClassifierFunc(func(path string) (classifier.Classification, error) {
		calls++
		return classifier.Classification{FileKind: filekind.KindBzl}, nil
	})
	uri := "file:///test.bzl"
	server.documents[uri] = &Document{URI: uri, Content: "def f():\n    list = []\n    return list\n"}
	pos := protocol.Position{Line: 1, Character: 5}
	prepare, _ := json.Marshal(protocol.PrepareRenameParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}, Position: pos}})
	got, err := server.handlePrepareRename(context.Background(), prepare)
	if err != nil || got == nil || calls != 1 {
		t.Fatalf("prepare: %v %v, classifier calls %d", got, err, calls)
	}
	rename, _ := json.Marshal(protocol.RenameParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}, Position: pos, NewName: "items"})
	got, err = server.handleRename(context.Background(), rename)
	if err != nil || got == nil || calls < 2 {
		t.Fatalf("rename: %v %v, classifier calls %d", got, err, calls)
	}
	edits := got.(*protocol.WorkspaceEdit).Changes[uri]
	if len(edits) != 2 {
		t.Fatalf("expected parameter and reference edits, got %+v", edits)
	}
}

// renameAtCursor sends textDocument/rename for the single "|" in src, through
// the handler, and returns the document with the edits applied.
func renameAtCursor(t *testing.T, src, newName string) (string, error) {
	t.Helper()
	offset := strings.Index(src, "|")
	src = strings.Replace(src, "|", "", 1)
	s := NewServer(nil)
	uri := "file:///ws/a.bzl"
	openDoc(s, uri, src)
	line, col := offsetToPosition(src, offset)
	params, err := json.Marshal(protocol.RenameParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
		Position:     protocol.Position{Line: line, Character: col},
		NewName:      newName,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.handleRename(context.Background(), params)
	if err != nil || result == nil {
		return "", err
	}
	return applyEdits(t, src, result.(*protocol.WorkspaceEdit).Changes[uri]), nil
}

const renameLocalSource = "def f():\n    |x = 1\n    return x\n"

// The handler must refuse the name itself: an accepted one would be written
// into the file, which then no longer parses.
func TestRenameHandlerRejectsInvalidNewNames(t *testing.T) {
	for _, name := range []string{"", "1a", "a-b", "a b", "def", "None", "class"} {
		got, err := renameAtCursor(t, renameLocalSource, name)
		var re *ResponseError
		if !errors.As(err, &re) || re.Code != CodeInvalidParams {
			t.Errorf("NewName %q: got %q, err = %v, want InvalidParams", name, got, err)
		}
	}
}

// Digits are legal after the first rune, including in the second position.
func TestRenameAcceptsDigitsInNewName(t *testing.T) {
	for _, name := range []string{"a1", "_1", "a0", "x9y", "é2"} {
		got, err := renameAtCursor(t, renameLocalSource, name)
		if want := "def f():\n    " + name + " = 1\n    return " + name + "\n"; err != nil || got != want {
			t.Errorf("%q: got %q, %v", name, got, err)
		}
	}
}

// Neither a keyword argument of a call nor a use in another function collides
// with a new local name, so refusing these renames would be wrong.
func TestRenameAcceptsNameThatDoesNotCollide(t *testing.T) {
	for _, tc := range []struct{ name, src, newName, want string }{
		{
			"keyword argument is not a binding",
			"def f(g):\n    g(y = 1)\n    |x = 2\n    return x\n", "y",
			"def f(g):\n    g(y = 1)\n    y = 2\n    return y\n",
		},
		{
			"use in an unrelated function",
			"def f():\n    |x = 1\n    return x\n\ndef g():\n    print(1)\n", "print",
			"def f():\n    print = 1\n    return print\n\ndef g():\n    print(1)\n",
		},
	} {
		got, err := renameAtCursor(t, tc.src, tc.newName)
		if err != nil || got != tc.want {
			t.Errorf("%s: got %q, %v", tc.name, got, err)
		}
	}
}

// Bazel and Buck2 reserve assert, as the Starlark spec does. go.starlark.net does not,
// and test files of skytest use it.
func TestRenameToAssertDependsOnTheDialect(t *testing.T) {
	for _, tc := range []struct {
		dialect, file string
		refused       bool
	}{
		{"", "b.bzl", true},
		{"", "BUILD.bazel", true},
		{"", "MODULE.bazel", true},
		{"", "BUCK", true},
		{"buck2", "b.bzl", true},
		{"", "b.star", false},
		{"", "b_test.star", false},
		{"", "Tiltfile", false},
	} {
		var c classifier.Classifier = classifier.NewDefaultClassifier()
		if tc.dialect != "" {
			c = classifier.ClassifierFunc(func(string) (classifier.Classification, error) {
				return classifier.Classification{
					Dialect:  tc.dialect,
					FileKind: filekind.KindBzl,
				}, nil
			})
		}
		s := NewServerWithDialect(nil, c, dialects.NewProvider())
		uri := "file:///ws/" + tc.file
		openDoc(s, uri, "[x for x in [1]]\n")
		params, err := json.Marshal(protocol.RenameParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Character: 1},
			NewName:      "assert",
		})
		if err != nil {
			t.Fatal(err)
		}

		got, err := s.handleRename(t.Context(), params)
		var response *ResponseError
		refused := errors.As(err, &response) && response.Code == CodeInvalidParams
		if refused != tc.refused || (!refused && (err != nil || got == nil)) {
			t.Errorf("%s %s: %v, %v, want refused %v", tc.dialect, tc.file, got, err, tc.refused)
		}
	}
}

func TestIsValidIdentifier_StarlarkRules(t *testing.T) {
	for _, ok := range []string{"x", "_x", "π", "foo1", "été"} {
		if !isValidIdentifier(ok) {
			t.Errorf("%q should be valid", ok)
		}
	}
	for _, bad := range []string{"", "1x", "a-b", "a b", "is", "class", "async", "yield", "import", "def"} {
		if isValidIdentifier(bad) {
			t.Errorf("%q should be rejected", bad)
		}
	}
}

func TestRename_ParameterRenamesKeywordArgs(t *testing.T) {
	code := `def f(name):
    return name

f(name = 1)
f(name=2)
g(name=3)
`
	uri := "file:///rename.star"
	we, err := doRename(t, code, 0, 7, "label")
	if err != nil {
		t.Fatal(err)
	}
	lines := map[uint32]bool{}
	for _, e := range we.Changes[uri] {
		lines[e.Range.Start.Line] = true
	}
	// def line, return line, and both f(...) calls; g(name=3) untouched.
	for _, l := range []uint32{0, 1, 3, 4} {
		if !lines[l] {
			t.Errorf("line %d not edited: %+v", l, we.Changes[uri])
		}
	}
	if lines[5] {
		t.Error("g(name=3) must not be edited")
	}
}

func doRename(t *testing.T, code string, line, char uint32, newName string) (*protocol.WorkspaceEdit, error) {
	t.Helper()

	// Exercise the binding-scoped edit engine independently of the handler's
	// workspace safety policy; dedicated handler tests cover that policy.
	if !isValidIdentifier(newName) || isKeyword(newName) {
		return nil, &ResponseError{Code: CodeInvalidParams, Message: "invalid identifier"}
	}

	kind := classify(NewServer(nil).classifier, "rename.star").FileKind
	file, err := parseStarlarkFile([]byte(code), "rename.star", kind)
	if err != nil {
		return nil, &ResponseError{Code: CodeRequestFailed, Message: err.Error()}
	}

	pos := protocol.Position{Line: line, Character: char}
	word, _ := getWordAndRangeAtPosition(code, int(line), int(char))
	names := indexNames(file)
	lines := newLineIndex(code)

	target, ok := targetAt(names, lines, word, pos)
	if !ok {
		message := "cursor is not on a binding"
		if isKeywordLabelAt(names, lines, word, pos) {
			message = "keyword argument"
		}
		return nil, &ResponseError{Code: CodeRequestFailed, Message: message}
	}
	if target.scope == nil {
		return nil, &ResponseError{Code: CodeRequestFailed, Message: "not defined in this file"}
	}

	edits, err := renameEdits(lines, names, target, newName)
	if err != nil {
		return nil, &ResponseError{Code: CodeRequestFailed, Message: err.Error()}
	}

	return &protocol.WorkspaceEdit{
		Changes: map[string][]protocol.TextEdit{"file:///rename.star": edits},
	}, nil
}

func TestRename_SkipsStringsCommentsKwargsAttributes(t *testing.T) {
	code := `name = 1
s = "name"
# name in a comment
f(name = name)
y = obj.name
z = name
`
	edit, err := doRename(t, code, 0, 1, "label")
	if err != nil {
		t.Fatal(err)
	}
	if edit == nil {
		t.Fatal("no edit")
	}

	var lines []uint32
	for _, e := range edit.Changes["file:///rename.star"] {
		lines = append(lines, e.Range.Start.Line)
		if e.Range.Start.Line == 3 && e.Range.Start.Character != 9 {
			t.Errorf("kwarg name edited: %+v", e.Range)
		}
	}

	want := []uint32{0, 3, 5}
	if diff := cmp.Diff(want, lines); diff != "" {
		t.Fatalf("edited lines mismatch (-want +got):\n%s", diff)
	}
}

func TestRename_ValidatesNewName(t *testing.T) {
	for _, bad := range []string{"", "1abc", "a-b", "a b", "def", "None", "x.y"} {
		_, err := doRename(t, "x = 1\n", 0, 0, bad)
		var re *ResponseError
		if !errors.As(err, &re) || re.Code != CodeInvalidParams {
			t.Errorf("NewName %q: err = %v, want InvalidParams", bad, err)
		}
	}

	if edit, err := doRename(t, "x = 1\n", 0, 0, "_ok9"); err != nil || edit == nil {
		t.Errorf("valid name rejected: %v", err)
	}
}

func TestRename_UTF16Positions(t *testing.T) {
	code := `s = '😀'; foo = 1
print(foo)
`
	edit, err := doRename(t, code, 0, 11, "bar") // 'foo' starts at UTF-16 col 10
	if err != nil || edit == nil {
		t.Fatalf("edit=%v err=%v", edit, err)
	}

	es := edit.Changes["file:///rename.star"]
	if len(es) != 2 || es[0].Range.Start.Character != 10 || es[0].Range.End.Character != 13 {
		t.Errorf("edits = %+v", es)
	}
}
