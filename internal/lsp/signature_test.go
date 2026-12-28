package lsp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
)

// TestSignatureHelp_BuiltinFunction tests signature help for builtin functions.
func TestSignatureHelp_BuiltinFunction(t *testing.T) {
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
		Content: "print(",
	}
	server.mu.Unlock()

	params := protocol.SignatureHelpParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 0, Character: 6}, // cursor after "("
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := server.handleSignatureHelp(context.Background(), paramsJSON, nil)
	if err != nil {
		t.Fatalf("handleSignatureHelp() error = %v", err)
	}

	if result == nil {
		t.Fatal("handleSignatureHelp() returned nil for builtin function")
	}

	sigHelp, ok := result.(*protocol.SignatureHelp)
	if !ok {
		t.Fatalf("handleSignatureHelp() returned %T, want *protocol.SignatureHelp", result)
	}

	if len(sigHelp.Signatures) == 0 {
		t.Fatal("expected at least one signature")
	}

	// Check the signature contains "print"
	sig := sigHelp.Signatures[0]
	if !strings.Contains(sig.Label, "print") {
		t.Errorf("signature label should contain 'print', got: %s", sig.Label)
	}

	// Check parameters are present
	if len(sig.Parameters) == 0 {
		t.Error("expected parameters in signature")
	}
}

// TestSignatureHelp_ActiveParameter tests that the active parameter is correctly identified.
func TestSignatureHelp_ActiveParameter(t *testing.T) {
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
		Content: `range(1, `, // cursor after first comma - should highlight second param
	}
	server.mu.Unlock()

	params := protocol.SignatureHelpParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 0, Character: 9}, // cursor after ", "
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := server.handleSignatureHelp(context.Background(), paramsJSON, nil)
	if err != nil {
		t.Fatalf("handleSignatureHelp() error = %v", err)
	}

	if result == nil {
		t.Fatal("handleSignatureHelp() returned nil")
	}

	sigHelp := result.(*protocol.SignatureHelp)
	if *sigHelp.ActiveParameter != 1 {
		t.Errorf("ActiveParameter = %d, want 1 (second param)", *sigHelp.ActiveParameter)
	}
}

// TestSignatureHelp_NestedCalls tests that nested calls show the innermost function signature.
func TestSignatureHelp_NestedCalls(t *testing.T) {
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
		Content: "print(len(", // cursor inside len() - should show len signature, not print
	}
	server.mu.Unlock()

	params := protocol.SignatureHelpParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 0, Character: 10}, // cursor after "len("
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := server.handleSignatureHelp(context.Background(), paramsJSON, nil)
	if err != nil {
		t.Fatalf("handleSignatureHelp() error = %v", err)
	}

	if result == nil {
		t.Fatal("handleSignatureHelp() returned nil")
	}

	sigHelp := result.(*protocol.SignatureHelp)
	if len(sigHelp.Signatures) == 0 {
		t.Fatal("expected at least one signature")
	}

	// Should show len(), not print()
	sig := sigHelp.Signatures[0]
	if !strings.Contains(sig.Label, "len") {
		t.Errorf("signature should be for 'len', got: %s", sig.Label)
	}
	if strings.Contains(sig.Label, "print") {
		t.Errorf("signature should NOT be for 'print' when inside len(), got: %s", sig.Label)
	}
}

// TestSignatureHelp_UserDefinedFunction tests signature help for user-defined functions.
func TestSignatureHelp_UserDefinedFunction(t *testing.T) {
	server := NewServer(nil) // Use real server with default provider

	uri := string("file:///test.star")
	code := `def my_func(name, value=None):
    """Do something useful.

    Args:
        name: The name to use.
        value: Optional value.
    """
    pass

my_func(`
	server.mu.Lock()
	server.initialized = true
	server.documents[uri] = &Document{
		URI:     uri,
		Version: 1,
		Content: code,
	}
	server.mu.Unlock()

	params := protocol.SignatureHelpParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 9, Character: 8}, // cursor after "my_func("
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := server.handleSignatureHelp(context.Background(), paramsJSON, nil)
	if err != nil {
		t.Fatalf("handleSignatureHelp() error = %v", err)
	}

	if result == nil {
		t.Fatal("handleSignatureHelp() returned nil for user-defined function")
	}

	sigHelp := result.(*protocol.SignatureHelp)
	if len(sigHelp.Signatures) == 0 {
		t.Fatal("expected at least one signature for user-defined function")
	}

	sig := sigHelp.Signatures[0]
	if !strings.Contains(sig.Label, "my_func") {
		t.Errorf("signature label should contain 'my_func', got: %s", sig.Label)
	}

	// Check that parameters are present
	if len(sig.Parameters) < 2 {
		t.Errorf("expected at least 2 parameters (name, value), got %d", len(sig.Parameters))
	}

	// Check documentation is present
	if sig.Documentation.Value != nil {
		docStr, ok := sig.Documentation.Value.(string)
		if ok && !strings.Contains(docStr, "useful") {
			t.Logf("Documentation: %v", sig.Documentation)
		}
	}
}

