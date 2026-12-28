package lsp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// mockProvider is a test provider that returns predefined builtins.
type mockProvider struct {
	builtins builtins.Builtins
	dialects []string
}

func (m *mockProvider) Builtins(dialect string, kind filekind.Kind) (builtins.Builtins, error) {
	return m.builtins, nil
}

func (m *mockProvider) SupportedDialects() []string {
	return m.dialects
}

// testBuiltins returns a mock builtins set for testing.
func testBuiltins() builtins.Builtins {
	return builtins.Builtins{
		Functions: []builtins.Signature{
			{
				Name:       "print",
				Doc:        "Prints values to standard output",
				ReturnType: "None",
				Params: []builtins.Param{
					{Name: "args", Type: "any", Variadic: true},
					{Name: "sep", Type: "string", Default: "\" \""},
				},
			},
			{
				Name:       "len",
				Doc:        "Returns the length of a sequence or collection",
				ReturnType: "int",
				Params: []builtins.Param{
					{Name: "x", Type: "sequence", Required: true},
				},
			},
			{
				Name:       "range",
				Doc:        "Returns a range of integers",
				ReturnType: "range",
				Params: []builtins.Param{
					{Name: "start_or_stop", Type: "int", Required: true},
					{Name: "stop", Type: "int"},
					{Name: "step", Type: "int", Default: "1"},
				},
			},
		},
		Types: []builtins.TypeDef{
			{
				Name: "dict",
				Doc:  "Dictionary type for key-value storage",
				Methods: []builtins.Signature{
					{
						Name:       "get",
						Doc:        "Returns the value for key if present",
						ReturnType: "any",
						Params: []builtins.Param{
							{Name: "key", Type: "any", Required: true},
							{Name: "default", Type: "any", Default: "None"},
						},
					},
					{
						Name:       "keys",
						Doc:        "Returns a list of dictionary keys",
						ReturnType: "list",
					},
				},
			},
			{
				Name: "list",
				Doc:  "List type for ordered sequences",
				Methods: []builtins.Signature{
					{
						Name:       "append",
						Doc:        "Appends an element to the list",
						ReturnType: "None",
						Params: []builtins.Param{
							{Name: "item", Type: "any", Required: true},
						},
					},
				},
			},
		},
		Globals: []builtins.Field{
			{Name: "True", Type: "bool", Doc: "Boolean true constant"},
			{Name: "False", Type: "bool", Doc: "Boolean false constant"},
		},
	}
}

// --- Test 1.1: Server can be initialized with Provider ---

func TestServer_InitializeWithProvider(t *testing.T) {
	provider := &mockProvider{
		builtins: testBuiltins(),
		dialects: []string{"starlark"},
	}

	server := NewServerWithProvider(nil, provider)
	if server == nil {
		t.Fatal("NewServerWithProvider returned nil")
	}

	if server.builtins == nil {
		t.Error("Server.builtins should not be nil when provider is given")
	}
}

func TestServer_InitializeWithNilProvider(t *testing.T) {
	// Should still work with nil provider (backward compatibility)
	server := NewServerWithProvider(nil, nil)
	if server == nil {
		t.Fatal("NewServerWithProvider returned nil with nil provider")
	}
}

func TestServer_NewServerBackwardCompatibility(t *testing.T) {
	// Existing NewServer should still work
	server := NewServer(nil)
	if server == nil {
		t.Fatal("NewServer returned nil")
	}
}

// --- Test 1.2: Completion includes builtins from provider ---

func TestCompletion_IncludesBuiltinFunctions(t *testing.T) {
	provider := &mockProvider{
		builtins: testBuiltins(),
		dialects: []string{"starlark"},
	}
	server := NewServerWithProvider(nil, provider)

	uri := string("file:///test.star")
	server.mu.Lock()
	server.initialized = true
	server.documents[uri] = &Document{
		URI:     uri,
		Version: 1,
		Content: "pri", // user typing "pri" expecting "print" completion
	}
	server.mu.Unlock()

	params := protocol.CompletionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 0, Character: 3},
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := server.handleCompletion(context.Background(), paramsJSON, nil)
	if err != nil {
		t.Fatalf("handleCompletion() error = %v", err)
	}

	list, ok := result.(*protocol.CompletionList)
	if !ok {
		t.Fatalf("handleCompletion() returned %T, want *protocol.CompletionList", result)
	}

	// Check for "print" in completions
	found := false
	for _, item := range list.Items {
		if item.Label == "print" {
			found = true
			if item.Kind != protocol.CompletionItemKindFunction {
				t.Errorf("print completion kind = %v, want Function", item.Kind)
			}
			break
		}
	}
	if !found {
		t.Error("handleCompletion() did not return 'print' builtin completion from provider")
	}
}

