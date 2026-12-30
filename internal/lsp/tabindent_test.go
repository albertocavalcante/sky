package lsp

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// lspCall sends one request through Handle and returns the raw result and error.
func lspCall(t *testing.T, s *Server, method string, params any) (any, error) {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	return s.Handle(context.Background(), &Request{Method: method, ID: rawID(7), Params: raw})
}

// asJSON normalises a handler result so results can be compared structurally.
func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func tabTestServer(t *testing.T, uri, content string) *Server {
	t.Helper()
	s := NewServer(nil)
	openDoc(s, uri, content)
	return s
}

// posParams builds textDocument/position request params (the generated
// protocol structs embed their position fields).
func posParams(d protocol.TextDocumentIdentifier, p protocol.Position, extra map[string]any) map[string]any {
	m := map[string]any{"textDocument": d, "position": p}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func docAndPos(uri string, line, char uint32) (protocol.TextDocumentIdentifier, protocol.Position) {
	return protocol.TextDocumentIdentifier{Uri: uri}, protocol.Position{Line: line, Character: char}
}

// Each tab-indented document has a space-indented oracle in which every
// indentation tab became a single space. The two have identical byte offsets
// and UTF-16 columns, so every position-bearing answer must be identical.
type tabCase struct {
	name   string
	tabbed string
	oracle string
	// Cursor on the parameter or variable `a` used on the second line group.
	line, char uint32
}

var tabCases = []tabCase{
	{"tabs", "def f(a):\n\treturn a\n", "def f(a):\n return a\n", 1, 8},
	{"nested tabs", "def f(a):\n\tif a:\n\t\treturn a\n\treturn 0\n", "def f(a):\n if a:\n  return a\n return 0\n", 2, 9},
	{"tab then spaces", "def f(a):\n\tif a:\n\t    return a\n\treturn 0\n", "def f(a):\n if a:\n     return a\n return 0\n", 2, 12},
	{"spaces then tab", "def f(a):\n  \treturn a\n", "def f(a):\n   return a\n", 1, 9},
	{"crlf", "def f(a):\r\n\treturn a\r\n", "def f(a):\r\n return a\r\n", 1, 8},
	// "😀" is two UTF-16 units: the `a` after it is at column 12, not 11.
	{"utf16", "def f(a):\n\tx = \"😀\" + a\n\treturn x\n", "def f(a):\n x = \"😀\" + a\n return x\n", 1, 12},
	// Syntax newer than the legacy Starlark options: buildtools accepts it with
	// spaces, so tabs must not make the file lose its features.
	{"type annotations", "def f(x: int) -> str:\n\treturn x\n", "def f(x: int) -> str:\n return x\n", 1, 8},
	{"list annotation", "def f(x: list[int]):\n\treturn x\n", "def f(x: list[int]):\n return x\n", 1, 8},
	{"while", "def f(a):\n\twhile a:\n\t\ta = 0\n\treturn a\n", "def f(a):\n while a:\n  a = 0\n return a\n", 3, 8},
	{"set literal", "def f(a):\n\ts = {1, 2}\n\treturn a\n", "def f(a):\n s = {1, 2}\n return a\n", 2, 8},
	{"tab inside brackets", "x = [\n\t1,\n]\ndef f(a):\n\treturn a\n", "x = [\n 1,\n]\ndef f(a):\n return a\n", 4, 8},
}

func TestTabIndentedFeaturesMatchOracle(t *testing.T) {
	features := map[string]func(uri string, c tabCase) (string, any){
		"textDocument/hover": func(uri string, c tabCase) (string, any) {
			d, p := docAndPos(uri, c.line, c.char)
			return "textDocument/hover", posParams(d, p, nil)
		},
		"textDocument/definition": func(uri string, c tabCase) (string, any) {
			d, p := docAndPos(uri, c.line, c.char)
			return "textDocument/definition", posParams(d, p, nil)
		},
		"textDocument/references": func(uri string, c tabCase) (string, any) {
			d, p := docAndPos(uri, c.line, c.char)
			return "textDocument/references", posParams(d, p, map[string]any{"context": map[string]any{"includeDeclaration": true}})
		},
		"textDocument/documentSymbol": func(uri string, c tabCase) (string, any) {
			return "textDocument/documentSymbol", protocol.DocumentSymbolParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}}
		},
		"textDocument/foldingRange": func(uri string, c tabCase) (string, any) {
			return "textDocument/foldingRange", protocol.FoldingRangeParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}}
		},
		"textDocument/rename": func(uri string, c tabCase) (string, any) {
			d, p := docAndPos(uri, c.line, c.char)
			return "textDocument/rename", posParams(d, p, map[string]any{"newName": "renamed"})
		},
		"textDocument/prepareRename": func(uri string, c tabCase) (string, any) {
			d, p := docAndPos(uri, c.line, c.char)
			return "textDocument/prepareRename", posParams(d, p, nil)
		},
		"textDocument/semanticTokens/full": func(uri string, c tabCase) (string, any) {
			return "textDocument/semanticTokens/full", protocol.SemanticTokensParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}}
		},
	}
	const uri = "file:///tmp/does-not-exist-sky/tabs.star"
	for _, c := range tabCases {
		for name, build := range features {
			t.Run(c.name+"/"+name, func(t *testing.T) {
				method, params := build(uri, c)
				got, gotErr := lspCall(t, tabTestServer(t, uri, c.tabbed), method, params)
				want, wantErr := lspCall(t, tabTestServer(t, uri, c.oracle), method, params)
				if (gotErr == nil) != (wantErr == nil) {
					t.Fatalf("tab err = %v, oracle err = %v", gotErr, wantErr)
				}
				if g, w := asJSON(t, got), asJSON(t, want); g != w {
					t.Errorf("tab-indented result differs from the space-indented oracle\n got: %s\nwant: %s", g, w)
				}
			})
		}
	}
}

