package lsp

import (
	"context"
	"encoding/json"
	"log"
	"reflect"
	"testing"

	hir "github.com/albertocavalcante/starlark-hir-go"
	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/hirhost"
)

// =============================================================================
// Delta Encoding Tests
// =============================================================================

// ptrInt32 returns a pointer to the given int32 value.
func ptrInt32(v int32) *int32 {
	return &v
}

// ptrString returns a pointer to the given string value.
func ptrString(v string) *string {
	return &v
}

// parseDefault parses content as plain Starlark, tolerating tab indentation
// like parseStarlarkFile.
func parseDefault(path string, content []byte) (*build.File, error) {
	return parseStarlarkFile(content, path, filekind.KindStarlark)
}

// tokenizeContentWith parses Starlark content and returns semantic tokens.
// Unless the client advertised overlappingTokenSupport, no two tokens share a
// range.
func tokenizeContentWith(content string, overlapping bool, rules builtins.SemanticRules) []SemanticToken {
	file, err := parseDefault("", []byte(content))
	return tokenizeParsed(content, overlapping, rules, func() *hir.Model { return (&Document{Content: content}).semanticModel(hirhost.For(nil, "", "")) }, file, err, newLineIndex(content), log.Default())
}

func TestEncodeTokens_Empty(t *testing.T) {
	tokens := []SemanticToken{}
	encoded := encodeTokens(tokens)

	if len(encoded) != 0 {
		t.Errorf("expected empty slice, got %d elements", len(encoded))
	}
}

func TestEncodeTokens_SingleToken(t *testing.T) {
	tokens := []SemanticToken{
		{Line: 0, StartChar: 4, Length: 3, Type: TokenKeyword, Modifiers: 0},
	}
	encoded := encodeTokens(tokens)

	// Expected: [deltaLine=0, deltaChar=4, length=3, type=8, mods=0]
	expected := []uint32{0, 4, 3, TokenKeyword, 0}
	if !reflect.DeepEqual(encoded, expected) {
		t.Errorf("expected %v, got %v", expected, encoded)
	}
}

func TestEncodeTokens_SameLine(t *testing.T) {
	// Two tokens on the same line: "def foo"
	tokens := []SemanticToken{
		{Line: 0, StartChar: 0, Length: 3, Type: TokenKeyword, Modifiers: 0},              // def
		{Line: 0, StartChar: 4, Length: 3, Type: TokenFunction, Modifiers: ModDefinition}, // foo
	}
	encoded := encodeTokens(tokens)

	// Token 1: deltaLine=0, deltaChar=0, len=3, type=keyword
	// Token 2: deltaLine=0, deltaChar=4 (relative to prev), len=3, type=function
	expected := []uint32{
		0, 0, 3, TokenKeyword, 0,
		0, 4, 3, TokenFunction, ModDefinition,
	}
	if !reflect.DeepEqual(encoded, expected) {
		t.Errorf("expected %v, got %v", expected, encoded)
	}
}

func TestEncodeTokens_DifferentLines(t *testing.T) {
	tokens := []SemanticToken{
		{Line: 0, StartChar: 0, Length: 3, Type: TokenKeyword, Modifiers: 0},  // line 0
		{Line: 2, StartChar: 4, Length: 5, Type: TokenVariable, Modifiers: 0}, // line 2
	}
	encoded := encodeTokens(tokens)

	// Token 1: deltaLine=0, deltaChar=0
	// Token 2: deltaLine=2, deltaChar=4 (absolute, since new line)
	expected := []uint32{
		0, 0, 3, TokenKeyword, 0,
		2, 4, 5, TokenVariable, 0,
	}
	if !reflect.DeepEqual(encoded, expected) {
		t.Errorf("expected %v, got %v", expected, encoded)
	}
}