func TestCompletion_IncludesBuiltinTypes(t *testing.T) {
	provider := &mockProvider{
		builtins: testBuiltins(),
		dialects: []string{"starlark"},
	}
	server := NewServerWithProvider(nil, provider)

	uri := string("file:///test.star")
	server.mu.Lock()
	server.initialized = true
	server.documents[uri] = &Document{
		URI:     uri,
		Version: 1,
		Content: "dic", // user typing "dic" expecting "dict" type
	}
	server.mu.Unlock()

	params := protocol.CompletionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 0, Character: 3},
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := server.handleCompletion(context.Background(), paramsJSON, nil)
	if err != nil {
		t.Fatalf("handleCompletion() error = %v", err)
	}

	list := result.(*protocol.CompletionList)

	// Check for "dict" type in completions
	found := false
	for _, item := range list.Items {
		if item.Label == "dict" {
			found = true
			// Types should appear as Class or Struct kind
			if item.Kind != protocol.CompletionItemKindClass && item.Kind != protocol.CompletionItemKindStruct {
				t.Errorf("dict completion kind = %v, want Class or Struct", item.Kind)
			}
			break
		}
	}
	if !found {
		t.Error("handleCompletion() did not return 'dict' builtin type from provider")
	}
}

func TestCompletion_BuiltinDocumentation(t *testing.T) {
	all := testBuiltins()
	all.Functions = append(all.Functions, builtins.Signature{
		Name:       "length",
		ReturnType: "int",
		Params:     []builtins.Param{{Name: "x"}, {Name: "unit"}},
	})
	server := NewServerWithProvider(nil, &mockProvider{
		builtins: all,
		dialects: []string{"starlark"},
	})

	uri := string("file:///test.star")
	server.mu.Lock()
	server.initialized = true
	server.documents[uri] = &Document{
		URI:     uri,
		Version: 1,
		Content: "le",
	}
	server.mu.Unlock()

	params := protocol.CompletionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 0, Character: 2},
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := server.handleCompletion(context.Background(), paramsJSON, nil)
	if err != nil {
		t.Fatalf("handleCompletion() error = %v", err)
	}

	details := map[string]string{}
	for _, item := range result.(*protocol.CompletionList).Items {
		details[item.Label] = item.Detail
	}

	// The doc string when there is one, the signature when there is not.
	for label, want := range map[string]string{
		"len":    "Returns the length of a sequence or collection",
		"length": "length(x, unit) -> int",
	} {
		if got, ok := details[label]; !ok || got != want {
			t.Errorf("%s completion detail = %q (offered: %v), want %q", label, got, ok, want)
		}
	}
}

func TestCompletion_BuiltinGlobals(t *testing.T) {
	provider := &mockProvider{
		builtins: testBuiltins(),
		dialects: []string{"starlark"},
	}
	server := NewServerWithProvider(nil, provider)

	uri := string("file:///test.star")
	server.mu.Lock()
	server.initialized = true
	server.documents[uri] = &Document{
		URI:     uri,
		Version: 1,
		Content: "Tr", // user typing "Tr" expecting "True" global
	}
	server.mu.Unlock()

	params := protocol.CompletionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 0, Character: 2},
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := server.handleCompletion(context.Background(), paramsJSON, nil)
	if err != nil {
		t.Fatalf("handleCompletion() error = %v", err)
	}

	list := result.(*protocol.CompletionList)

	// Check for "True" global in completions
	found := false
	for _, item := range list.Items {
		if item.Label == "True" {
			found = true
			// Globals should be constants or variables
			if item.Kind != protocol.CompletionItemKindConstant && item.Kind != protocol.CompletionItemKindVariable {
				t.Errorf("True completion kind = %v, want Constant or Variable", item.Kind)
			}
			break
		}
	}
	if !found {
		t.Error("handleCompletion() did not return 'True' builtin global from provider")
	}
}