// TestSignatureHelp_OutsideCall tests that no signature help is returned outside function calls.
func TestSignatureHelp_OutsideCall(t *testing.T) {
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
		Content: "x = 1",
	}
	server.mu.Unlock()

	params := protocol.SignatureHelpParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 0, Character: 5}, // cursor at end of "x = 1"
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := server.handleSignatureHelp(context.Background(), paramsJSON, nil)
	if err != nil {
		t.Fatalf("handleSignatureHelp() error = %v", err)
	}

	// Result can be nil or empty SignatureHelp outside function calls
	if result != nil {
		sigHelp, ok := result.(*protocol.SignatureHelp)
		if ok && len(sigHelp.Signatures) > 0 {
			t.Errorf("expected no signatures outside function calls, got %d", len(sigHelp.Signatures))
		}
	}
}

// TestSignatureHelp_ClosedParen tests that no signature help is shown after closing paren.
func TestSignatureHelp_ClosedParen(t *testing.T) {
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

	params := protocol.SignatureHelpParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 0, Character: 8}, // cursor after ")"
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := server.handleSignatureHelp(context.Background(), paramsJSON, nil)
	if err != nil {
		t.Fatalf("handleSignatureHelp() error = %v", err)
	}

	// Result should be nil or empty after closing paren
	if result != nil {
		sigHelp, ok := result.(*protocol.SignatureHelp)
		if ok && len(sigHelp.Signatures) > 0 {
			t.Errorf("expected no signatures after closing paren, got %d", len(sigHelp.Signatures))
		}
	}
}

// TestSignatureHelp_MultipleParameters tests correct parameter highlighting with multiple params.
func TestSignatureHelp_MultipleParameters(t *testing.T) {
	provider := &mockProvider{
		builtins: testBuiltins(),
		dialects: []string{"starlark"},
	}
	server := NewServerWithProvider(nil, provider)

	tests := []struct {
		name       string
		content    string
		cursorCol  uint32
		wantActive uint32
	}{
		{
			name:       "first param",
			content:    "range(",
			cursorCol:  6,
			wantActive: 0,
		},
		{
			name:       "second param",
			content:    "range(1, ",
			cursorCol:  9,
			wantActive: 1,
		},
		{
			name:       "third param",
			content:    "range(1, 10, ",
			cursorCol:  13,
			wantActive: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			uri := string("file:///test.star")
			server.mu.Lock()
			server.documents[uri] = &Document{
				URI:     uri,
				Version: 1,
				Content: tt.content,
			}
			server.mu.Unlock()

			params := protocol.SignatureHelpParams{
				TextDocumentPositionParams: protocol.TextDocumentPositionParams{
					TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
					Position:     protocol.Position{Line: 0, Character: tt.cursorCol},
				},
			}
			paramsJSON, _ := json.Marshal(params)

			result, err := server.handleSignatureHelp(context.Background(), paramsJSON, nil)
			if err != nil {
				t.Fatalf("handleSignatureHelp() error = %v", err)
			}

			if result == nil {
				t.Fatal("handleSignatureHelp() returned nil")
			}

			sigHelp := result.(*protocol.SignatureHelp)
			if *sigHelp.ActiveParameter != tt.wantActive {
				t.Errorf("ActiveParameter = %d, want %d", *sigHelp.ActiveParameter, tt.wantActive)
			}
		})
	}
}

