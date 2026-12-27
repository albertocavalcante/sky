package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// sigProvider adds modules and a namespace to the mock builtins.
type sigProvider struct{ mockProvider }

func (sigProvider) Modules(string, filekind.Kind) []builtins.TypeDef {
	return []builtins.TypeDef{{Name: "json", Methods: []builtins.Signature{{
		Name:   "encode",
		Params: []builtins.Param{{Name: "value", Required: true}, {Name: "indent"}},
	}}}}
}

func (sigProvider) SemanticRules(string, filekind.Kind) builtins.SemanticRules {
	return builtins.SemanticRules{Namespaces: []string{"native"}}
}

func sigBuiltins() builtins.Builtins {
	return builtins.Builtins{Functions: []builtins.Signature{
		{Name: "hash", Params: []builtins.Param{{Name: "value", Required: true}}},
		{Name: "java_library", Params: []builtins.Param{
			{Name: "applicable_licenses"}, {Name: "name", Required: true}, {Name: "srcs"},
		}},
		{Name: "cc_library", Params: []builtins.Param{
			{Name: "applicable_licenses"}, {Name: "name", Required: true}, {Name: "srcs"},
			{Name: "deps"}, {Name: "attrs", KWArgs: true},
		}},
		{Name: "sorted", Params: []builtins.Param{
			{Name: "items", Required: true}, {Name: "key"}, {Name: "reverse"},
		}},
		{Name: "print", Params: []builtins.Param{{Name: "args", Variadic: true}, {Name: "sep"}}},
	}}
}

// sigView is the JSON a client receives for a signature help response.
type sigView struct {
	Label  string
	Params []string
	// ActiveRaw is the activeParameter member as sent: "absent", "null" or a number.
	ActiveRaw string
	// Active is the label of the highlighted parameter, "" when none is.
	Active string
}

// signatureAt runs signature help at the single "|" in src and decodes the
// JSON response. The default client does not support a null active parameter.
func signatureAt(t *testing.T, name, src string, crlf bool) *sigView {
	t.Helper()
	return signatureWith(t, name, src, crlf, false, newSigServer)
}

func newSigServer() *Server {
	return NewServerWithProvider(nil, &sigProvider{mockProvider{builtins: sigBuiltins(), dialects: []string{"starlark"}}})
}