// --- Test 1.3: Hover shows builtin documentation ---

func TestHover_BuiltinFunction(t *testing.T) {
	provider := &mockProvider{
		builtins: testBuiltins(),
		dialects: []string{"starlark"},
	}
	server := NewServerWithProvider(nil, provider)

	uri := string("file:///test.star")
	server.mu.Lock()
	server.initialized = true
	server.documents[uri] = &Document{
		URI:     uri,
		Version: 1,
		Content: "print(x)",
	}
	server.mu.Unlock()

	params := protocol.HoverParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 0, Character: 2}, // hovering over "print"
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := server.handleHover(context.Background(), paramsJSON, nil)
	if err != nil {
		t.Fatalf("handleHover() error = %v", err)
	}

	if result == nil {
		t.Fatal("handleHover() returned nil for builtin function")
	}

	hover, ok := result.(*protocol.Hover)
	if !ok {
		t.Fatalf("handleHover() returned %T, want *protocol.Hover", result)
	}

	// Check content contains function signature
	content := hover.Contents.Value.(protocol.MarkupContent).Value
	if !strings.Contains(content, "print") {
		t.Errorf("hover content should contain 'print', got: %s", content)
	}

	// Check content contains documentation
	if !strings.Contains(content, "Prints values") && !strings.Contains(content, "standard output") {
		t.Errorf("hover content should contain documentation, got: %s", content)
	}
}

func TestHover_BuiltinType(t *testing.T) {
	provider := &mockProvider{
		builtins: testBuiltins(),
		dialects: []string{"starlark"},
	}
	server := NewServerWithProvider(nil, provider)

	uri := string("file:///test.star")
	server.mu.Lock()
	server.initialized = true
	server.documents[uri] = &Document{
		URI:     uri,
		Version: 1,
		Content: "x = dict()",
	}
	server.mu.Unlock()

	params := protocol.HoverParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 0, Character: 5}, // hovering over "dict"
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := server.handleHover(context.Background(), paramsJSON, nil)
	if err != nil {
		t.Fatalf("handleHover() error = %v", err)
	}

	if result == nil {
		t.Fatal("handleHover() returned nil for builtin type")
	}

	hover, ok := result.(*protocol.Hover)
	if !ok {
		t.Fatalf("handleHover() returned %T, want *protocol.Hover", result)
	}

	// Check content contains type name
	content := hover.Contents.Value.(protocol.MarkupContent).Value
	if !strings.Contains(content, "dict") {
		t.Errorf("hover content should contain 'dict', got: %s", content)
	}

	// Check content contains documentation
	if !strings.Contains(content, "Dictionary") && !strings.Contains(content, "key-value") {
		t.Errorf("hover content should contain type documentation, got: %s", content)
	}
}

func TestHover_BuiltinGlobal(t *testing.T) {
	provider := &mockProvider{
		builtins: testBuiltins(),
		dialects: []string{"starlark"},
	}
	server := NewServerWithProvider(nil, provider)

	uri := string("file:///test.star")
	server.mu.Lock()
	server.initialized = true
	server.documents[uri] = &Document{
		URI:     uri,
		Version: 1,
		Content: "x = True",
	}
	server.mu.Unlock()

	params := protocol.HoverParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 0, Character: 5}, // hovering over "True"
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := server.handleHover(context.Background(), paramsJSON, nil)
	if err != nil {
		t.Fatalf("handleHover() error = %v", err)
	}

	if result == nil {
		t.Fatal("handleHover() returned nil for builtin global")
	}

	hover, ok := result.(*protocol.Hover)
	if !ok {
		t.Fatalf("handleHover() returned %T, want *protocol.Hover", result)
	}

	// Check content contains global name
	content := hover.Contents.Value.(protocol.MarkupContent).Value
	if !strings.Contains(content, "True") {
		t.Errorf("hover content should contain 'True', got: %s", content)
	}

	// Check content contains type info
	if !strings.Contains(content, "bool") {
		t.Errorf("hover content should contain type 'bool', got: %s", content)
	}
}