// The oracle comparison would pass if both sides were empty, so pin exact
// UTF-16 positions for the answers that matter.
func TestTabIndentedExactPositions(t *testing.T) {
	const uri = "file:///tmp/does-not-exist-sky/tabs.star"
	src := "def f(a):\n\tx = \"😀\" + a\n\treturn x\n"
	s := tabTestServer(t, uri, src)
	d, p := docAndPos(uri, 1, 12) // the `a` after the emoji

	t.Run("definition", func(t *testing.T) {
		res, err := lspCall(t, s, "textDocument/definition", posParams(d, p, nil))
		if err != nil {
			t.Fatal(err)
		}
		locs, _ := res.([]protocol.Location)
		want := []protocol.Location{{Uri: uri, Range: protocol.Range{
			Start: protocol.Position{Line: 0, Character: 6}, End: protocol.Position{Line: 0, Character: 7},
		}}}
		if !reflect.DeepEqual(locs, want) {
			t.Errorf("definition = %+v, want %+v", res, want)
		}
	})

	t.Run("references", func(t *testing.T) {
		res, err := lspCall(t, s, "textDocument/references", posParams(d, p, map[string]any{"context": map[string]any{"includeDeclaration": true}}))
		if err != nil {
			t.Fatal(err)
		}
		locs, _ := res.([]protocol.Location)
		got := []protocol.Range{}
		for _, l := range locs {
			got = append(got, l.Range)
		}
		want := []protocol.Range{
			{Start: protocol.Position{Line: 0, Character: 6}, End: protocol.Position{Line: 0, Character: 7}},
			{Start: protocol.Position{Line: 1, Character: 12}, End: protocol.Position{Line: 1, Character: 13}},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("references = %+v, want %+v", got, want)
		}
	})

	t.Run("rename", func(t *testing.T) {
		// Exercise a local binding: top-level function parameters may be used
		// by other files and require a complete workspace rename.
		src := "def f():\n\tx = 1\n\treturn \"😀\" + x\n"
		s := tabTestServer(t, uri, src)
		d, p := docAndPos(uri, 2, 15)
		res, err := lspCall(t, s, "textDocument/rename", posParams(d, p, map[string]any{"newName": "b"}))
		if err != nil {
			t.Fatalf("rename failed: %v", err)
		}
		edit, ok := res.(*protocol.WorkspaceEdit)
		if !ok || edit == nil {
			t.Fatalf("rename result = %T %v", res, res)
		}
		got := []protocol.Range{}
		for _, e := range edit.Changes[uri] {
			got = append(got, e.Range)
		}
		want := []protocol.Range{
			{Start: protocol.Position{Line: 1, Character: 1}, End: protocol.Position{Line: 1, Character: 2}},
			{Start: protocol.Position{Line: 2, Character: 15}, End: protocol.Position{Line: 2, Character: 16}},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("rename edits = %+v, want %+v", got, want)
		}
		// Applying the edits to the original buffer keeps it a file that go.starlark.net accepts.
		renamed := src
		for i := len(edit.Changes[uri]) - 1; i >= 0; i-- {
			e := edit.Changes[uri][i]
			renamed = applyContentChange(renamed, contentChange{Range: &e.Range, Text: e.NewText})
		}
		if _, err := syntax.Parse("r.star", renamed, 0); err != nil || strings.Count(renamed, "\t") != strings.Count(src, "\t") {
			t.Errorf("renamed file invalid or lost its tabs: %v\n%q", err, renamed)
		}
	})

	t.Run("symbols and folding", func(t *testing.T) {
		res, err := lspCall(t, s, "textDocument/documentSymbol", protocol.DocumentSymbolParams{TextDocument: d})
		if err != nil {
			t.Fatal(err)
		}
		syms, _ := res.([]protocol.DocumentSymbol)
		if len(syms) != 1 || syms[0].Name != "f" {
			t.Errorf("symbols = %+v, want [f]", res)
		}
		res, err = lspCall(t, s, "textDocument/foldingRange", protocol.FoldingRangeParams{TextDocument: d})
		if err != nil {
			t.Fatal(err)
		}
		folds, _ := res.([]protocol.FoldingRange)
		if len(folds) != 1 || folds[0].StartLine != 0 || folds[0].EndLine != 2 {
			t.Errorf("folding = %+v, want one range 0-2", res)
		}
	})

	t.Run("hover", func(t *testing.T) {
		res, err := lspCall(t, s, "textDocument/hover", posParams(d, p, nil))
		if err != nil {
			t.Fatal(err)
		}
		if res == nil || reflect.ValueOf(res).IsNil() {
			t.Fatal("hover on a tab-indented parameter use returned nothing")
		}
	})
}