func signatureWith(t *testing.T, name, src string, crlf, nullable bool, newServer func() *Server) *sigView {
	t.Helper()
	if strings.Count(src, "|") != 1 {
		t.Fatalf("src needs exactly one cursor marker: %q", src)
	}
	offset := strings.Index(src, "|")
	src = strings.Replace(src, "|", "", 1)
	if crlf {
		src = strings.ReplaceAll(src[:offset], "\n", "\r\n") + "\x00" + strings.ReplaceAll(src[offset:], "\n", "\r\n")
		offset = strings.Index(src, "\x00")
		src = strings.Replace(src, "\x00", "", 1)
	}
	server := newServer()
	server.noActiveParameterSupport = nullable
	uri := "file:///" + name
	server.documents[uri] = &Document{URI: uri, Content: src}
	line, col := offsetToPosition(src, offset)
	params, _ := json.Marshal(protocol.SignatureHelpParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: uri}, Position: protocol.Position{Line: line, Character: col}}})
	result, err := server.handleSignatureHelp(context.Background(), params, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result == nil {
		return nil
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Signatures []struct {
			Label      string `json:"label"`
			Parameters []struct {
				Label string `json:"label"`
			} `json:"parameters"`
		} `json:"signatures"`
		ActiveParameter json.RawMessage `json:"activeParameter"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	view := &sigView{Label: wire.Signatures[0].Label, ActiveRaw: "absent"}
	for _, p := range wire.Signatures[0].Parameters {
		view.Params = append(view.Params, p.Label)
	}
	if wire.ActiveParameter != nil {
		view.ActiveRaw = string(wire.ActiveParameter)
		if i, err := strconv.Atoi(view.ActiveRaw); err == nil && i >= 0 && i < len(view.Params) {
			view.Active = view.Params[i]
		}
	}
	return view
}

// The defaults in a signature are the ones the user wrote, as hover shows them.
func TestSignatureHelpDefaults(t *testing.T) {
	long := strings.Repeat("x", 100)
	for _, tc := range []struct{ name, params, want string }{
		{"collections", `a=[1, 2], b={"k": 1}, c=-1, d=("x",)`, `a=[1, 2], b={"k": 1}, c=-1, d=("x",)`},
		{"empty collections", `a=[], b={}, c=()`, `a=[], b={}, c=()`},
		{"expressions", `a=X.y, b=g(1, k=2), c=1 + 2, d=not Z, e=lambda q: q`, `a=X.y, b=g(1, k=2), c=1 + 2, d=not Z, e=lambda q: q`},
		{"multiline with a comment", "a=[\n    1,  # one\n    2,\n]", "a=[1, 2]"},
		{"long value", `a="` + long + `"`, `a="` + long[:hoverDefaultLimit-4] + `...`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			def := "def f(" + tc.params + "):\n    pass\n"
			got := signatureAt(t, "a.star", def+"f(|", false)
			if got == nil || got.Label != "f("+tc.want+")" {
				t.Errorf("signature = %+v, want f(%s)", got, tc.want)
			}
			s := tabTestServer(t, "file:///a.star", def)
			s.initialized = true
			hover, err := lspCall(t, s, "textDocument/hover", map[string]any{
				"textDocument": map[string]any{"uri": "file:///a.star"}, "position": map[string]any{"line": 0, "character": 4}})
			if err != nil {
				t.Fatal(err)
			}
			text := hover.(*protocol.Hover).Contents.Value.(protocol.MarkupContent).Value
			if !strings.Contains(text, "def f("+tc.want+")") {
				t.Errorf("hover = %q, want def f(%s)", text, tc.want)
			}
		})
	}
}