// Line deltas are relative to the previous token, not to the top of the file.
func TestEncodeTokens_LaterLines(t *testing.T) {
	got := encodeTokens([]SemanticToken{{Line: 2, Length: 1}, {Line: 5, StartChar: 3, Length: 1}, {Line: 5, StartChar: 7, Length: 1}})
	want := []uint32{2, 0, 1, 0, 0, 3, 3, 1, 0, 0, 0, 4, 1, 0, 0}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestEncodeTokens_Modifiers(t *testing.T) {
	tokens := []SemanticToken{
		{Line: 0, StartChar: 0, Length: 3, Type: TokenFunction, Modifiers: ModDeclaration | ModDefinition},
	}
	encoded := encodeTokens(tokens)

	expected := []uint32{0, 0, 3, TokenFunction, ModDeclaration | ModDefinition}
	if !reflect.DeepEqual(encoded, expected) {
		t.Errorf("expected %v, got %v", expected, encoded)
	}
}

// =============================================================================
// Tokenizer Tests - Keywords
// =============================================================================

func TestSemanticTokens_Keywords(t *testing.T) {
	content := `def foo():
    if True:
        return 1
    for x in range(10):
        pass`

	tokens := tokenizeContent(content)

	// Find keyword tokens
	keywords := filterByType(tokens, TokenKeyword)

	// Should have: def, if, return, for, in, pass
	expectedKeywords := []string{"def", "if", "return", "for", "in", "pass"}
	if len(keywords) < len(expectedKeywords) {
		t.Errorf("expected at least %d keywords, got %d", len(expectedKeywords), len(keywords))
	}

	// Verify "def" is at position 0,0
	if len(keywords) > 0 {
		if keywords[0].Line != 0 || keywords[0].StartChar != 0 || keywords[0].Length != 3 {
			t.Errorf("expected 'def' at (0,0) with length 3, got line=%d char=%d len=%d",
				keywords[0].Line, keywords[0].StartChar, keywords[0].Length)
		}
	}
}

func TestSemanticTokens_FunctionDefinition(t *testing.T) {
	content := `def my_function(arg1, arg2):
    return arg1 + arg2`

	tokens := tokenizeContent(content)

	// Find function token
	funcs := filterByType(tokens, TokenFunction)

	if len(funcs) == 0 {
		t.Fatal("expected at least one function token")
	}

	// Function name should have declaration modifier
	if funcs[0].Modifiers&ModDeclaration == 0 {
		t.Error("function definition should have declaration modifier")
	}

	// Should be at the right position (after "def ")
	if funcs[0].StartChar != 4 {
		t.Errorf("expected function at char 4, got %d", funcs[0].StartChar)
	}

	if funcs[0].Length != 11 { // "my_function"
		t.Errorf("expected function length 11, got %d", funcs[0].Length)
	}
}

func TestSemanticTokens_Parameters(t *testing.T) {
	content := `def greet(name, greeting="Hello"):
    return greeting + " " + name`

	tokens := tokenizeContent(content)

	// Find parameter tokens
	params := filterByType(tokens, TokenParameter)

	// Should have at least 2 parameters: name, greeting
	if len(params) < 2 {
		t.Errorf("expected at least 2 parameter tokens, got %d", len(params))
	}
}

func TestSemanticTokens_Builtins(t *testing.T) {
	content := `x = len([1, 2, 3])
y = str(42)
z = print("hello")`

	tokens := tokenizeContent(content)

	// Find function tokens with defaultLibrary modifier
	builtins := filterByTypeAndMod(tokens, TokenFunction, ModDefaultLibrary)

	// Should have: len, str, print
	if len(builtins) < 3 {
		t.Errorf("expected at least 3 builtin functions, got %d", len(builtins))
	}
}

func TestSemanticTokens_Variables(t *testing.T) {
	content := `x = 1
y = x + 2
z = y * x`

	tokens := tokenizeContent(content)

	// Find variable tokens
	vars := filterByType(tokens, TokenVariable)

	// Should have multiple variable references
	if len(vars) < 3 {
		t.Errorf("expected at least 3 variable tokens, got %d", len(vars))
	}

	// First 'x' should be declaration
	decls := filterByTypeAndMod(tokens, TokenVariable, ModDeclaration)
	if len(decls) < 1 {
		t.Error("expected at least one variable declaration")
	}
}

func TestSemanticTokens_Strings(t *testing.T) {
	content := `name = "hello"
path = 'world'
doc = """multi
line"""`

	tokens := tokenizeContent(content)

	// Find string tokens
	strings := filterByType(tokens, TokenString)

	if len(strings) < 3 {
		t.Errorf("expected at least 3 string tokens, got %d", len(strings))
	}
}

func TestSemanticTokens_Numbers(t *testing.T) {
	content := `x = 42
y = 3.14
z = 0xFF`

	tokens := tokenizeContent(content)

	// Find number tokens
	numbers := filterByType(tokens, TokenNumber)

	if len(numbers) < 3 {
		t.Errorf("expected at least 3 number tokens, got %d", len(numbers))
	}
}

func TestSemanticTokens_Comments(t *testing.T) {
	content := `# This is a comment
x = 1  # inline comment`

	tokens := tokenizeContent(content)

	// Find comment tokens
	comments := filterByType(tokens, TokenComment)

	if len(comments) < 2 {
		t.Errorf("expected at least 2 comment tokens, got %d", len(comments))
	}
}

func TestSemanticTokens_LoadStatement(t *testing.T) {
	content := `load("//pkg:defs.bzl", "my_rule", alias = "other_rule")`

	tokens := tokenizeContent(content)

	// "load" should be a keyword
	keywords := filterByType(tokens, TokenKeyword)
	hasLoad := false
	for _, k := range keywords {
		if k.Length == 4 && k.StartChar == 0 { // "load"
			hasLoad = true
			break
		}
	}
	if !hasLoad {
		t.Error("expected 'load' keyword token")
	}

	// The module path should be a string
	strings := filterByType(tokens, TokenString)
	if len(strings) < 1 {
		t.Error("expected string token for module path")
	}
}

func TestSemanticTokens_Constants(t *testing.T) {
	content := `x = True
y = False
z = None`

	tokens := tokenizeContent(content)

	// Constants should be variable with readonly and defaultLibrary
	consts := filterByTypeAndMod(tokens, TokenVariable, ModReadonly|ModDefaultLibrary)

	if len(consts) < 3 {
		t.Errorf("expected at least 3 constant tokens, got %d", len(consts))
	}
}

// =============================================================================
// LSP Integration Tests
// =============================================================================

func TestSemanticTokens_InitializeCapability(t *testing.T) {
	server := NewServer(nil)
	initResult := initializeServerWithResult(t, server, "file:///test")

	// Check that SemanticTokensProvider is set
	capabilities, ok := initResult["capabilities"].(map[string]interface{})
	if !ok {
		t.Fatal("expected capabilities map")
	}
	if capabilities["semanticTokensProvider"] == nil {
		t.Fatal("SemanticTokensProvider should be advertised")
	}
}

func TestSemanticTokens_FullRequest(t *testing.T) {
	server := NewServer(nil)
	_ = initializeServerWithResult(t, server, "file:///test")

	// Open a document
	content := `def hello():
    print("world")`
	openDocumentForSemantic(t, server, "file:///test.star", content)

	// Request semantic tokens
	tokens := requestSemanticTokensFull(t, server, "file:///test.star")

	// Should have tokens
	if len(tokens.Data) == 0 {
		t.Error("expected semantic tokens data")
	}

	// Data length should be multiple of 5
	if len(tokens.Data)%5 != 0 {
		t.Errorf("semantic tokens data length should be multiple of 5, got %d", len(tokens.Data))
	}
}

// initializeServerWithResult initializes a server and returns the capabilities as a map.
// The server returns a map to support LSP fields not present in protocol v0.12.0.
func initializeServerWithResult(t *testing.T, server *Server, rootURI string) map[string]interface{} {
	t.Helper()

	initParams, _ := json.Marshal(protocol.InitializeParams{
		XInitializeParams: protocol.XInitializeParams{RootUri: ptrString(string(rootURI))},
	})
	result, err := server.Handle(context.Background(), &Request{
		Method: "initialize",
		ID:     rawID(1),
		Params: initParams,
	})
	if err != nil {
		t.Fatalf("initialize failed: %v", err)
	}

	initResult, ok := result.(map[string]interface{})
	if !ok {
		t.Fatalf("expected map[string]interface{}, got %T", result)
	}

	_, err = server.Handle(context.Background(), &Request{
		Method: "initialized",
		Params: json.RawMessage("{}"),
	})
	if err != nil {
		t.Fatalf("initialized failed: %v", err)
	}

	return initResult
}

// openDocumentForSemantic opens a document for semantic token tests.
func openDocumentForSemantic(t *testing.T, server *Server, uri, content string) {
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

// requestSemanticTokensFull requests semantic tokens for a document.
func requestSemanticTokensFull(t *testing.T, server *Server, uri string) *protocol.SemanticTokens {
	t.Helper()

	params, _ := json.Marshal(protocol.SemanticTokensParams{
		TextDocument: protocol.TextDocumentIdentifier{
			Uri: string(uri),
		},
	})
	result, err := server.Handle(context.Background(), &Request{
		Method: "textDocument/semanticTokens/full",
		ID:     rawID(2),
		Params: params,
	})
	if err != nil {
		t.Fatalf("semanticTokens/full failed: %v", err)
	}

	tokens, ok := result.(*protocol.SemanticTokens)
	if !ok {
		t.Fatalf("expected SemanticTokens, got %T", result)
	}

	return tokens
}

// =============================================================================
// Helper Functions
// =============================================================================

func filterByType(tokens []SemanticToken, typ uint32) []SemanticToken {
	var result []SemanticToken
	for _, t := range tokens {
		if t.Type == typ {
			result = append(result, t)
		}
	}
	return result
}

func filterByTypeAndMod(tokens []SemanticToken, typ uint32, mod uint32) []SemanticToken {
	var result []SemanticToken
	for _, t := range tokens {
		if t.Type == typ && (t.Modifiers&mod) == mod {
			result = append(result, t)
		}
	}
	return result
}

func TestSemanticTokensBindingPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name, source         string
		line, col, typ, mods uint32
	}{
		{"builtin", "x = len([])", 0, 4, TokenFunction, ModDefaultLibrary},
		{"module", "len = 1\nx = len", 1, 4, TokenVariable, 0},
		{"forward", "def f():\n    return len\nlen = 1", 1, 11, TokenVariable, 0},
		{"parameter", "def f(len):\n    return len", 1, 11, TokenParameter, 0},
		{"default", "def f(len = len):\n    return len", 0, 12, TokenFunction, ModDefaultLibrary},
		{"lambda", "f = lambda len: len", 0, 16, TokenParameter, 0},
		{"function", "def len(x):\n    return x\nx = len(1)", 2, 4, TokenFunction, 0},
		{"import", "load('lib.star', 'len')\nx = len(1)", 1, 4, TokenFunction, 0},
		{"alias", "load('lib.star', len = 'size')\nx = len", 1, 4, TokenVariable, 0},
		{"tuple target", "len, y = pair", 0, 0, TokenVariable, ModDeclaration},
		{"list target", "[len, y] = pair", 0, 1, TokenVariable, ModDeclaration},
		{"parenthesized", "len = 1\nx = (len)", 1, 5, TokenVariable, 0},
		{"unpack", "len, y = pair\nx = len", 1, 4, TokenVariable, 0},
		{"comprehension", "x = [len for len in xs]", 0, 5, TokenVariable, 0},
		{"outer iterable", "x = [len for len in len(xs)]", 0, 20, TokenFunction, ModDefaultLibrary},
		{"later iterable", "x = [y for len in xs for y in len]", 0, 30, TokenVariable, 0},
		{"loop parameter", "def f(len):\n    for len in []:\n        x = len\n    return len", 2, 12, TokenParameter, 0},
		{"parameter after loop", "def f(len):\n    for len in []:\n        pass\n    return len", 3, 11, TokenParameter, 0},
		{"function after loop", "def len(x):\n    return x\nfor len in []:\n    pass\nx = len", 4, 4, TokenFunction, 0},
		{"after loop", "def f(xs):\n    for len in xs:\n        pass\n    return len", 3, 11, TokenVariable, 0},
		{"local declaration", "len = 1\ndef f():\n    len = 2", 2, 4, TokenVariable, ModDeclaration},
		{"sibling", "def f(len):\n    return len\nx = len", 2, 4, TokenFunction, ModDefaultLibrary},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tokens := tokenizeContent(tc.source)
			for _, tok := range tokens {
				if tok.Line == tc.line && tok.StartChar == tc.col {
					if tok.Length != 3 || tok.Type != tc.typ || tok.Modifiers != tc.mods {
						t.Errorf("got %+v, want length 3, type %d, modifiers %d", tok, tc.typ, tc.mods)
					}
					return
				}
			}
			t.Fatalf("missing token at %d:%d in %+v", tc.line, tc.col, tokens)
		})
	}
}