// TestSignatureHelp_BuiltinType tests signature help for builtin type constructors like dict().
func TestSignatureHelp_BuiltinType(t *testing.T) {
	provider := &mockProvider{
		builtins: builtins.Builtins{
			Types: []builtins.TypeDef{
				{
					Name: "dict",
					Doc:  "Dictionary type for key-value storage",
				},
			},
			Functions: []builtins.Signature{
				{
					Name:       "dict",
					Doc:        "Creates a new dictionary",
					ReturnType: "dict",
					Params: []builtins.Param{
						{Name: "pairs", Type: "iterable", Default: "[]"},
						{Name: "kwargs", KWArgs: true},
					},
				},
			},
		},
		dialects: []string{"starlark"},
	}
	server := NewServerWithProvider(nil, provider)

	uri := string("file:///test.star")
	server.mu.Lock()
	server.initialized = true
	server.documents[uri] = &Document{
		URI:     uri,
		Version: 1,
		Content: "x = dict(",
	}
	server.mu.Unlock()

	params := protocol.SignatureHelpParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 0, Character: 9}, // cursor after "dict("
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := server.handleSignatureHelp(context.Background(), paramsJSON, nil)
	if err != nil {
		t.Fatalf("handleSignatureHelp() error = %v", err)
	}

	if result == nil {
		t.Fatal("handleSignatureHelp() returned nil for builtin type")
	}

	sigHelp := result.(*protocol.SignatureHelp)
	if len(sigHelp.Signatures) == 0 {
		t.Fatal("expected at least one signature for dict()")
	}

	sig := sigHelp.Signatures[0]
	if !strings.Contains(sig.Label, "dict") {
		t.Errorf("signature label should contain 'dict', got: %s", sig.Label)
	}
}

// TestSignatureHelp_MultilineCall tests signature help works across multiple lines.
func TestSignatureHelp_MultilineCall(t *testing.T) {
	provider := &mockProvider{
		builtins: testBuiltins(),
		dialects: []string{"starlark"},
	}
	server := NewServerWithProvider(nil, provider)

	uri := string("file:///test.star")
	code := `range(
    "hello",
    `
	server.mu.Lock()
	server.initialized = true
	server.documents[uri] = &Document{
		URI:     uri,
		Version: 1,
		Content: code,
	}
	server.mu.Unlock()

	params := protocol.SignatureHelpParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 2, Character: 4}, // cursor on line 3
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := server.handleSignatureHelp(context.Background(), paramsJSON, nil)
	if err != nil {
		t.Fatalf("handleSignatureHelp() error = %v", err)
	}

	if result == nil {
		t.Fatal("handleSignatureHelp() returned nil for multiline call")
	}

	sigHelp := result.(*protocol.SignatureHelp)
	if len(sigHelp.Signatures) == 0 {
		t.Fatal("expected signature help in multiline call")
	}

	sig := sigHelp.Signatures[0]
	if !strings.Contains(sig.Label, "range") {
		t.Errorf("signature should be for 'range', got: %s", sig.Label)
	}

	// Should be on second parameter (after the comma)
	if *sigHelp.ActiveParameter != 1 {
		t.Errorf("ActiveParameter = %d, want 1 (second param after comma)", *sigHelp.ActiveParameter)
	}
}

// TestSignatureHelp_StringWithComma tests that commas inside strings don't affect parameter count.
func TestSignatureHelp_StringWithComma(t *testing.T) {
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
		Content: `range("a, b, c", `, // commas inside string should not count
	}
	server.mu.Unlock()

	params := protocol.SignatureHelpParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 0, Character: 17}, // cursor after the real comma
		},
	}
	paramsJSON, _ := json.Marshal(params)

	result, err := server.handleSignatureHelp(context.Background(), paramsJSON, nil)
	if err != nil {
		t.Fatalf("handleSignatureHelp() error = %v", err)
	}

	if result == nil {
		t.Fatal("handleSignatureHelp() returned nil")
	}

	sigHelp := result.(*protocol.SignatureHelp)
	// Should be on second parameter (only one real comma)
	if *sigHelp.ActiveParameter != 1 {
		t.Errorf("ActiveParameter = %d, want 1 (commas in string should not count)", *sigHelp.ActiveParameter)
	}
}

// TestSignatureHelp_InitializeCapability tests that SignatureHelpProvider is advertised.
func TestSignatureHelp_InitializeCapability(t *testing.T) {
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

	sigProvider := capabilities["signatureHelpProvider"]
	if sigProvider == nil {
		t.Fatal("SignatureHelpProvider capability should be advertised")
	}

	// Check trigger characters - need to marshal/unmarshal to access
	sigProviderBytes, _ := json.Marshal(sigProvider)
	var sigOpts protocol.SignatureHelpOptions
	if err := json.Unmarshal(sigProviderBytes, &sigOpts); err != nil {
		t.Fatalf("failed to unmarshal SignatureHelpOptions: %v", err)
	}

	if sigOpts.TriggerCharacters == nil || len(sigOpts.TriggerCharacters) == 0 {
		t.Error("SignatureHelpProvider should have trigger characters")
	}

	// Check for "(" trigger
	hasParen := false
	for _, c := range sigOpts.TriggerCharacters {
		if c == "(" {
			hasParen = true
			break
		}
	}
	if !hasParen {
		t.Error("SignatureHelpProvider should trigger on '('")
	}

	// Check for "," trigger
	hasComma := false
	for _, c := range sigOpts.TriggerCharacters {
		if c == "," {
			hasComma = true
			break
		}
	}
	if !hasComma {
		t.Error("SignatureHelpProvider should trigger on ','")
	}
}