func TestSignatureHelpActiveParameter(t *testing.T) {
	for _, tc := range []struct {
		name, file, src, label, active string
	}{
		{"keyword after positional", "a.star", "def foo(a, b=1, c=2):\n    pass\nfoo(1, c=|", "foo(a, b=1, c=2)", "c=2"},
		{"keyword first", "a.star", "def foo(a, b=1, c=2):\n    pass\nfoo(c=|", "foo(a, b=1, c=2)", "c=2"},
		{"keyword out of order", "a.star", "def foo(a, b=1, c=2):\n    pass\nfoo(b=1, a=|", "foo(a, b=1, c=2)", "a"},
		{"keyword with spaces", "a.star", "def foo(a, b=1, c=2):\n    pass\nfoo(1,   b  =  |", "foo(a, b=1, c=2)", "b=1"},
		{"keyword inside list value", "BUILD.bazel", "cc_library(name = \"x\", srcs = [|", "cc_library(applicable_licenses, name, srcs, deps, **attrs)", "srcs"},
		{"keyword after nested call", "BUILD.bazel", "cc_library(name = f(1, 2), srcs = |", "", "srcs"},
		{"unknown keyword goes to **kwargs", "BUILD.bazel", "cc_library(name = \"x\", custom = |", "", "**attrs"},
		{"unknown keyword without **kwargs", "a.star", "def foo(a, b=1):\n    pass\nfoo(zzz=|", "foo(a, b=1)", ""},
		{"comparison is not a keyword", "a.star", "def foo(a, b=1):\n    pass\nfoo(b == |", "foo(a, b=1)", "a"},
		{"lambda default is not a keyword", "a.star", "def foo(a, b=1):\n    pass\nfoo(lambda x=1: x, |", "foo(a, b=1)", "b=1"},
		{"positional second", "a.star", "def foo(a, b=1, c=2):\n    pass\nfoo(1, |", "foo(a, b=1, c=2)", "b=1"},
		{"*args swallows extra positionals", "a.star", "def foo(a, *args, k=1):\n    pass\nfoo(1, 2, 3, |", "foo(a, *args, k=1)", "*args"},
		{"keyword-only after *args", "a.star", "def foo(a, *args, k=1):\n    pass\nfoo(1, k=|", "foo(a, *args, k=1)", "k=1"},
		{"**kwargs gets unknown keyword", "a.star", "def foo(a, **kw):\n    pass\nfoo(1, x=|", "foo(a, **kw)", "**kw"},
		{"extra positional without *args", "a.star", "def foo(a):\n    pass\nfoo(1, 2, |", "foo(a)", ""},
		{"builtin variadic then keyword", "a.star", "print(1, 2, sep=|", "print(*args, sep)", "sep"},
		{"bare star keeps keyword-only out of positionals", "a.star", "def f(a, *, k=1):\n    pass\nf(1, |", "f(a, *, k=1)", ""},
		{"bare star keyword", "a.star", "def f(a, *, k=1):\n    pass\nf(1, k=|", "f(a, *, k=1)", "k=1"},
		{"typed parameters", "a.star", "def f(a: int, b: str = \"x\"):\n    pass\nf(1, |", "f(a: int, b: str=\"x\")", "b: str=\"x\""},
		{"typed variadics", "a.star", "def f(a: int, *rest: int, **kw: str):\n    pass\nf(1, 2, |", "f(a: int, *rest: int, **kw: str)", "*rest: int"},
		{"nested call inner", "a.star", "def foo(a, b=1):\n    pass\nfoo(1, hash(|", "hash(value)", "value"},
		{"nested call outer after inner closes", "a.star", "def foo(a, b=1):\n    pass\nfoo(hash(1), |", "foo(a, b=1)", "b=1"},
		{"nested call outer keyword", "a.star", "def foo(a, b=1):\n    pass\nfoo(a=hash(1), b=|", "foo(a, b=1)", "b=1"},
		{"cursor before comma", "a.star", "def foo(a, b=1):\n    pass\nfoo(1|, 2)", "foo(a, b=1)", "a"},
		{"cursor after comma", "a.star", "def foo(a, b=1):\n    pass\nfoo(1,| 2)", "foo(a, b=1)", "b=1"},
		{"cursor before comma after keyword", "a.star", "def foo(a, b=1):\n    pass\nfoo(b=1|, a=2)", "foo(a, b=1)", "b=1"},
		{"commas in brackets", "a.star", "def foo(a, b=1, c=2):\n    pass\nfoo([1, 2], {3: 4}, |", "foo(a, b=1, c=2)", "c=2"},
		{"string with brackets", "a.star", "def foo(a, b=1, c=2):\n    pass\nfoo(\"(,)]\", |", "foo(a, b=1, c=2)", "b=1"},
		{"comment with brackets", "a.star", "def foo(a, b=1, c=2):\n    pass\nfoo(1, # ( , ]\n    |", "foo(a, b=1, c=2)", "b=1"},
		{"print second positional is *args", "a.star", "print(\"hello\", |", "print(*args, sep)", "*args"},
		{"keyword after comment", "a.star", "def foo(a, b=1, c=2):\n    pass\nfoo(\n    # c=1 (\n    c=|", "foo(a, b=1, c=2)", "c=2"},
		{"keyword text in string is not a keyword", "a.star", "def foo(a, b=1, c=2):\n    pass\nfoo(\"c=\" + |", "foo(a, b=1, c=2)", "a"},
		{"unfinished call at end of file", "a.star", "def foo(a, b=1):\n    pass\nfoo(1, b=|", "foo(a, b=1)", "b=1"},
		{"unfinished call before more code", "a.star", "def foo(a, b=1):\n    pass\nx = foo(1, |\ny = 2\n", "foo(a, b=1)", "b=1"},
		{"unfinished string value", "a.star", "def foo(a, b=1):\n    pass\nfoo(1, b=\"ab|", "foo(a, b=1)", "b=1"},
		{"multiline call", "a.star", "def foo(a, b=1, c=2):\n    pass\nfoo(\n    1,\n    c=|\n)", "foo(a, b=1, c=2)", "c=2"},
		{"keyword on its own line", "a.star", "def foo(a, b=1, c=2):\n    pass\nfoo(\n    1,\n    b\n    = |", "foo(a, b=1, c=2)", "b=1"},
		{"keyword after non-ASCII string", "a.star", "def foo(a, b=1, c=2):\n    pass\nfoo(\"\U0001F600é\", c=|", "foo(a, b=1, c=2)", "c=2"},
		{"non-ASCII keyword", "a.star", "def foo(a, ñ=1):\n    pass\nfoo(1, ñ=|", "foo(a, ñ=1)", "ñ=1"},
		{"keyword in rule call", "BUILD.bazel", "java_library(\n    name = \"x\",\n    srcs = [\"A.java\"],\n    applicable_licenses = |", "java_library(applicable_licenses, name, srcs)", "applicable_licenses"},
		{"lambda commas do not count", "a.star", "def foo(a, b=1, c=2):\n    pass\nfoo(lambda x, y: x, |", "foo(a, b=1, c=2)", "b=1"},
		{"inside lambda parameters", "a.star", "def foo(a, b=1, c=2):\n    pass\nfoo(lambda x, |", "foo(a, b=1, c=2)", "a"},
		{"lambda default is not foo's keyword", "a.star", "def foo(a, b=1, c=2):\n    pass\nfoo(lambda x, b=1: |", "foo(a, b=1, c=2)", "a"},
		{"identifier ending in lambda", "a.star", "def foo(a, b=1):\n    pass\nfoo(my_lambda, |", "foo(a, b=1)", "b=1"},
		{"identifier starting with lambda", "a.star", "def foo(a, b=1):\n    pass\nfoo(lambdax, |", "foo(a, b=1)", "b=1"},
		{"empty string is not triple-quoted", "a.star", "def foo(a, b=1):\n    pass\nfoo(\"\", |", "foo(a, b=1)", "b=1"},
		{"quotes inside a triple-quoted string", "a.star", "def foo(a, b=1):\n    pass\nfoo(\"\"\"x\"y\", \"\", z\"\"\", |", "foo(a, b=1)", "b=1"},
		{"identifier ending in non-ASCII and lambda", "a.star", "def foo(a, b=1):\n    pass\nfoo(élambda, |", "foo(a, b=1)", "b=1"},
		{"identifier starting with lambda and non-ASCII", "a.star", "def foo(a, b=1):\n    pass\nfoo(lambdaé, |", "foo(a, b=1)", "b=1"},
		{"keyword after lambda", "a.star", "def foo(a, b=1, c=2):\n    pass\nfoo(lambda x, y: x, c=|", "foo(a, b=1, c=2)", "c=2"},
		{"after keyword takes first unfilled", "a.star", "def foo(a, b=1, c=2):\n    pass\nfoo(b=1, |", "foo(a, b=1, c=2)", "a"},
		{"after positional and keyword", "a.star", "def foo(a, b=1, c=2):\n    pass\nfoo(1, b=1, |", "foo(a, b=1, c=2)", "c=2"},
		{"after all given by keyword", "a.star", "def foo(a, b=1):\n    pass\nfoo(a=1, b=1, |", "foo(a, b=1)", ""},
		{"backslash continuation", "a.star", "def foo(a, b=1, c=2):\n    pass\nfoo(1, \\\n    c=|", "foo(a, b=1, c=2)", "c=2"},
		{"double star unpack", "BUILD.bazel", "cc_library(**|", "cc_library(applicable_licenses, name, srcs, deps, **attrs)", "**attrs"},
		{"double star without **kwargs", "a.star", "def foo(a, b=1):\n    pass\nfoo(**|", "foo(a, b=1)", ""},
		{"star unpack", "a.star", "def foo(a, *args):\n    pass\nfoo(*|", "foo(a, *args)", "*args"},
		{"star unpack without *args", "a.star", "def foo(a, b=1):\n    pass\nfoo(*|", "foo(a, b=1)", ""},
		{"unpack does not count as positional", "a.star", "def foo(a, b=1):\n    pass\nfoo(*xs, |", "foo(a, b=1)", "a"},
		{"call after if keyword is not a call", "a.star", "def foo(a, b=1):\n    pass\nfoo(1, (2 if (3|", "foo(a, b=1)", "b=1"},
	} {
		for _, crlf := range []bool{false, true} {
			name := tc.name
			if crlf {
				name += "/crlf"
			}
			t.Run(name, func(t *testing.T) {
				h := signatureAt(t, tc.file, tc.src, crlf)
				if h == nil {
					t.Fatal("no signature help")
				}
				if tc.label != "" && h.Label != tc.label {
					t.Errorf("label %q, want %q", h.Label, tc.label)
				}
				if got := h.Active; got != tc.active {
					t.Errorf("active parameter %q, want %q", got, tc.active)
				}
				if tc.active != "" {
					return
				}
				// Nothing is active: a default client gets an index past the end,
				// never a missing field, which it would read as the first parameter.
				if want := strconv.Itoa(len(h.Params)); h.ActiveRaw != want {
					t.Errorf("activeParameter sent as %s, want %s (out of range)", h.ActiveRaw, want)
				}
				// A client that announces support gets an explicit null.
				n := signatureWith(t, tc.file, tc.src, crlf, true, newSigServer)
				if n == nil || n.ActiveRaw != "null" {
					t.Errorf("activeParameter for a null-capable client = %+v, want null", n)
				}
			})
		}
	}
}