func TestSemanticTokensDialect(t *testing.T) {
	const source = `def read():
    return [native.rule(), native(), "//pkg:target", ":local", "@repo//pkg:target", "plain"]
def shadow(native):
    return native
`
	core, bundled := NewServer(nil), newBundledServer()
	for _, server := range []*Server{core, bundled} {
		initializeServerWithResult(t, server, "file:///test")
	}
	for _, tc := range []struct {
		server             *Server
		path               string
		labels, namespaces int
	}{
		{core, "BUILD", 0, 0},
		{core, "lib.bzl", 0, 0},
		{bundled, "lib.bzl", 3, 2},
		{bundled, "main.star", 0, 0},
		{bundled, "BUILD", 3, 0},
		{bundled, "BUCK", 3, 0},
		{bundled, "Tiltfile", 0, 0},
	} {
		t.Run(tc.path, func(t *testing.T) {
			uri := "file:///test/" + tc.path
			openDocumentForSemantic(t, tc.server, uri, source)
			full := requestSemanticTokensFull(t, tc.server, uri)
			params, err := json.Marshal(protocol.SemanticTokensRangeParams{
				TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
				Range:        protocol.Range{End: protocol.Position{Line: 4}},
			})
			if err != nil {
				t.Fatal(err)
			}
			result, err := tc.server.Handle(context.Background(), &Request{
				Method: "textDocument/semanticTokens/range", ID: rawID(3), Params: params,
			})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(full, result) {
				t.Fatal("full and whole-buffer range disagree")
			}
			counts := map[uint32]int{}
			for i := 0; i < len(full.Data); i += 5 {
				kind := full.Data[i+3]
				counts[kind]++
				if kind == TokenNamespace && full.Data[i+4] != ModDefaultLibrary|ModReadonly {
					t.Errorf("unexpected namespace modifiers %d", full.Data[i+4])
				}
			}
			for kind, want := range map[uint32]int{
				TokenLabel: tc.labels, TokenString: 4 - tc.labels, TokenNamespace: tc.namespaces, TokenParameter: 2,
			} {
				if got := counts[kind]; got != want {
					t.Errorf("%s count = %d, want %d", TokenTypeNames[kind], got, want)
				}
			}
		})
	}
}

