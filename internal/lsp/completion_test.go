package lsp

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
)

func TestCompletion_EmptyItemsJSON(t *testing.T) {
	for _, prefix := range []string{"zzzz", "json.zzzz", "unknown."} {
		t.Run(prefix, func(t *testing.T) {
			const uri = "file:///test.star"
			s := NewServer(nil)
			s.documents[uri] = &Document{URI: uri, Content: prefix}
			params, err := json.Marshal(protocol.CompletionParams{
				TextDocumentPositionParams: protocol.TextDocumentPositionParams{
					TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
					Position:     protocol.Position{Character: uint32(len(prefix))},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			result, err := s.handleCompletion(t.Context(), params)
			if err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			var list struct {
				Items json.RawMessage `json:"items"`
			}
			if err := json.Unmarshal(data, &list); err != nil {
				t.Fatal(err)
			}
			if string(list.Items) != "[]" {
				t.Fatalf("want empty items array, got %s", data)
			}
		})
	}
}

func TestCompletion_BuiltinFunctions(t *testing.T) {
	s := NewServer(nil)

	// Add a document to the server
	uri := string("file:///test.star")
	s.mu.Lock()
	s.initialized = true
	s.documents[uri] = &Document{
		URI:     uri,
		Version: 1,
		Content: "pri", // user typing "pri" expecting "print" completion
	}
	s.mu.Unlock()

	params := protocol.CompletionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 0, Character: 3},
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := s.handleCompletion(context.Background(), paramsJSON)
	if err != nil {
		t.Fatalf("handleCompletion() error = %v", err)
	}

	list, ok := result.(*protocol.CompletionList)
	if !ok {
		t.Fatalf("handleCompletion() returned %T, want *protocol.CompletionList", result)
	}

	// Should return completions for builtin functions starting with "pri"
	if len(list.Items) == 0 {
		t.Error("handleCompletion() returned 0 items, want completions for builtins like 'print'")
	}

	// Check for "print" in completions
	found := false
	for _, item := range list.Items {
		if item.Label == "print" {
			found = true
			break
		}
	}
	if !found {
		t.Error("handleCompletion() did not return 'print' builtin completion")
	}
}

func TestCompletion_BuiltinModules(t *testing.T) {
	// The bundled provider supplies modules; plain Starlark has none.
	s := newBundledServer()

	uri := string("file:///test.star")
	s.mu.Lock()
	s.initialized = true
	s.documents[uri] = &Document{
		URI:     uri,
		Version: 1,
		Content: "js", // user typing "js" expecting "json" module
	}
	s.mu.Unlock()

	params := protocol.CompletionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 0, Character: 2},
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := s.handleCompletion(context.Background(), paramsJSON)
	if err != nil {
		t.Fatalf("handleCompletion() error = %v", err)
	}

	list := result.(*protocol.CompletionList)

	// Should suggest "json" module
	found := false
	for _, item := range list.Items {
		if item.Label == "json" {
			found = true
			break
		}
	}
	if !found {
		t.Error("handleCompletion() did not return 'json' module completion")
	}
}

func TestCompletion_SclUniverse(t *testing.T) {
	for _, tc := range []struct {
		name, path, prefix, label string
		want                      bool
	}{
		{"core", "defs.scl", "le", "len", true},
		{"host", "defs.scl", "vis", "visibility", true},
		{"no json module", "defs.scl", "js", "json", false},
		{"no json member", "defs.scl", "json.de", "decode", false},
		{"bzl retains json", "defs.bzl", "js", "json", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newBundledServer()
			s.initialized = true
			uri := "file:///" + tc.path
			s.documents[uri] = &Document{URI: uri, Content: tc.prefix}
			params, err := json.Marshal(protocol.CompletionParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
				Position:     protocol.Position{Character: uint32(len(tc.prefix))},
			}})
			if err != nil {
				t.Fatal(err)
			}
			result, err := s.handleCompletion(t.Context(), params)
			if err != nil {
				t.Fatal(err)
			}
			list := result.(*protocol.CompletionList)
			found := false
			for _, item := range list.Items {
				if item.Label == tc.label {
					found = true
				}
			}
			if found != tc.want {
				t.Errorf("completion %q found=%v, want %v", tc.label, found, tc.want)
			}
		})
	}
}