func TestSignatureHelpLoadedSymbolShadowsBuiltin(t *testing.T) {
	for name, src := range map[string]string{
		"plain":   "load(\"//tools:java.bzl\", \"java_library\")\njava_library(|",
		"aliased": "load(\"//tools:java.bzl\", java_library = \"other\")\njava_library(|",
		"keyword": "load(\"//tools:java.bzl\", \"java_library\")\njava_library(name = |",
	} {
		t.Run(name, func(t *testing.T) {
			if h := signatureAt(t, "BUILD.bazel", src, false); h != nil {
				t.Errorf("loaded symbol shows %q", h.Label)
			}
		})
	}
	// A load that binds a different name leaves the builtin visible.
	h := signatureAt(t, "BUILD.bazel", "load(\"//tools:java.bzl\", \"other\")\njava_library(|", false)
	if h == nil || !strings.HasPrefix(h.Label, "java_library(") {
		t.Errorf("unrelated load hid the builtin: %+v", h)
	}
	// The loaded name also shadows a local def of the same name defined earlier.
	h = signatureAt(t, "a.bzl", "def f(a):\n    pass\nload(\"//x.bzl\", \"f\")\nf(|", false)
	if h != nil {
		t.Errorf("load after def shows %q", h.Label)
	}
	// Loads survive an unfinished call elsewhere in the file.
	if h := signatureAt(t, "BUILD.bazel", "load(\"//tools:java.bzl\", \"java_library\")\nx = (\njava_library(|", false); h != nil {
		t.Errorf("loaded symbol in broken file shows %q", h.Label)
	}
}