func tokenizeContent(content string) []SemanticToken {
	return tokenizeContentWith(content, false, builtins.SemanticRules{})
}

type customHighlights struct{ builtins.Provider }

func (customHighlights) SemanticRules(_ string, _ filekind.Kind) builtins.SemanticRules {
	return builtins.SemanticRules{LabelPrefixes: []string{"!"}, Namespaces: []string{"tools"}}
}

func TestSemanticTokensCustomRules(t *testing.T) {
	server := NewServerWithProvider(nil, customHighlights{NewDefaultProvider()})
	tokens := server.tokenizeDocument("file:///BUILD", `items = [tools, native, "!ok", ":plain"]`, false)
	namespaces := filterByTypeAndMod(tokens, TokenNamespace, ModDefaultLibrary)
	labels := filterByType(tokens, TokenLabel)
	if len(namespaces) != 1 || namespaces[0].StartChar != 9 || len(labels) != 1 || labels[0].StartChar != 24 {
		t.Fatalf("expected tools and !ok to be highlighted, got %+v", tokens)
	}
}

func TestSemanticTokensNestedCommentsRegression(t *testing.T) {
	content := "cc_library(\n    srcs = [\n        \"a.cc\",\n        # disabled 😀\n    ],\n    deps = {\n        # key comment\n        \"x\": \"y\",\n    },\n    copts = (\"-O2\", # tuple comment\n    ),\n    visibility = select({\n        # select comment\n        \"//c\": [\"a\"],\n    }),\n)\n# final comment\n"
	comments := filterByType(tokenizeContent(content), TokenComment)
	want := map[uint32]bool{3: false, 6: false, 9: false, 12: false, 16: false}
	for _, token := range comments {
		if _, ok := want[token.Line]; ok {
			if want[token.Line] {
				t.Errorf("duplicate comment on line %d", token.Line)
			}
			want[token.Line] = true
			if token.Line == 3 && token.Length != 13 {
				t.Errorf("UTF-16 comment length = %d", token.Length)
			}
		}
	}
	for line, found := range want {
		if !found {
			t.Errorf("missing comment on line %d", line)
		}
	}
}