// A tab-indented file that cannot be analysed must say so: the unsupported
// mixture is reported as a diagnostic, never as silent emptiness.
func TestUnanalysableIndentationIsDiagnosed(t *testing.T) {
	const uri = "file:///tmp/does-not-exist-sky/mixed.star"
	// 4 spaces, then a tab one level deeper: no same-length rewrite exists.
	src := "def f(a):\n    if a:\n\treturn a\n"
	s, out := publishRecorder(t)
	openDoc(s, uri, src)
	s.publishDiagnostics(context.Background(), uri, src)

	var found *protocol.Diagnostic
	for _, m := range decodeResponses(t, out.String()) {
		if string(m["method"]) != `"textDocument/publishDiagnostics"` {
			continue
		}
		var p protocol.PublishDiagnosticsParams
		if err := json.Unmarshal(m["params"], &p); err != nil {
			t.Fatal(err)
		}
		for i, d := range p.Diagnostics {
			if raw, _ := json.Marshal(d.Code); strings.Contains(string(raw), "mixed-indentation") {
				found = &p.Diagnostics[i]
			}
		}
	}
	if found == nil {
		t.Fatalf("no mixed-indentation diagnostic published; output: %s", out.String())
	}
	if found.Range.Start.Line != 2 {
		t.Errorf("diagnostic line = %d, want 2 (the tab-indented line)", found.Range.Start.Line)
	}

	// Rename must explain, not just say "syntax errors".
	d, p := docAndPos(uri, 2, 8)
	_, err := lspCall(t, s, "textDocument/rename", posParams(d, p, map[string]any{"newName": "b"}))
	if err == nil || !strings.Contains(err.Error(), "indentation") {
		t.Errorf("rename error = %v, want one mentioning indentation", err)
	}
}