func TestCompletion_ModuleMembers(t *testing.T) {
	// The bundled provider supplies modules; plain Starlark has none.
	s := newBundledServer()

	uri := string("file:///test.star")
	s.mu.Lock()
	s.initialized = true
	s.documents[uri] = &Document{
		URI:     uri,
		Version: 1,
		Content: "json.enc", // user typing "json.enc" expecting "json.encode"
	}
	s.mu.Unlock()

	params := protocol.CompletionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 0, Character: 8},
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := s.handleCompletion(context.Background(), paramsJSON)
	if err != nil {
		t.Fatalf("handleCompletion() error = %v", err)
	}

	list := result.(*protocol.CompletionList)

	// Should suggest "encode" after "json."
	found := false
	for _, item := range list.Items {
		if item.Label == "encode" {
			found = true
			break
		}
	}
	if !found {
		t.Error("handleCompletion() did not return 'encode' for json module member")
	}
}

func TestCompletion_LocalVariables(t *testing.T) {
	s := NewServer(nil)

	uri := string("file:///test.star")
	s.mu.Lock()
	s.initialized = true
	s.documents[uri] = &Document{
		URI:     uri,
		Version: 1,
		Content: "my_variable = 42\nmy_", // user typing "my_" expecting "my_variable"
	}
	s.mu.Unlock()

	params := protocol.CompletionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 1, Character: 3},
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := s.handleCompletion(context.Background(), paramsJSON)
	if err != nil {
		t.Fatalf("handleCompletion() error = %v", err)
	}

	list := result.(*protocol.CompletionList)

	// Should suggest "my_variable" from local scope
	found := false
	for _, item := range list.Items {
		if item.Label == "my_variable" {
			found = true
			break
		}
	}
	if !found {
		t.Error("handleCompletion() did not return 'my_variable' local variable completion")
	}
}

func TestCompletion_FunctionParameters(t *testing.T) {
	s := NewServer(nil)

	uri := string("file:///test.star")
	s.mu.Lock()
	s.initialized = true
	s.documents[uri] = &Document{
		URI:     uri,
		Version: 1,
		Content: "def foo(bar, baz):\n    ba", // user typing "ba" inside function
	}
	s.mu.Unlock()

	params := protocol.CompletionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 1, Character: 6},
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := s.handleCompletion(context.Background(), paramsJSON)
	if err != nil {
		t.Fatalf("handleCompletion() error = %v", err)
	}

	list := result.(*protocol.CompletionList)

	// Should suggest "bar" and "baz" parameters
	foundBar := false
	foundBaz := false
	for _, item := range list.Items {
		if item.Label == "bar" {
			foundBar = true
		}
		if item.Label == "baz" {
			foundBaz = true
		}
	}
	if !foundBar {
		t.Error("handleCompletion() did not return 'bar' parameter completion")
	}
	if !foundBaz {
		t.Error("handleCompletion() did not return 'baz' parameter completion")
	}
}

func TestCompletion_Keywords(t *testing.T) {
	s := NewServer(nil)

	uri := string("file:///test.star")
	s.mu.Lock()
	s.initialized = true
	s.documents[uri] = &Document{
		URI:     uri,
		Version: 1,
		Content: "de", // user typing "de" expecting "def"
	}
	s.mu.Unlock()

	params := protocol.CompletionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 0, Character: 2},
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := s.handleCompletion(context.Background(), paramsJSON)
	if err != nil {
		t.Fatalf("handleCompletion() error = %v", err)
	}

	list := result.(*protocol.CompletionList)

	// Should suggest "def" keyword
	found := false
	for _, item := range list.Items {
		if item.Label == "def" {
			found = true
			break
		}
	}
	if !found {
		t.Error("handleCompletion() did not return 'def' keyword completion")
	}
}