func TestSemanticTokensMultilineLoadAndDefRegression(t *testing.T) {
	content := "load(\"\"\"\n:\"\"\", \"x\")\ndef \\\n  foo():\n    pass\n"
	file, err := parseDefault("", []byte(content))
	if err != nil {
		t.Fatal(err)
	}
	load, ok := file.Stmt[0].(*build.LoadStmt)
	if !ok {
		t.Fatal("expected load statement")
	}
	for _, token := range tokenizeLoadStmt(load, newLineIndex(content)) {
		if token.Length > 100 {
			t.Errorf("invalid raw load token: %+v", token)
		}
	}
	tokens := tokenizeContent(content)
	found := false
	for _, token := range tokens {
		if token.Length > 100 {
			t.Errorf("invalid token length: %+v", token)
		}
		if token.Type == TokenFunction && token.Line == 3 && token.StartChar == 2 && token.Length == 3 {
			found = true
		}
	}
	if !found {
		t.Error("missing continued function name")
	}
}

func TestSemanticTokensSetEndComment(t *testing.T) {
	content := "x = {\n    1,\n    # set end\n}\n"
	file, err := parseDefault("", []byte(content))
	if err != nil {
		t.Fatal(err)
	}
	assign, ok := file.Stmt[0].(*build.AssignExpr)
	if !ok {
		t.Fatal("expected assignment")
	}
	if _, ok := assign.RHS.(*build.SetExpr); !ok {
		t.Fatalf("expected set literal, got %T", assign.RHS)
	}
	comments := filterByType(tokenizeContent(content), TokenComment)
	if len(comments) != 1 || comments[0].Line != 2 {
		t.Fatalf("expected set end comment, got %+v", comments)
	}
}