func TestSignatureHelpMethodCallsIgnoreGlobals(t *testing.T) {
	for name, tc := range map[string]struct{ src, want string }{
		"method with same name as local def":   {"def get(url, timeout):\n    pass\nd = {}\nd.get(|", ""},
		"method with same name as builtin":     {"s = \"x\"\ns.hash(|", ""},
		"method on call result":                {"f().hash(|", ""},
		"method on subscript":                  {"xs[0].hash(|", ""},
		"spaced receiver":                      {"s . hash(|", ""},
		"module method":                        {"json.encode(1, |", "encode(value, indent)"},
		"local shadows module":                 {"json = struct()\njson.encode(|", ""},
		"plain call still works":               {"hash(|", "hash(value)"},
		"plain call after dot-free expression": {"x = 1.5 + hash(|", "hash(value)"},
	} {
		t.Run(name, func(t *testing.T) {
			h := signatureAt(t, "BUILD.bazel", tc.src, false)
			switch {
			case tc.want == "" && h != nil:
				t.Errorf("got %q, want nothing", h.Label)
			case tc.want != "" && h == nil:
				t.Errorf("no help, want %q", tc.want)
			case tc.want != "" && !strings.Contains(h.Label, tc.want):
				t.Errorf("got %q, want %q", h.Label, tc.want)
			}
		})
	}
}