func TestSpaceIndentedFilesGetNoIndentationDiagnostic(t *testing.T) {
	const uri = "file:///tmp/does-not-exist-sky/spaces.star"
	src := "def f(a):\n    if a:\n        return a\n"
	s, out := publishRecorder(t)
	openDoc(s, uri, src)
	s.publishDiagnostics(context.Background(), uri, src)
	if strings.Contains(out.String(), "mixed-indentation") {
		t.Errorf("space-indented file got an indentation diagnostic: %s", out.String())
	}
}

// The buildtools parser does not count tabs, so in a file of Bazel formatting
// returns no edits, never an LSP error, and a diagnostic on the file says why.
func TestFormattingTabIndentedReturnsNoEditsAndDiagnoses(t *testing.T) {
	const uri = "file:///tmp/does-not-exist-sky/tabs.bzl"
	for _, src := range []string{
		"def f(a):\n\treturn a\n",
		"def f(a):\n\t    if a:\n\t\treturn 1\n",
	} {
		s, out := publishRecorder(t)
		openDoc(s, uri, src)
		res, err := lspCall(t, s, "textDocument/formatting", protocol.DocumentFormattingParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
		})
		if err != nil {
			t.Fatalf("%q: formatting returned an error: %v", src, err)
		}
		if edits, _ := res.([]protocol.TextEdit); len(edits) != 0 {
			t.Errorf("%q: edits = %+v, want none", src, edits)
		}
		s.publishDiagnostics(context.Background(), uri, src)
		if d := findDiagnostic(t, out.String(), "tab-indentation"); d == nil {
			t.Errorf("%q: no tab-indentation diagnostic", src)
		} else if !strings.Contains(d.Message, "formatter") {
			t.Errorf("message = %q, want it to mention the formatter", d.Message)
		}
	}
}

// In a plain file only line ends and blank lines are cleaned. The diagnostic
// says so, and one message per file does, also for a file without tabs.
func TestFormattingLightlyTellsTheUserOnce(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"tabs.star", "def f(a):\n\treturn  a  \n", "def f(a):\n\treturn  a\n"},
		{"Tiltfile", "x = b'a'  \n", "x = b'a'\n"},
	} {
		uri := "file:///tmp/does-not-exist-sky/" + tc.name
		s, out := publishRecorder(t)
		openDoc(s, uri, tc.src)
		for range 2 {
			res, err := lspCall(t, s, "textDocument/formatting", protocol.DocumentFormattingParams{
				TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			})
			if edits, _ := res.([]protocol.TextEdit); err != nil || len(edits) != 1 || edits[0].NewText != tc.want {
				t.Fatalf("%s: got %+v, %v, want %q", tc.name, res, err, tc.want)
			}
		}
		if got := strings.Count(out.String(), tc.name+": only spaces at line ends"); got != 1 {
			t.Errorf("%s: %d messages, want 1: %s", tc.name, got, out.String())
		}
		s.publishDiagnostics(context.Background(), uri, tc.src)
		d := findDiagnostic(t, out.String(), "tab-indentation")
		if tabs := strings.Contains(tc.src, "\t"); (d != nil) != tabs || tabs && !strings.Contains(d.Message, "cleans only") {
			t.Errorf("%s: diagnostic %+v", tc.name, d)
		}
	}
}