func TestSemanticTokensMultilineStringsUTF16CRLF(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		want          []SemanticToken
	}{
		{"ordinary", "x = \"\"\"😀\r\nα😀\r\n\r\nend\"\"\"\r\n", []SemanticToken{{Line: 0, StartChar: 4, Length: 5, Type: TokenString}, {Line: 1, Length: 3, Type: TokenString}, {Line: 3, Length: 6, Type: TokenString}}},
		{"load", "load(\"\"\"😀\r\n:😀\"\"\", \"x\")\r\n", []SemanticToken{{Line: 0, StartChar: 5, Length: 5, Type: TokenString}, {Line: 1, Length: 6, Type: TokenString}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := filterByType(tokenizeContent(tc.content), TokenString)
			for _, want := range tc.want {
				found := false
				for _, token := range got {
					if token == want {
						found = true
					}
				}
				if !found {
					t.Errorf("missing %+v in %+v", want, got)
				}
			}
			for _, token := range got {
				if token.Length == 0 {
					t.Errorf("empty token: %+v", token)
				}
			}
		})
	}
}

func TestSemanticTokensMultilineProviderLabel(t *testing.T) {
	content := "x = \"\"\"!😀\nlabel\"\"\"\n"
	tokens := filterByType(tokenizeContentWith(content, false, builtins.SemanticRules{LabelPrefixes: []string{"!"}}), TokenLabel)
	if len(tokens) != 2 || tokens[0].Length != 6 || tokens[1].Length != 8 {
		t.Fatalf("unexpected label tokens: %+v", tokens)
	}
}