func TestHover_FallbackToDocumentSymbols(t *testing.T) {
	// When hovering over a symbol that's not a builtin,
	// it should fall back to document-defined symbols
	provider := &mockProvider{
		builtins: testBuiltins(),
		dialects: []string{"starlark"},
	}
	server := NewServerWithProvider(nil, provider)

	uri := string("file:///test.star")
	code := `def my_func():
    """My custom function."""
    pass
`
	server.mu.Lock()
	server.initialized = true
	server.documents[uri] = &Document{
		URI:     uri,
		Version: 1,
		Content: code,
	}
	server.mu.Unlock()

	params := protocol.HoverParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 0, Character: 5}, // hovering over "my_func"
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := server.handleHover(context.Background(), paramsJSON, nil)
	if err != nil {
		t.Fatalf("handleHover() error = %v", err)
	}

	// Should return hover for the document-defined function
	if result == nil {
		t.Fatal("handleHover() should return hover for document-defined function")
	}

	hover := result.(*protocol.Hover)
	if !strings.Contains(hover.Contents.Value.(protocol.MarkupContent).Value, "my_func") {
		t.Errorf("hover should contain 'my_func', got: %s", hover.Contents.Value.(protocol.MarkupContent).Value)
	}
}

// --- Integration test: Provider used with real JSON data ---

func TestCompletion_WithEmptyProvider(t *testing.T) {
	// Test with provider that returns empty builtins
	provider := &mockProvider{
		builtins: builtins.Builtins{},
		dialects: []string{"starlark"},
	}
	server := NewServerWithProvider(nil, provider)

	uri := string("file:///test.star")
	server.mu.Lock()
	server.initialized = true
	server.documents[uri] = &Document{
		URI:     uri,
		Version: 1,
		Content: "de", // user typing "de" expecting "def" keyword
	}
	server.mu.Unlock()

	params := protocol.CompletionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 0, Character: 2},
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := server.handleCompletion(context.Background(), paramsJSON, nil)
	if err != nil {
		t.Fatalf("handleCompletion() error = %v", err)
	}

	list := result.(*protocol.CompletionList)

	// Should still return keywords even with empty provider
	found := false
	for _, item := range list.Items {
		if item.Label == "def" {
			found = true
			break
		}
	}
	if !found {
		t.Error("handleCompletion() should still return keywords even with empty provider")
	}
}

func TestHoverLocalBinding(t *testing.T) {
	const uri = "file:///main.bzl"
	const code = "def probe(arg):\n    \"\"\"GlobalFact\"\"\"\n    return arg\ndef outer():\n    probe = \"LocalFact\"\n    return probe\ndef use(probe = probe):\n    return probe\ndef use_len(len):\n    return len\n"
	server := NewServerWithProvider(nil, &mockProvider{builtins: testBuiltins(), dialects: []string{"starlark"}})
	server.documents[uri] = &Document{URI: uri, Content: code}
	for _, tc := range []struct {
		name      string
		line, col uint32
		want, ban string
	}{
		{"assignment", 4, 5, "string", "GlobalFact"},
		{"local reference", 5, 12, "string", "GlobalFact"},
		{"parameter", 7, 12, "Local binding", "GlobalFact"},
		{"shadowed builtin", 9, 12, "Local binding", "sequence"},
		{"default sees module", 6, 17, "GlobalFact", "Local binding"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			params, err := json.Marshal(protocol.HoverParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}, Position: protocol.Position{Line: tc.line, Character: tc.col}}})
			if err != nil {
				t.Fatal(err)
			}
			result, err := server.handleHover(t.Context(), params, nil)
			if err != nil {
				t.Fatal(err)
			}
			hover, ok := result.(*protocol.Hover)
			if !ok || hover == nil {
				t.Fatalf("missing hover: %v", result)
			}
			content, ok := hover.Contents.Value.(protocol.MarkupContent)
			if !ok || !strings.Contains(content.Value, tc.want) || strings.Contains(content.Value, tc.ban) {
				t.Fatalf("unexpected hover %q", content.Value)
			}
		})
	}
}

func TestHoverUnresolvedScope(t *testing.T) {
	const uri = "file:///broken.star"
	server := NewServerWithProvider(nil, &mockProvider{builtins: testBuiltins(), dialects: []string{"starlark"}})
	server.documents[uri] = &Document{URI: uri, Content: "def f(len):\n    return len\n\nx = ("}
	params := json.RawMessage(`{"textDocument":{"uri":"file:///broken.star"},"position":{"line":1,"character":12}}`)
	result, err := server.handleHover(t.Context(), params, nil)
	if err != nil || result != nil {
		t.Fatalf("hover with unresolved scope: got %v, %v", result, err)
	}
}