func TestCompletion_EmptyFile(t *testing.T) {
	s := NewServer(nil)

	uri := string("file:///test.star")
	s.mu.Lock()
	s.initialized = true
	s.documents[uri] = &Document{
		URI:     uri,
		Version: 1,
		Content: "", // empty file
	}
	s.mu.Unlock()

	params := protocol.CompletionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 0, Character: 0},
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := s.handleCompletion(context.Background(), paramsJSON)
	if err != nil {
		t.Fatalf("handleCompletion() error = %v", err)
	}

	list := result.(*protocol.CompletionList)

	// Empty file should still get builtins and keywords
	if len(list.Items) == 0 {
		t.Error("handleCompletion() returned 0 items for empty file, want builtins/keywords")
	}
}

func TestCompletion_ParametersInUnfinishedCode(t *testing.T) {
	const def = "def process(input_data, config):\n"
	input := []string{"input_data"}
	for _, tc := range []struct {
		name, source string // | marks the cursor
		want         []string
	}{
		{"expression", def + "    inp|", input},
		{"keyword prefix", def + "    in|", input},
		{"if header", def + "    if inp|", input},
		{"for header", def + "    for x in inp|", input},
		{"open call", def + "    y = foo(inp|", input},
		{"elif header", def + "    if config:\n        pass\n    elif inp|", input},
		{"nested brackets", def + "    y = foo([{\"a\": inp|", input},
		{"brackets in string and comment", def + "    s = \"([\"  # {\n    y = foo(inp|", input},
		{"code after cursor", def + "    if inp|\n    return config\n\ndef after():\n    pass\n", input},
		{"tab indented", "def process(input_data, config):\n\tif inp|", input},
		{"CRLF", "def process(input_data, config):\r\n    if inp|\r\n", input},
		{"nested function", "def outer(input_data):\n    def inner(input_size):\n        if inp|", []string{"input_size", "input_data"}},
		{"shadowed parameter", "def outer(input_data):\n    def inner(input_data):\n        if inp|", input},
		{"annotated and variadic", "def f(input_data: int = 1, *input_args, **input_kwargs):\n    if inp|", []string{"input_data", "input_args", "input_kwargs"}},
		{"comprehension", def + "    y = [i for i in inp|", input},
		{"return", def + "    return inp|", input},
		{"own parameter list", "def f(input_data, inp|", nil},
		{"mid-word in conditional", def + "    x = config if inp|ut_data else 1", input},
		{"mid-word in dict key", def + "    x = {\"a\": 1, inp|ut_data: 2}", input},
		{"conditional without else", def + "    x = config if inp|", input},
		{"dict key without value", def + "    x = {\"a\": 1, inp|", input},
		{"lambda default", "def f(input_data):\n    g = lambda a, b=inp|", input},
		{"nested parameter list", "def outer(input_data):\n    def inner(inp|", nil},
		{"lambda", "f = lambda input_data: foo(inp|", input},
		{"other function", "def f(input_data):\n    pass\n\ndef g(config):\n    if inp|", nil},
		{"own default", "def f(input_data, b=inp|", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, after, ok := strings.Cut(tc.source, "|")
			if !ok {
				t.Fatal("no cursor in source")
			}
			var got []string
			for _, item := range completeAt(t, NewServer(nil), "file:///test.star", before+after, before) {
				if item.Detail == "parameter" {
					got = append(got, item.Label)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("parameters = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCompletion_TopLevelSymbolsInUnfinishedCode(t *testing.T) {
	got := labels(complete(t, NewServer(nil), "file:///test.star", "my_variable = 42\nif my_"))
	if !slices.Equal(got, []string{"my_variable"}) {
		t.Errorf("items = %v, want my_variable", got)
	}
}