func TestSignatureHelpDefNameIsNotACall(t *testing.T) {
	if h := signatureAt(t, "a.star", "def hash(|", false); h != nil {
		t.Errorf("def header shows %q", h.Label)
	}
}

// A comment before a "(" neither gives the name of the callee nor hides it.
func TestSignatureHelpCommentBeforeParen(t *testing.T) {
	const foo = "def foo(a, b):\n    pass\n"
	for name, tc := range map[string]struct{ src, label, active string }{
		"tuple below a comment":           {"PAIRS = [\n    # name and hash\n    (\"a\",| \"b\"),\n]\n", "", ""},
		"tuple in a call":                 {foo + "foo(\n    # default args\n    (1,| 2),\n)\n", "foo(a, b)", "a"},
		"tuple after two comments":        {foo + "foo(\n    # hash\n    # hash\n    (1,| 2),\n)\n", "foo(a, b)", "a"},
		"tuple after an argument":         {foo + "foo(1,  # hash\n    (1,| 2),\n)\n", "foo(a, b)", "b"},
		"comment with a string and a dot": {foo + "foo(\n    # don't use json.\n    (1,| 2),\n)\n", "foo(a, b)", "a"},
		"comment that is not ASCII":       {foo + "foo(\n    # é\U0001F600 hash\n    (1,| 2),\n)\n", "foo(a, b)", "a"},
		"after the name":                  {foo + "x = [foo  # why not\n    (1, |)]\n", "foo(a, b)", "b"},
		"after a dot":                     {"x = [json.  # why not\n    encode(1, |)]\n", "encode(value, indent)", "indent"},
		"after the receiver":              {"x = [json  # why not\n    .encode(1, |)]\n", "encode(value, indent)", "indent"},
		"no comment but a string":         {foo + "foo(\"# hash\", (1,| 2))\n", "foo(a, b)", "b"},
	} {
		for _, crlf := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/crlf=%t", name, crlf), func(t *testing.T) {
				got := signatureAt(t, "a.star", tc.src, crlf)
				if got == nil {
					got = &sigView{}
				}
				if got.Label != tc.label || got.Active != tc.active {
					t.Errorf("signature %q with %q active, want %q with %q", got.Label, got.Active, tc.label, tc.active)
				}
			})
		}
	}
}

func TestSignatureHelpLabelKeepsKeywordOnlyMarker(t *testing.T) {
	h := signatureAt(t, "a.star", "def f(a, *, k=1):\n    pass\nf(|", false)
	if h == nil {
		t.Fatal("no help")
	}
	if got := h.Label; got != "f(a, *, k=1)" {
		t.Errorf("label %q", got)
	}
	if n := len(h.Params); n != 2 {
		t.Errorf("%d parameters, want 2 (the marker is not one)", n)
	}
}