func TestHoverKeywordArgs(t *testing.T) {
	const uri = "file:///main.star"
	server := NewServer(nil)
	server.documents[uri] = &Document{URI: uri, Content: "def probe(a, b):\n    \"\"\"S.\n\n    Args:\n      a: first\n\n    Keyword Args:\n      b: second\n    \"\"\"\n"}
	params := json.RawMessage(`{"textDocument":{"uri":"file:///main.star"},"position":{"line":0,"character":5}}`)
	result, err := server.handleHover(t.Context(), params, nil)
	hover, ok := result.(*protocol.Hover)
	if err != nil || !ok || hover == nil {
		t.Fatalf("missing hover: %v, %v", result, err)
	}
	content, ok := hover.Contents.Value.(protocol.MarkupContent)
	if !ok || !strings.Contains(content.Value, "- `a`: first\n- `b`: second\n") || strings.Contains(content.Value, "Keyword Args") {
		t.Fatalf("unexpected hover %q", content.Value)
	}
}

func TestHoverModuleBinding(t *testing.T) {
	const uri = "file:///main.star"
	for _, tc := range []struct {
		name, code, want string
	}{
		{"builtin", "value = len", "sequence"},
		{"continued declaration", "def \\\n    len(x):\n    \"\"\"ModuleFact\"\"\"\n    return x", "ModuleFact"},
		{"builtin after emoji", "value = (\"🌊é\", len)", "sequence"},
		{"local after emoji", "def f(len):\n    return (\"🌊é\", len)", "Local binding"},
		{"assignment", "len = 42\nvalue = len", "42"},
		{"function", "def len(x):\n    \"\"\"ModuleFact\"\"\"\n    return x\nvalue = len", "ModuleFact"},
		{"default", "len = 42\ndef f(len = len):\n    pass", "42"},
		{"load", "load(\"other.star\", \"len\")\nvalue = len", ""},
		{"alias", "load(\"other.star\", len = \"size\")\nvalue = len", ""},
		{"tuple", "len, size = (1, 2)\nvalue = len", "len: int = 1"},
		{"unmatched tuple", "len, _x = f()\nvalue = len", "(len, _x) = f()"},
		{"attribute", "value = obj.len", ""},
		{"keyword", "f(len = 1)", ""},
		{"foreign name", "load(\"other.star\", size = \"len\")", ""},
		{"comment", "# len", ""},
		{"string", "len = 42\nvalue = \"len\"", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := NewServer(nil)
			server.documents[uri] = &Document{URI: uri, Content: tc.code}
			line, col := offsetToPosition(tc.code, strings.LastIndex(tc.code, "len")+1)
			params, err := json.Marshal(protocol.HoverParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
				Position:     protocol.Position{Line: line, Character: col},
			}})
			if err != nil {
				t.Fatal(err)
			}
			result, err := server.handleHover(t.Context(), params, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if result != nil {
					t.Fatalf("unexpected hover: %v", result)
				}
				return
			}
			hover, ok := result.(*protocol.Hover)
			if !ok || hover == nil {
				t.Fatalf("missing hover: %v", result)
			}
			// Each probe is one UTF-16 unit inside the final three-letter name.
			wantRange := protocol.Range{
				Start: protocol.Position{Line: line, Character: col - 1},
				End:   protocol.Position{Line: line, Character: col + 2},
			}
			if hover.Range != wantRange {
				t.Errorf("hover range = %v, want %v", hover.Range, wantRange)
			}
			content, ok := hover.Contents.Value.(protocol.MarkupContent)
			if !ok || !strings.Contains(content.Value, tc.want) {
				t.Fatalf("unexpected hover %q, want %q", content.Value, tc.want)
			}
		})
	}
}