func TestFindCallContextLexicalRegression(t *testing.T) {
	for _, tc := range []struct {
		source, name string
		arg          int
	}{
		{`foo("hello, world`, "foo", 0},
		{"foo(1, # don't ( ,\n  2", "foo", 1},
		{"foo(1, # a, b\n  2", "foo", 1},
		{`foo("a#b", [1, 2], `, "foo", 2},
		{`foo(r"a\",b", `, "foo", 1},
		{"foo(\"\"\"a,\n#b\"\"\", ", "foo", 1},
		{"outer(café\r\n(", "café", 0},
		{"foo([bar(1, ", "bar", 1},
	} {
		t.Run(tc.source, func(t *testing.T) {
			line, col := offsetToPosition(tc.source, len(tc.source))
			got := findCallContext(tc.source, int(line), int(col))
			if got == nil || got.FunctionName != tc.name || got.ArgumentIndex != tc.arg {
				t.Errorf("got %+v, want %s arg %d", got, tc.name, tc.arg)
			}
		})
	}
}

func TestSignatureHelpZeroParametersRegression(t *testing.T) {
	help := buildSignatureHelp(&builtins.Signature{Name: "foo"}, 2)
	if help.ActiveParameter != nil {
		t.Errorf("zero parameters: got active parameter %v", *help.ActiveParameter)
	}
}

func TestSignatureHelpLocalShadowsBuiltinRegression(t *testing.T) {
	provider := &mockProvider{builtins: testBuiltins(), dialects: []string{"starlark"}}
	server := NewServerWithProvider(nil, provider)
	uri := "file:///test.star"
	content := "def print(local_arg):\n    pass\nprint("
	server.documents[uri] = &Document{URI: uri, Content: content}
	line, col := offsetToPosition(content, len(content))
	params, _ := json.Marshal(protocol.SignatureHelpParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}, Position: protocol.Position{Line: line, Character: col}}})
	result, err := server.handleSignatureHelp(context.Background(), params, nil)
	if err != nil || result == nil {
		t.Fatalf("got %v, %v", result, err)
	}
	if got := result.(*protocol.SignatureHelp).Signatures[0].Label; got != "print(local_arg)" {
		t.Errorf("got %q", got)
	}
}

func TestFindCallContextUnterminatedStringRecovery(t *testing.T) {
	content := "broken = \"unterminated\nfoo(1, "
	line, col := offsetToPosition(content, len(content))
	got := findCallContext(content, int(line), int(col))
	if got == nil || got.FunctionName != "foo" || got.ArgumentIndex != 1 {
		t.Fatalf("got %+v", got)
	}
}

func TestSignatureHelpLocalShadowIncompleteString(t *testing.T) {
	server := NewServerWithProvider(nil, &mockProvider{builtins: testBuiltins(), dialects: []string{"starlark"}})
	uri := "file:///test.star"
	content := "def print(local_arg):\n    pass\nouter(print(\"unfinished"
	server.documents[uri] = &Document{URI: uri, Content: content}
	line, col := offsetToPosition(content, len(content))
	params, _ := json.Marshal(protocol.SignatureHelpParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}, Position: protocol.Position{Line: line, Character: col}}})
	result, err := server.handleSignatureHelp(context.Background(), params, nil)
	if err != nil || result == nil {
		t.Fatalf("got %v, %v", result, err)
	}
	if got := result.(*protocol.SignatureHelp).Signatures[0].Label; got != "print(local_arg)" {
		t.Errorf("got %q", got)
	}
}

func TestFindCallContextNewlineOutsideBrackets(t *testing.T) {
	for _, src := range []string{
		"x = foo\n(1, 2)",
		"x = foo  # comment\n(1, 2)",
		"café\r\n(1)",
	} {
		t.Run(src, func(t *testing.T) {
			pos := strings.IndexByte(src, '(') + 1
			line, col := offsetToPosition(src, pos)
			if got := findCallContext(src, int(line), int(col)); got != nil {
				t.Errorf("findCallContext(%q) = %+v, want nil", src, got)
			}
		})
	}

	// Inside brackets or with explicit line continuation, a newline before "(" is still a call.
	for _, tc := range []struct {
		src  string
		want string
	}{
		{"f(g\n(1))", "g"},
		{"foo\\\n(1)", "foo"},
	} {
		t.Run(tc.src, func(t *testing.T) {
			pos := strings.LastIndexByte(tc.src, '(') + 1
			line, col := offsetToPosition(tc.src, pos)
			got := findCallContext(tc.src, int(line), int(col))
			if got == nil || got.FunctionName != tc.want {
				t.Errorf("findCallContext(%q) = %+v, want %q", tc.src, got, tc.want)
			}
		})
	}
}