// A file Starlark itself rejects gets the syntax-error path, not the tab message.
func TestFormattingInvalidTabFileIsASyntaxError(t *testing.T) {
	const uri = "file:///tmp/does-not-exist-sky/bad.star"
	src := "def f(a):\n\tif a:\n\t\ty = 1\n\t    z = 2\n"
	s, out := publishRecorder(t)
	openDoc(s, uri, src)
	res, err := lspCall(t, s, "textDocument/formatting", protocol.DocumentFormattingParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
	})
	if edits, _ := res.([]protocol.TextEdit); err != nil || len(edits) != 0 {
		t.Fatalf("formatting = %v, %v; want no edits and no error", res, err)
	}
	s.publishDiagnostics(context.Background(), uri, src)
	if d := findDiagnostic(t, out.String(), "tab-indentation"); d != nil {
		t.Errorf("tab-indentation diagnostic on a file Starlark rejects: %+v", d)
	}
	if _, err := parseStarlarkFile([]byte(src), "bad.star", filekind.KindStarlark); err == nil {
		t.Error("features would run on a file go.starlark.net rejects")
	}
}

func findDiagnostic(t *testing.T, out, code string) *protocol.Diagnostic {
	t.Helper()
	for _, m := range decodeResponses(t, out) {
		if string(m["method"]) != `"textDocument/publishDiagnostics"` {
			continue
		}
		var p protocol.PublishDiagnosticsParams
		if err := json.Unmarshal(m["params"], &p); err != nil {
			t.Fatal(err)
		}
		for i, d := range p.Diagnostics {
			if raw, _ := json.Marshal(d.Code); strings.Contains(string(raw), `"`+code+`"`) {
				return &p.Diagnostics[i]
			}
		}
	}
	return nil
}

// Every edit the server offers for a tab-indented file must leave a file that
// still parses; quick-fixes derived from the shadow copy would not. A fix that
// touches no indentation is still offered.
func TestEditsOnTabIndentedFilesKeepFileValid(t *testing.T) {
	const uri = "file:///tmp/does-not-exist-sky/fix.bzl"
	tests := []struct {
		src  string
		want []string // the file after each offered quick-fix
	}{
		{src: "\"\"\"Doc.\"\"\"\n\ndef f(a, b):\n\tx = []\n\tx += [a]\n\tfor i in b:\n\t\tx = x + [i]\n\treturn x\n"},
		{src: "\"\"\"Doc.\"\"\"\n\nd = {\n\t\"b\": 1,\n\t\"a\": 2,\n}\ndef f():\n\treturn d\n"},
		{src: "\"\"\"Doc.\"\"\"\n\ndef f(a):\n\tif a:\n\t\tprint(a)\n\treturn a\n"},
		// The only fix for this one would change the indented lines.
		{src: "\"\"\"Doc.\"\"\"\n\ndef f():\n\tY = attr.label(cfg = \"host\")\n\treturn Y\n"},
		{
			src:  "\"\"\"Doc.\"\"\"\n\ndef f(a):\n\treturn a\n\nX = attr.label(cfg = \"host\")\n",
			want: []string{"\"\"\"Doc.\"\"\"\n\ndef f(a):\n\treturn a\n\nX = attr.label(cfg = \"exec\")\n"},
		},
	}
	for _, tt := range tests {
		if _, err := syntax.Parse("fix.bzl", tt.src, 0); err != nil {
			t.Fatalf("go.starlark.net rejects the test input: %v", err)
		}
		s := newBazelLintServer()
		openDoc(s, uri, tt.src)
		lines := strings.Count(tt.src, "\n")
		res, err := lspCall(t, s, "textDocument/codeAction", map[string]any{
			"textDocument": protocol.TextDocumentIdentifier{Uri: uri},
			"range":        protocol.Range{End: protocol.Position{Line: uint32(lines + 1)}},
			"context":      map[string]any{"diagnostics": []any{}},
		})
		if err != nil {
			t.Fatal(err)
		}
		actions, _ := res.([]protocol.CodeAction)
		var fixed []string
		for _, a := range actions {
			got := tt.src
			for _, edit := range a.Edit.Changes[uri] {
				got = applyContentChange(got, contentChange{Range: &edit.Range, Text: edit.NewText})
			}
			if _, err := syntax.Parse("fix.bzl", got, 0); err != nil {
				t.Errorf("%s corrupts the file: %v\n%q", a.Title, err, got)
			}
			fixed = append(fixed, got)
		}
		if !slices.Equal(fixed, tt.want) {
			t.Errorf("%q: files after the quick-fixes = %q, want %q", tt.src, fixed, tt.want)
		}
	}
}