func TestBazelCoreHover(t *testing.T) {
	server := newBundledServer()
	for _, file := range []string{"main.bzl", "BUILD.bazel", "WORKSPACE", "MODULE.bazel"} {
		uri := "file:///workspace/" + file
		if got := server.getBuiltinHover("len", uri); !strings.Contains(got, "len(") || !strings.Contains(got, "int") {
			t.Errorf("%s len hover = %q", file, got)
		}
	}

	const uri = "file:///workspace/main.bzl"
	for name, want := range map[string]string{
		"dict": "pairs = []", "range": "stop = unbound", "list": "x = []",
		"print": "debug", "bool": "False", "abs": "abs(", "str": "str(", "True": "True",
	} {
		if got := server.getBuiltinHover(name, uri); !strings.Contains(got, want) {
			t.Errorf("%s hover = %q, want %q", name, got, want)
		}
	}
	if got := server.getBuiltinHover("string", uri); got != "" {
		t.Errorf("unexpected type constructor: %q", got)
	}
	if got := server.getBuiltinHover("filegroup", "file:///workspace/BUILD.bazel"); !strings.Contains(got, "filegroup") {
		t.Errorf("missing BUILD rule: %q", got)
	}
	if got := server.getBuiltinHover("len", "file:///workspace/BUCK"); !strings.Contains(got, "len(") {
		t.Errorf("missing core hover in BUCK: %q", got)
	}
	if got := server.getBuiltinHover("filegroup", "file:///workspace/BUCK"); got != "" {
		t.Errorf("Bazel rule leaked into BUCK: %q", got)
	}
	if got := server.getBuiltinHover("print", "file:///workspace/main.star"); !strings.Contains(got, "standard output") {
		t.Errorf("generic print docs changed: %q", got)
	}
	custom := NewServerWithProvider(nil, &mockProvider{})
	if got := custom.getBuiltinHover("len", uri); got != "" {
		t.Errorf("unexpected fallback for custom provider: %q", got)
	}
}

func TestBazelHoverRespectsModuleBinding(t *testing.T) {
	const uri = "file:///main.bzl"
	server := newBundledServer()
	server.documents[uri] = &Document{URI: uri, Content: "len = 42\nvalue = len\n"}
	params := json.RawMessage(`{"textDocument":{"uri":"file:///main.bzl"},"position":{"line":1,"character":9}}`)
	result, err := server.handleHover(t.Context(), params, nil)
	hover, ok := result.(*protocol.Hover)
	if err != nil || !ok || hover == nil {
		t.Fatalf("missing hover: %v, %v", result, err)
	}
	content, ok := hover.Contents.Value.(protocol.MarkupContent)
	if !ok || !strings.Contains(content.Value, "len: int = 42") {
		t.Fatalf("unexpected module hover %q", content.Value)
	}
}

type recipeProvider struct{ mockProvider }

func (p *recipeProvider) HoverFallback(dialect string, kind filekind.Kind, name string) builtins.Builtins {
	if dialect != "starlark" || kind != filekind.KindStarlark {
		return builtins.Builtins{}
	}
	return builtins.Builtins{Functions: []builtins.Signature{{Name: name, Doc: "recipe documentation"}}}
}

func TestHoverProviderFallback(t *testing.T) {
	const uri = "file:///recipe.star"
	s := NewServerWithProvider(nil, &recipeProvider{mockProvider{builtins: testBuiltins()}})
	if got := s.getBuiltinHover("simmer", uri); !strings.Contains(got, "recipe documentation") {
		t.Errorf("custom hover missing: %q", got)
	}
	if got := s.getBuiltinHover("print", uri); !strings.Contains(got, "standard output") {
		t.Errorf("fallback displaced primary builtin: %q", got)
	}
	if got := s.getProviderBuiltinCompletions("simmer", uri); len(got) != 0 {
		t.Errorf("hover leaked into completion: %v", got)
	}
	if got := s.getBuiltinSignature("simmer", uri); got != nil {
		t.Errorf("hover leaked into signature help: %v", got)
	}
}

func TestBuiltinHoverFences(t *testing.T) {
	for _, hover := range []string{
		formatBuiltinFunctionHover(builtins.Signature{Name: "len"}),
		formatBuiltinTypeHover(builtins.TypeDef{Name: "list"}),
		formatBuiltinGlobalHover(builtins.Field{Name: "DEBUG", Type: "bool"}),
	} {
		if !strings.HasPrefix(hover, "```starlark\n") {
			t.Errorf("unexpected hover language in %q", hover)
		}
	}
}