// "/" is not in the Starlark spec. A dialect file can have it, as in Python: the
// parameters before it are given by position only.
func TestSignatureHelpPositionalOnlyMarker(t *testing.T) {
	const dialect = `dialect(name = "svc", files = ["Svcfile"])

def service(name, /, port, host): ...
def only(a, b, /): ...
def both(a, /, b, *, c): ...
def rest(a, /, **kw): ...
`
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "svc.pyi", dialect)
	createTestFile(t, base, "sky.toml", "[dialect]\ndefinitions = [\"svc.pyi\"]\n")
	newServer := func() *Server {
		s, _ := projectServer(t)
		return s
	}

	const service, both, rest = "service(name, /, port, host)", "both(a, /, b, *, c)", "rest(a, /, **kw)"
	for _, tc := range []struct{ src, label, active string }{
		{"service(|", service, "name"},
		{`service("a", |`, service, "port"},
		{`service("a", 1, |`, service, "host"},
		{`service("a", 1, 2, |`, service, ""},
		{`service("a", host = |`, service, "host"},
		{`service("a", port = 1, |`, service, "host"},
		{"service(name = |", service, ""},
		{"service(name = 1, |", service, "name"},
		{"only(1, |", "only(a, b, /)", "b"},
		{"only(1, 2, |", "only(a, b, /)", ""},
		{"both(1, |", both, "b"},
		{"both(1, 2, |", both, ""},
		{"both(1, c = |", both, "c"},
		{"rest(a = |", rest, "**kw"},
	} {
		t.Run(tc.src, func(t *testing.T) {
			got := signatureWith(t, filepath.Join(strings.TrimPrefix(filepath.ToSlash(base), "/"), "Svcfile"), tc.src, false, false, newServer)
			if got == nil {
				t.Fatal("no signature help")
			}
			if got.Label != tc.label || got.Active != tc.active {
				t.Errorf("signature %q with %q active, want %q with %q", got.Label, got.Active, tc.label, tc.active)
			}
			if slices.Contains(got.Params, "/") || slices.Contains(got.Params, "*") {
				t.Errorf("parameters %q have a marker", got.Params)
			}
		})
	}
}