func TestSignatureHelpDocstringRenderedAsEscapedMarkdown(t *testing.T) {
	src := strings.Join([]string{
		`def my_rule(name, srcs = []):`,
		`    """Builds <name> from srcs.`,
		``,
		`    Args:`,
		`        name: target name, e.g. my_lib_2.`,
		`        srcs: files matching *.cc and *.h.`,
		`    """`,
		`    pass`,
	}, "\n") + "\n"
	file, err := build.ParseDefault("defs.bzl", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	def := file.Stmt[0].(*build.DefStmt)
	help := buildSignatureHelp(defSignature(def), 0)
	mc, ok := help.Signatures[0].Documentation.Value.(protocol.MarkupContent)
	if !ok {
		t.Fatalf("expected MarkupContent, got %T", help.Signatures[0].Documentation.Value)
	}
	if mc.Kind != protocol.MarkupKindMarkdown {
		t.Errorf("kind = %q, want markdown", mc.Kind)
	}
	if strings.Contains(mc.Value, "<name>") {
		t.Errorf("raw HTML <name> leaked into signature doc:\n%s", mc.Value)
	}
	if !strings.Contains(mc.Value, "&lt;name>") {
		t.Errorf("expected escaped &lt;name> in signature doc:\n%s", mc.Value)
	}
	for line := range strings.SplitSeq(mc.Value, "\n") {
		if strings.HasPrefix(line, "    ") {
			t.Errorf("indented code-block line %q leaked into signature doc:\n%s", line, mc.Value)
		}
	}
	if !strings.Contains(mc.Value, "Args:") || !strings.Contains(mc.Value, "name:") {
		t.Errorf("expected Args and name in signature doc:\n%s", mc.Value)
	}
}

func TestSignatureHelpPreservesAdditionalDocstringSections(t *testing.T) {
	raw := "Summary.\n\nRaises:\n  Further <details>.\n  ValueError: Invalid <input>.\n\nNote:\n  Note <value>.\n\nWarning:\n  Warning <value>.\n\nTodo:\n  Todo <value>.\n\nSee Also:\n  See <value>.\n\nDeprecated:\n  Use <replacement>.\n"
	got := formatSignatureDoc(raw)
	for _, want := range []string{
		"Raises:", "Further &lt;details>", "ValueError: Invalid &lt;input>",
		"Note:", "Note &lt;value>", "Warning:", "Warning &lt;value>",
		"Todo:", "Todo &lt;value>", "See Also:", "See &lt;value>",
		"Deprecated:", "Use &lt;replacement>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("signature doc missing %q:\n%s", want, got)
		}
	}
}

func TestSignatureHelpRetainsRepeatedAndUnknownSections(t *testing.T) {
	raw := "Summary.\n\nNote:\n  First <note>.\n\nNote:\n  Second <note>.\n\nCustom:\n  Preserve <custom>.\n\nArgs:\n  malformed <arg> without colon\n"
	got := formatSignatureDoc(raw)
	for _, want := range []string{"First &lt;note>", "Second &lt;note>", "Custom:", "Preserve &lt;custom>", "malformed &lt;arg> without colon"} {
		if !strings.Contains(got, want) {
			t.Errorf("signature doc missing %q:\n%s", want, got)
		}
	}
}

func TestSignatureHelpPreservesNestedArgExample(t *testing.T) {
	raw := "Summary.\n\nArgs:\n    x: Example:\n\n        if ok:\n            use(x)\n"
	got := formatSignatureDoc(raw)
	if !strings.Contains(got, "if ok:\n          use(x)") {
		t.Errorf("nested example indentation lost:\n%s", got)
	}
}

func TestSignatureHelpPreservesFencedArgExamples(t *testing.T) {
	for _, fence := range []string{"```", "~~~"} {
		t.Run(fence, func(t *testing.T) {
			raw := "Summary.\n\nArgs:\n    x: example\n    " + fence + "python\n    if ok:\n        use(x)\n    " + fence + "\n"
			got := formatSignatureDoc(raw)
			if strings.Contains(got, "- if ok:") || !strings.Contains(got, "if ok:\n        use(x)") {
				t.Errorf("fenced example was changed:\n%s", got)
			}
		})
	}
}