func TestSemanticTokensIfElifElseRanges(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		want          []SemanticToken
	}{
		{"elif chain", "def f(x):\n    if x == 1:\n        pass\n    elif x == 2:\n        pass\n    elif x == 3:\n        pass\n    else:\n        pass\n", []SemanticToken{{Line: 1, StartChar: 4, Length: 2, Type: TokenKeyword}, {Line: 3, StartChar: 4, Length: 4, Type: TokenKeyword}, {Line: 5, StartChar: 4, Length: 4, Type: TokenKeyword}, {Line: 7, StartChar: 4, Length: 4, Type: TokenKeyword}}},
		{"else nested if", "def f(x):\r\n    if x:\r\n        pass\r\n    else:\r\n        if x:\r\n            pass\r\n", []SemanticToken{{Line: 1, StartChar: 4, Length: 2, Type: TokenKeyword}, {Line: 3, StartChar: 4, Length: 4, Type: TokenKeyword}, {Line: 4, StartChar: 8, Length: 2, Type: TokenKeyword}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tokens := filterByType(tokenizeContent(tc.content), TokenKeyword)
			for _, want := range tc.want {
				count := 0
				for _, token := range tokens {
					if token.Line == want.Line && token.StartChar == want.StartChar {
						count++
						if token != want {
							t.Errorf("got %+v, want %+v", token, want)
						}
					}
				}
				if count != 1 {
					t.Errorf("line %d: got %d tokens at column %d", want.Line, count, want.StartChar)
				}
			}
		})
	}
}

func TestSemanticTokensPreservedOnSyntaxErrorRegression(t *testing.T) {
	tokens := tokenizeContent("value = 1\nbroken = (\n")
	if len(tokens) == 0 {
		t.Fatal("syntax error erased tokens from valid preceding line")
	}
}

func TestSemanticFallbackUsesUTF16AndSkipsStringContents(t *testing.T) {
	content := "if True:\r\n    value = \"😀if\" # 😀 note\r\n    broken = (\r\n"
	tokens := tokenizeContent(content)
	foundComment, foundString := false, false
	for _, token := range tokens {
		if token.Line == 1 && token.Type == TokenString {
			foundString = true
			if token.StartChar != 12 || token.Length != 6 {
				t.Errorf("string token: %+v", token)
			}
		}
		if token.Line == 1 && token.Type == TokenComment {
			foundComment = true
			if token.StartChar != 19 || token.Length != 9 {
				t.Errorf("comment token: %+v", token)
			}
		}
		if token.Line == 1 && token.Type == TokenKeyword {
			t.Errorf("keyword inside string: %+v", token)
		}
	}
	if !foundComment || !foundString {
		t.Fatalf("missing tokens: %+v", tokens)
	}
}