// Tabs outside indentation are formatted exactly like skyfmt does.
func TestFormattingTabsInsideBracketsMatchesCLI(t *testing.T) {
	const uri = "file:///tmp/does-not-exist-sky/tabs.star"
	s := tabTestServer(t, uri, "x = [\n\t1,\n]\n")
	res, err := lspCall(t, s, "textDocument/formatting", protocol.DocumentFormattingParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
	})
	if err != nil {
		t.Fatal(err)
	}
	edits, _ := res.([]protocol.TextEdit)
	if len(edits) != 1 || edits[0].NewText != "x = [\n    1,\n]\n" {
		t.Errorf("edits = %+v", res)
	}
}

// A parameter named like a module shadows the module in completions, also
// when the enclosing block is tab-indented (#155).
func TestModuleShadowingInTabIndentedBuffer(t *testing.T) {
	s := newBundledServer()
	const uri = "file:///ws/main.star"
	for _, c := range []struct {
		name, content string
		wantEncode    bool
	}{
		{"spaces", "def f(json):\n    return json.en", false},
		{"tab", "def f(json):\n\treturn json.en", false},
		{"tab, nothing shadows", "def f(x):\n\treturn json.en", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := slices.Contains(labels(complete(t, s, uri, c.content)), "encode")
			if got != c.wantEncode {
				t.Errorf("encode offered = %v, want %v", got, c.wantEncode)
			}
		})
	}
}

// Signature help and completion read the call under the cursor; both must see
// the same tree for a tab-indented body as for the space-indented oracle.
func TestTabIndentedSignatureHelpAndCompletion(t *testing.T) {
	const uri = "file:///tmp/does-not-exist-sky/sig.star"
	tabbed := "def g(x, y):\n\treturn x\ndef f(a):\n\treturn g(a, )\n"
	oracle := "def g(x, y):\n return x\ndef f(a):\n return g(a, )\n"
	d, p := docAndPos(uri, 3, 12) // after "a, " inside g( )
	for _, method := range []string{"textDocument/signatureHelp", "textDocument/completion"} {
		t.Run(method, func(t *testing.T) {
			got, err := lspCall(t, tabTestServer(t, uri, tabbed), method, posParams(d, p, nil))
			if err != nil {
				t.Fatal(err)
			}
			want, err := lspCall(t, tabTestServer(t, uri, oracle), method, posParams(d, p, nil))
			if err != nil {
				t.Fatal(err)
			}
			if g, w := asJSON(t, got), asJSON(t, want); g != w {
				t.Errorf("tab-indented result differs from the oracle\n got: %s\nwant: %s", g, w)
			}
			if method == "textDocument/signatureHelp" {
				if sh, _ := got.(*protocol.SignatureHelp); sh == nil || len(sh.Signatures) == 0 ||
					sh.ActiveParameter == nil || *sh.ActiveParameter != 1 {
					t.Errorf("signature help = %s, want g(x, y) with y active", asJSON(t, got))
				}
			}
		})
	}
}