func TestFindCallContextArguments(t *testing.T) {
	type want struct {
		name, receiver, keyword string
		index                   int
	}
	for name, tc := range map[string]struct {
		src  string
		want want
	}{
		"keyword":          {"foo(a, b = ", want{"foo", "", "b", 1}},
		"receiver":         {"obj.foo(", want{"foo", "obj", "", 0}},
		"utf16 receiver":   {"\U0001F600 = ñ.foo(x, ", want{"foo", "ñ", "", 1}},
		"not a keyword":    {"foo(a == ", want{"foo", "", "", 0}},
		"keyword in outer": {"foo(k=bar(1), ", want{"foo", "", "", 1}},
	} {
		t.Run(name, func(t *testing.T) {
			line, col := offsetToPosition(tc.src, len(tc.src))
			got := findCallContext(tc.src, int(line), int(col))
			if got == nil || got.FunctionName != tc.want.name || got.Receiver != tc.want.receiver ||
				got.Keyword != tc.want.keyword || got.ArgumentIndex != tc.want.index {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestSignatureHelpShadowing(t *testing.T) {
	for name, tc := range map[string]struct{ src, want string }{
		"parameter":            {"def g(hash):\n    hash(|", ""},
		"typed parameter":      {"def g(hash: int):\n    hash(|", ""},
		"parameter as module":  {"def g(json):\n    json.encode(|", ""},
		"keyword-only param":   {"def g(*, hash):\n    hash(|", ""},
		"local assignment":     {"def g():\n    hash = 1\n    hash(|", ""},
		"nested def":           {"def outer():\n    def hash(x):\n        pass\n    hash(|", "hash(x)"},
		"tuple assignment":     {"a, hash = 1, 2\nhash(|", ""},
		"list assignment":      {"[hash, b] = x\nhash(|", ""},
		"paren assignment":     {"(hash, b) = x\nhash(|", ""},
		"for target":           {"for hash in xs:\n    hash(|", ""},
		"tuple for target":     {"for a, hash in xs:\n    hash(|", ""},
		"assignment in if":     {"if c:\n    hash = f\nhash(|", ""},
		"assignment in for":    {"for x in xs:\n    hash = f\nhash(|", ""},
		"lambda parameter":     {"f = lambda hash: hash(|", ""},
		"augmented assignment": {"hash += 1\nhash(|", ""},
		"unrelated parameter":  {"def g(x):\n    hash(|", "hash(value)"},
		"local of other def":   {"def g():\n    hash = 1\ndef h():\n    hash(|", "hash(value)"},
		"top-level def":        {"def hash(x):\n    pass\ndef h():\n    hash(|", "hash(x)"},
		"inside unfinished":    {"def g(hash):\n    foo(1, bar(\n    hash(|", ""},
	} {
		t.Run(name, func(t *testing.T) {
			h := signatureAt(t, "a.star", tc.src, false)
			switch {
			case tc.want == "" && h != nil:
				t.Errorf("got %q, want nothing", h.Label)
			case tc.want != "" && (h == nil || !strings.HasPrefix(h.Label, tc.want)):
				t.Errorf("got %+v, want %q", h, tc.want)
			}
		})
	}
}

// The bundled provider names its module methods without parameters; showing
// "encode()" would claim the function takes no arguments.
func TestSignatureHelpBundledModuleMethodWithoutData(t *testing.T) {
	for _, file := range []string{"q.star", "q.bzl", "BUILD.bazel"} {
		for _, src := range []string{"json.encode(|", "math.floor(|", "time.now(|"} {
			if h := signatureWith(t, file, src, false, false, newBundledServer); h != nil {
				t.Errorf("%s: %s shows %q", file, src, h.Label)
			}
		}
	}
}

// native offers the rules of a BUILD file, not the core functions.
func TestSignatureHelpNativeNamespace(t *testing.T) {
	h := signatureWith(t, "q.bzl", "native.cc_library(name = |", false, false, newBundledServer)
	if h == nil || !strings.HasPrefix(h.Label, "cc_library(") || !strings.HasPrefix(h.Active, "name") {
		t.Errorf("native.cc_library: %+v", h)
	}
	for _, src := range []string{"native.len(|", "native.print(|", "native.sorted(|", "native.nosuchrule(|"} {
		if h := signatureWith(t, "q.bzl", src, false, false, newBundledServer); h != nil {
			t.Errorf("%s shows %q", src, h.Label)
		}
	}
	// Shadowed by a local, native is no namespace.
	if h := signatureWith(t, "q.bzl", "def f(native):\n    native.cc_library(|", false, false, newBundledServer); h != nil {
		t.Errorf("shadowed native shows %q", h.Label)
	}
}

func TestSignatureHelpNoActiveParameterEncoding(t *testing.T) {
	src := "def foo(a, b=1):\n    pass\nfoo(zzz=|"
	if h := signatureAt(t, "a.star", src, false); h == nil || h.ActiveRaw != "2" {
		t.Errorf("default client: %+v, want activeParameter 2", h)
	}
	if h := signatureWith(t, "a.star", src, false, true, newSigServer); h == nil || h.ActiveRaw != "null" {
		t.Errorf("null-capable client: %+v, want activeParameter null", h)
	}
	// The client's capability is read from initialize.
	server := newSigServer()
	raw := `{"processId":null,"rootUri":null,"capabilities":{"textDocument":{"signatureHelp":{"signatureInformation":{"noActiveParameterSupport":true}}}}}`
	if _, err := server.handleInitialize(context.Background(), json.RawMessage(raw)); err != nil {
		t.Fatal(err)
	}
	if !server.noActiveParameterSupport {
		t.Error("initialize did not record noActiveParameterSupport")
	}
}

// A bracket that is not a call must not borrow the name in front of it.
func TestSignatureHelpNotInsideIndexOrBrace(t *testing.T) {
	for _, src := range []string{"def foo(a):\n    pass\nfoo[|", "def foo(a):\n    pass\nfoo{|"} {
		if h := signatureAt(t, "a.star", src, false); h != nil {
			t.Errorf("%q: %+v", src, h)
		}
	}
}

// The scan runs on every keystroke, so it must not panic on a string that is
// only partly typed, even one that ends the file inside its closing quotes.
func TestSignatureHelpUnfinishedStrings(t *testing.T) {
	for _, src := range []string{`f("""a|`, `f("""a"|`, `f("""a""|`, "f('''|", `f("a\|`, `f(""|`} {
		signatureAt(t, "a.star", src, false)
	}
}