func TestSemanticFallbackTokenizesWholeNumbers(t *testing.T) {
	content := "x = 1.5; y = 1e+5; z = .5; hex = 0x25; okay = 42; a1 = b.c2\nbroken = (\n"
	var got []string
	for _, number := range filterByType(tokenizeContent(content), TokenNumber) {
		got = append(got, content[number.StartChar:number.StartChar+number.Length])
	}
	if want := []string{"1.5", "1e+5", ".5", "0x25", "42"}; !reflect.DeepEqual(got, want) {
		t.Errorf("numbers = %q, want %q", got, want)
	}
}

func TestSemanticFallbackTokenizesWholeStrings(t *testing.T) {
	for line, want := range map[string]string{
		`x = r"a"`:    `r"a"`,
		`x = b"a"`:    `b"a"`,
		`x = rb"a"`:   `rb"a"`,
		`x = f"{a}"`:  `f"{a}"`,
		`x = f"{a`:    `f"{a`,
		`x = "a`:      `"a`,
		`x = "a" # b`: `"a"`,
	} {
		tokens := tokenizeContent(line + "\ny = 1\nbroken = (\n")
		got := filterByType(tokens, TokenString)
		if len(got) != 1 || line[got[0].StartChar:got[0].StartChar+got[0].Length] != want {
			t.Errorf("%s: strings = %+v, want %s", line, got, want)
		}
		if numbers := filterByType(tokens, TokenNumber); len(numbers) != 1 || numbers[0].Line != 1 {
			t.Errorf("%s: numbers = %+v, want the one on the next line", line, numbers)
		}
	}
}

func TestSemanticTokensSliceReceiverRegression(t *testing.T) {
	got := tokenizeContent("a[19:]\n")
	want := []SemanticToken{
		{Line: 0, StartChar: 0, Length: 1, Type: TokenVariable},
		{Line: 0, StartChar: 2, Length: 2, Type: TokenNumber},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestFilterTokensInRangeCharacterBounds(t *testing.T) {
	tokens := []SemanticToken{
		{Line: 0, StartChar: 0, Length: 3, Type: TokenKeyword},  // [0, 3)
		{Line: 0, StartChar: 4, Length: 3, Type: TokenFunction}, // [4, 7)
		{Line: 0, StartChar: 8, Length: 3, Type: TokenVariable}, // [8, 11)
		{Line: 1, StartChar: 2, Length: 4, Type: TokenVariable}, // [2, 6)
		{Line: 2, StartChar: 0, Length: 5, Type: TokenVariable}, // [0, 5)
	}

	tests := []struct {
		name string
		rng  protocol.Range
		want []SemanticToken
	}{
		{
			name: "partial single line excludes outside columns",
			rng: protocol.Range{
				Start: protocol.Position{Line: 0, Character: 4},
				End:   protocol.Position{Line: 0, Character: 8},
			},
			want: []SemanticToken{tokens[1]},
		},
		{
			name: "multi-line checks start and end columns",
			rng: protocol.Range{
				Start: protocol.Position{Line: 0, Character: 5},
				End:   protocol.Position{Line: 1, Character: 3},
			},
			want: []SemanticToken{tokens[1], tokens[2], tokens[3]},
		},
		{
			name: "end at column 0 excludes tokens on end line",
			rng: protocol.Range{
				Start: protocol.Position{Line: 0, Character: 0},
				End:   protocol.Position{Line: 2, Character: 0},
			},
			want: []SemanticToken{tokens[0], tokens[1], tokens[2], tokens[3]},
		},
		{
			name: "empty range returns nil",
			rng: protocol.Range{
				Start: protocol.Position{Line: 0, Character: 5},
				End:   protocol.Position{Line: 0, Character: 5},
			},
			want: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := filterTokensInRange(tokens, tc.rng)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("filterTokensInRange() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestSemanticTokens_CommentLengthUTF16(t *testing.T) {
	toks := tokenizeContent("x = 1 # 😀\n")
	for _, tk := range toks {
		if tk.Type == TokenComment && tk.Length != 4 {
			t.Errorf("comment length = %d, want 4 UTF-16 units", tk.Length)
		}
	}
}