// Dialect syntax in a tab-indented file keeps its features, like its
// space-indented twin. (buildtools rejects `while` with spaces too, so that
// case only checks that both twins agree.)
func TestTabIndentedDialectSyntaxKeepsFeatures(t *testing.T) {
	const uri = "file:///tmp/does-not-exist-sky/dialect.star"
	for _, c := range tabCases {
		switch c.name {
		case "type annotations", "list annotation", "set literal":
		default:
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			s := tabTestServer(t, uri, c.tabbed)
			res, err := lspCall(t, s, "textDocument/documentSymbol", protocol.DocumentSymbolParams{
				TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			})
			if syms, _ := res.([]protocol.DocumentSymbol); err != nil || len(syms) != 1 || syms[0].Name != "f" {
				t.Errorf("symbols = %v, %v; want [f]", res, err)
			}
			d, p := docAndPos(uri, c.line, c.char)
			res, err = lspCall(t, s, "textDocument/definition", posParams(d, p, nil))
			if locs, _ := res.([]protocol.Location); err != nil || len(locs) != 1 {
				t.Errorf("definition = %v, %v; want one location", res, err)
			}
		})
	}
}

func TestQuickFixFilterOnTabIndentedFiles(t *testing.T) {
	content := "x = 1\ndef f():\n\ty = 2  \n\treturn y\n"
	// byte offsets: line 2 starts at 15, its indentation is [15,16).
	lines := indentLines([]byte(content))
	tests := []struct {
		name       string
		start, end int
		text       string
		want       bool
	}{
		{"inside a line, no newline", 18, 19, "3", true},
		{"covers a tab indentation", 10, 20, "x", false},
		{"insertion after the indentation", 16, 16, "z", true},
		{"single line with newline in text", 18, 19, "a\nb", false},
	}
	for _, tt := range tests {
		if got := replacementSafeOnTabIndented(lines, tt.start, tt.end, tt.text); got != tt.want {
			t.Errorf("%s: safe = %v, want %v", tt.name, got, tt.want)
		}
	}
}

// Only indentation errors mark a file as rejected; any other syntax the
// oracle does not know takes the same path as in a space-indented file.
func TestRejectedOnlyForIndentationErrors(t *testing.T) {
	for _, src := range []string{
		"def f(x: int) -> str:\n\treturn x\n",
		"def f(x: list[int]):\n\treturn x\n",
		"def f(a):\n\twhile a:\n\t\ta = 0\n",
		"def f(a):\n\ts = {1, 2}\n",
		"def f(a):\n\treturn a +\n", // a syntax error that is not about indentation
	} {
		if analyzeIndentation([]byte(src)).Rejected {
			t.Errorf("%q: marked Rejected", src)
		}
	}
}

func TestFormattingNoteClearedOnDidClose(t *testing.T) {
	const (
		uri = "file:///tmp/does-not-exist-sky/close-tabs.star"
		src = "def f(a):\n\treturn  a  \n"
	)
	s, out := publishRecorder(t)
	openDoc(s, uri, src)
	if _, err := lspCall(t, s, "textDocument/formatting", protocol.DocumentFormattingParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
	}); err != nil {
		t.Fatal(err)
	}
	s.mu.RLock()
	hasBefore := s.formatNotes[uri]
	s.mu.RUnlock()
	if !hasBefore {
		t.Fatal("expected formatNotes entry after formatting tab-indented file")
	}

	if _, err := lspCall(t, s, "textDocument/didClose", protocol.DidCloseTextDocumentParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
	}); err != nil {
		t.Fatal(err)
	}
	s.mu.RLock()
	_, hasAfter := s.formatNotes[uri]
	s.mu.RUnlock()
	if hasAfter {
		t.Fatal("formatNotes leaked entry after didClose")
	}
	if got := strings.Count(out.String(), "close-tabs.star: only spaces at line ends"); got != 1 {
		t.Fatalf("got %d notes before reopen, want 1", got)
	}
}
