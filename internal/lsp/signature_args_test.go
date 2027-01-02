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

	"github.com/google/go-cmp/cmp"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// sigProvider adds modules and a namespace to the mock builtins.
type sigProvider struct{ mockProvider }

func (sigProvider) Modules(string, filekind.Kind) []builtins.TypeDef {
	return []builtins.TypeDef{
		{
			Name: "json",
			Methods: []builtins.Signature{
				{
					Name: "encode",
					Params: []builtins.Param{
						{Name: "value", Required: true},
						{Name: "indent"},
					},
				},
			},
		},
	}
}

func (sigProvider) SemanticRules(string, filekind.Kind) builtins.SemanticRules {
	return builtins.SemanticRules{
		Namespaces: []string{"native"},
	}
}

func sigBuiltins() builtins.Builtins {
	return builtins.Builtins{
		Functions: []builtins.Signature{
			{
				Name: "hash",
				Params: []builtins.Param{
					{Name: "value", Required: true},
				},
			},
			{
				Name: "java_library",
				Params: []builtins.Param{
					{Name: "applicable_licenses"},
					{Name: "name", Required: true},
					{Name: "srcs"},
				},
			},
			{
				Name: "cc_library",
				Params: []builtins.Param{
					{Name: "applicable_licenses"},
					{Name: "name", Required: true},
					{Name: "srcs"},
					{Name: "deps"},
					{Name: "attrs", KWArgs: true},
				},
			},
			{
				Name: "sorted",
				Params: []builtins.Param{
					{Name: "items", Required: true},
					{Name: "key"},
					{Name: "reverse"},
				},
			},
			{
				Name: "print",
				Params: []builtins.Param{
					{Name: "args", Variadic: true},
					{Name: "sep"},
				},
			},
		},
	}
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

// sigOutcome holds the label and active parameter asserted by signature tests.
type sigOutcome struct {
	Label  string
	Active string
}

// signatureAt runs signature help at the single "|" in src and decodes the
// JSON response. The default client does not support a null active parameter.
func signatureAt(t *testing.T, name, src string, crlf bool) *sigView {
	t.Helper()
	return signatureWith(t, name, src, crlf, false, newSigServer)
}

func newSigServer() *Server {
	provider := &sigProvider{
		mockProvider: mockProvider{
			builtins: sigBuiltins(),
			dialects: []string{"starlark"},
		},
	}
	return NewServerWithProvider(nil, provider)
}

func signatureWith(t *testing.T, name, src string, crlf, nullable bool, newServer func() *Server) *sigView {
	t.Helper()

	src = dedent(src)
	if strings.Count(src, "|") != 1 {
		t.Fatalf("src needs exactly one cursor marker: %q", src)
	}

	offset := strings.Index(src, "|")
	src = strings.Replace(src, "|", "", 1)
	if crlf {
		before := strings.ReplaceAll(src[:offset], "\n", "\r\n")
		after := strings.ReplaceAll(src[offset:], "\n", "\r\n")
		offset = len(before)
		src = before + after
	}

	server := newServer()
	server.noActiveParameterSupport = nullable
	uri := "file:///" + name
	server.documents[uri] = &Document{
		URI:     uri,
		Content: src,
	}

	line, col := offsetToPosition(src, offset)
	reqParams := protocol.SignatureHelpParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position: protocol.Position{
				Line:      line,
				Character: col,
			},
		},
	}
	params, err := json.Marshal(reqParams)
	if err != nil {
		t.Fatal(err)
	}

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

	view := &sigView{
		Label:     wire.Signatures[0].Label,
		ActiveRaw: "absent",
	}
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

	tests := []struct {
		name   string
		params string
		want   string
	}{
		{
			name:   "collections",
			params: `a=[1, 2], b={"k": 1}, c=-1, d=("x",)`,
			want:   `a=[1, 2], b={"k": 1}, c=-1, d=("x",)`,
		},
		{
			name:   "empty collections",
			params: `a=[], b={}, c=()`,
			want:   `a=[], b={}, c=()`,
		},
		{
			name:   "expressions",
			params: `a=X.y, b=g(1, k=2), c=1 + 2, d=not Z, e=lambda q: q`,
			want:   `a=X.y, b=g(1, k=2), c=1 + 2, d=not Z, e=lambda q: q`,
		},
		{
			name: "multiline with a comment",
			params: dedent(`
				a=[
				    1,  # one
				    2,
				]`),
			want: "a=[1, 2]",
		},
		{
			name:   "long value",
			params: `a="` + long + `"`,
			want:   `a="` + long[:hoverDefaultLimit-4] + `...`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			def := "def f(" + tc.params + "):\n    pass\n"

			got := signatureAt(t, "a.star", def+"f(|", false)
			if got == nil || got.Label != "f("+tc.want+")" {
				t.Errorf("signature = %+v, want f(%s)", got, tc.want)
			}

			s := tabTestServer(t, "file:///a.star", def)
			s.initialized = true
			hoverParams := map[string]any{
				"textDocument": map[string]any{
					"uri": "file:///a.star",
				},
				"position": map[string]any{
					"line":      0,
					"character": 4,
				},
			}
			hover, err := lspCall(t, s, "textDocument/hover", hoverParams)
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
	tests := []struct {
		name   string
		file   string
		src    string
		label  string
		active string
	}{
		{
			name: "keyword after positional",
			file: "a.star",
			src: `
				def foo(a, b=1, c=2):
				    pass
				foo(1, c=|`,
			label:  "foo(a, b=1, c=2)",
			active: "c=2",
		},
		{
			name: "keyword first",
			file: "a.star",
			src: `
				def foo(a, b=1, c=2):
				    pass
				foo(c=|`,
			label:  "foo(a, b=1, c=2)",
			active: "c=2",
		},
		{
			name: "keyword out of order",
			file: "a.star",
			src: `
				def foo(a, b=1, c=2):
				    pass
				foo(b=1, a=|`,
			label:  "foo(a, b=1, c=2)",
			active: "a",
		},
		{
			name: "keyword with spaces",
			file: "a.star",
			src: `
				def foo(a, b=1, c=2):
				    pass
				foo(1,   b  =  |`,
			label:  "foo(a, b=1, c=2)",
			active: "b=1",
		},
		{
			name:   "keyword inside list value",
			file:   "BUILD.bazel",
			src:    `cc_library(name = "x", srcs = [|`,
			label:  "cc_library(applicable_licenses, name, srcs, deps, **attrs)",
			active: "srcs",
		},
		{
			name:   "keyword after nested call",
			file:   "BUILD.bazel",
			src:    `cc_library(name = f(1, 2), srcs = |`,
			label:  "",
			active: "srcs",
		},
		{
			name:   "unknown keyword goes to **kwargs",
			file:   "BUILD.bazel",
			src:    `cc_library(name = "x", custom = |`,
			label:  "",
			active: "**attrs",
		},
		{
			name: "unknown keyword without **kwargs",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo(zzz=|`,
			label:  "foo(a, b=1)",
			active: "",
		},
		{
			name: "comparison is not a keyword",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo(b == |`,
			label:  "foo(a, b=1)",
			active: "a",
		},
		{
			name: "lambda default is not a keyword",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo(lambda x=1: x, |`,
			label:  "foo(a, b=1)",
			active: "b=1",
		},
		{
			name: "positional second",
			file: "a.star",
			src: `
				def foo(a, b=1, c=2):
				    pass
				foo(1, |`,
			label:  "foo(a, b=1, c=2)",
			active: "b=1",
		},
		{
			name: "*args swallows extra positionals",
			file: "a.star",
			src: `
				def foo(a, *args, k=1):
				    pass
				foo(1, 2, 3, |`,
			label:  "foo(a, *args, k=1)",
			active: "*args",
		},
		{
			name: "keyword-only after *args",
			file: "a.star",
			src: `
				def foo(a, *args, k=1):
				    pass
				foo(1, k=|`,
			label:  "foo(a, *args, k=1)",
			active: "k=1",
		},
		{
			name: "**kwargs gets unknown keyword",
			file: "a.star",
			src: `
				def foo(a, **kw):
				    pass
				foo(1, x=|`,
			label:  "foo(a, **kw)",
			active: "**kw",
		},
		{
			name: "extra positional without *args",
			file: "a.star",
			src: `
				def foo(a):
				    pass
				foo(1, 2, |`,
			label:  "foo(a)",
			active: "",
		},
		{
			name:   "builtin variadic then keyword",
			file:   "a.star",
			src:    `print(1, 2, sep=|`,
			label:  "print(*args, sep)",
			active: "sep",
		},
		{
			name: "bare star keeps keyword-only out of positionals",
			file: "a.star",
			src: `
				def f(a, *, k=1):
				    pass
				f(1, |`,
			label:  "f(a, *, k=1)",
			active: "",
		},
		{
			name: "bare star keyword",
			file: "a.star",
			src: `
				def f(a, *, k=1):
				    pass
				f(1, k=|`,
			label:  "f(a, *, k=1)",
			active: "k=1",
		},
		{
			name: "typed parameters",
			file: "a.star",
			src: `
				def f(a: int, b: str = "x"):
				    pass
				f(1, |`,
			label:  `f(a: int, b: str="x")`,
			active: `b: str="x"`,
		},
		{
			name: "typed variadics",
			file: "a.star",
			src: `
				def f(a: int, *rest: int, **kw: str):
				    pass
				f(1, 2, |`,
			label:  "f(a: int, *rest: int, **kw: str)",
			active: "*rest: int",
		},
		{
			name: "nested call inner",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo(1, hash(|`,
			label:  "hash(value)",
			active: "value",
		},
		{
			name: "nested call outer after inner closes",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo(hash(1), |`,
			label:  "foo(a, b=1)",
			active: "b=1",
		},
		{
			name: "nested call outer keyword",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo(a=hash(1), b=|`,
			label:  "foo(a, b=1)",
			active: "b=1",
		},
		{
			name: "cursor before comma",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo(1|, 2)`,
			label:  "foo(a, b=1)",
			active: "a",
		},
		{
			name: "cursor after comma",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo(1,| 2)`,
			label:  "foo(a, b=1)",
			active: "b=1",
		},
		{
			name: "cursor before comma after keyword",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo(b=1|, a=2)`,
			label:  "foo(a, b=1)",
			active: "b=1",
		},
		{
			name: "commas in brackets",
			file: "a.star",
			src: `
				def foo(a, b=1, c=2):
				    pass
				foo([1, 2], {3: 4}, |`,
			label:  "foo(a, b=1, c=2)",
			active: "c=2",
		},
		{
			name: "string with brackets",
			file: "a.star",
			src: `
				def foo(a, b=1, c=2):
				    pass
				foo("(,)]", |`,
			label:  "foo(a, b=1, c=2)",
			active: "b=1",
		},
		{
			name: "comment with brackets",
			file: "a.star",
			src: `
				def foo(a, b=1, c=2):
				    pass
				foo(1, # ( , ]
				    |`,
			label:  "foo(a, b=1, c=2)",
			active: "b=1",
		},
		{
			name:   "print second positional is *args",
			file:   "a.star",
			src:    `print("hello", |`,
			label:  "print(*args, sep)",
			active: "*args",
		},
		{
			name: "keyword after comment",
			file: "a.star",
			src: `
				def foo(a, b=1, c=2):
				    pass
				foo(
				    # c=1 (
				    c=|`,
			label:  "foo(a, b=1, c=2)",
			active: "c=2",
		},
		{
			name: "keyword text in string is not a keyword",
			file: "a.star",
			src: `
				def foo(a, b=1, c=2):
				    pass
				foo("c=" + |`,
			label:  "foo(a, b=1, c=2)",
			active: "a",
		},
		{
			name: "unfinished call at end of file",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo(1, b=|`,
			label:  "foo(a, b=1)",
			active: "b=1",
		},
		{
			name: "unfinished call before more code",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				x = foo(1, |
				y = 2
			`,
			label:  "foo(a, b=1)",
			active: "b=1",
		},
		{
			name: "unfinished string value",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo(1, b="ab|`,
			label:  "foo(a, b=1)",
			active: "b=1",
		},
		{
			name: "multiline call",
			file: "a.star",
			src: `
				def foo(a, b=1, c=2):
				    pass
				foo(
				    1,
				    c=|
				)`,
			label:  "foo(a, b=1, c=2)",
			active: "c=2",
		},
		{
			name: "keyword on its own line",
			file: "a.star",
			src: `
				def foo(a, b=1, c=2):
				    pass
				foo(
				    1,
				    b
				    = |`,
			label:  "foo(a, b=1, c=2)",
			active: "b=1",
		},
		{
			name:   "keyword after non-ASCII string",
			file:   "a.star",
			src:    "def foo(a, b=1, c=2):\n    pass\nfoo(\"\U0001F600é\", c=|",
			label:  "foo(a, b=1, c=2)",
			active: "c=2",
		},
		{
			name: "non-ASCII keyword",
			file: "a.star",
			src: `
				def foo(a, ñ=1):
				    pass
				foo(1, ñ=|`,
			label:  "foo(a, ñ=1)",
			active: "ñ=1",
		},
		{
			name: "keyword in rule call",
			file: "BUILD.bazel",
			src: `
				java_library(
				    name = "x",
				    srcs = ["A.java"],
				    applicable_licenses = |`,
			label:  "java_library(applicable_licenses, name, srcs)",
			active: "applicable_licenses",
		},
		{
			name: "lambda commas do not count",
			file: "a.star",
			src: `
				def foo(a, b=1, c=2):
				    pass
				foo(lambda x, y: x, |`,
			label:  "foo(a, b=1, c=2)",
			active: "b=1",
		},
		{
			name: "inside lambda parameters",
			file: "a.star",
			src: `
				def foo(a, b=1, c=2):
				    pass
				foo(lambda x, |`,
			label:  "foo(a, b=1, c=2)",
			active: "a",
		},
		{
			name: "lambda default is not foo's keyword",
			file: "a.star",
			src: `
				def foo(a, b=1, c=2):
				    pass
				foo(lambda x, b=1: |`,
			label:  "foo(a, b=1, c=2)",
			active: "a",
		},
		{
			name: "identifier ending in lambda",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo(my_lambda, |`,
			label:  "foo(a, b=1)",
			active: "b=1",
		},
		{
			name: "identifier starting with lambda",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo(lambdax, |`,
			label:  "foo(a, b=1)",
			active: "b=1",
		},
		{
			name: "empty string is not triple-quoted",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo("", |`,
			label:  "foo(a, b=1)",
			active: "b=1",
		},
		{
			name: "quotes inside a triple-quoted string",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo("""x"y", "", z""", |`,
			label:  "foo(a, b=1)",
			active: "b=1",
		},
		{
			name: "identifier ending in non-ASCII and lambda",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo(élambda, |`,
			label:  "foo(a, b=1)",
			active: "b=1",
		},
		{
			name: "identifier starting with lambda and non-ASCII",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo(lambdaé, |`,
			label:  "foo(a, b=1)",
			active: "b=1",
		},
		{
			name: "keyword after lambda",
			file: "a.star",
			src: `
				def foo(a, b=1, c=2):
				    pass
				foo(lambda x, y: x, c=|`,
			label:  "foo(a, b=1, c=2)",
			active: "c=2",
		},
		{
			name: "after keyword takes first unfilled",
			file: "a.star",
			src: `
				def foo(a, b=1, c=2):
				    pass
				foo(b=1, |`,
			label:  "foo(a, b=1, c=2)",
			active: "a",
		},
		{
			name: "after positional and keyword",
			file: "a.star",
			src: `
				def foo(a, b=1, c=2):
				    pass
				foo(1, b=1, |`,
			label:  "foo(a, b=1, c=2)",
			active: "c=2",
		},
		{
			name: "after all given by keyword",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo(a=1, b=1, |`,
			label:  "foo(a, b=1)",
			active: "",
		},
		{
			name: "backslash continuation",
			file: "a.star",
			src: `
				def foo(a, b=1, c=2):
				    pass
				foo(1, \
				    c=|`,
			label:  "foo(a, b=1, c=2)",
			active: "c=2",
		},
		{
			name:   "double star unpack",
			file:   "BUILD.bazel",
			src:    `cc_library(**|`,
			label:  "cc_library(applicable_licenses, name, srcs, deps, **attrs)",
			active: "**attrs",
		},
		{
			name: "double star without **kwargs",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo(**|`,
			label:  "foo(a, b=1)",
			active: "",
		},
		{
			name: "star unpack",
			file: "a.star",
			src: `
				def foo(a, *args):
				    pass
				foo(*|`,
			label:  "foo(a, *args)",
			active: "*args",
		},
		{
			name: "star unpack without *args",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo(*|`,
			label:  "foo(a, b=1)",
			active: "",
		},
		{
			name: "unpack does not count as positional",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo(*xs, |`,
			label:  "foo(a, b=1)",
			active: "a",
		},
		{
			name: "call after if keyword is not a call",
			file: "a.star",
			src: `
				def foo(a, b=1):
				    pass
				foo(1, (2 if (3|`,
			label:  "foo(a, b=1)",
			active: "b=1",
		},
	}

	for _, tc := range tests {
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
	shadowCases := []struct {
		name string
		src  string
	}{
		{
			name: "plain",
			src: `
				load("//tools:java.bzl", "java_library")
				java_library(|`,
		},
		{
			name: "aliased",
			src: `
				load("//tools:java.bzl", java_library = "other")
				java_library(|`,
		},
		{
			name: "keyword",
			src: `
				load("//tools:java.bzl", "java_library")
				java_library(name = |`,
		},
	}

	for _, tc := range shadowCases {
		t.Run(tc.name, func(t *testing.T) {
			if h := signatureAt(t, "BUILD.bazel", tc.src, false); h != nil {
				t.Errorf("loaded symbol shows %q", h.Label)
			}
		})
	}

	// A load that binds a different name leaves the builtin visible.
	unrelatedLoad := `
		load("//tools:java.bzl", "other")
		java_library(|`
	h := signatureAt(t, "BUILD.bazel", unrelatedLoad, false)
	if h == nil || !strings.HasPrefix(h.Label, "java_library(") {
		t.Errorf("unrelated load hid the builtin: %+v", h)
	}

	// The loaded name also shadows a local def of the same name defined earlier.
	loadAfterDef := `
		def f(a):
		    pass
		load("//x.bzl", "f")
		f(|`
	h = signatureAt(t, "a.bzl", loadAfterDef, false)
	if h != nil {
		t.Errorf("load after def shows %q", h.Label)
	}

	// Loads survive an unfinished call elsewhere in the file.
	brokenFileLoad := `
		load("//tools:java.bzl", "java_library")
		x = (
		java_library(|`
	if h := signatureAt(t, "BUILD.bazel", brokenFileLoad, false); h != nil {
		t.Errorf("loaded symbol in broken file shows %q", h.Label)
	}
}

func TestSignatureHelpMethodCallsIgnoreGlobals(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "method with same name as local def",
			src: `
				def get(url, timeout):
				    pass
				d = {}
				d.get(|`,
			want: "",
		},
		{
			name: "method with same name as builtin",
			src: `
				s = "x"
				s.hash(|`,
			want: "",
		},
		{
			name: "method on call result",
			src:  "f().hash(|",
			want: "",
		},
		{
			name: "method on subscript",
			src:  "xs[0].hash(|",
			want: "",
		},
		{
			name: "spaced receiver",
			src:  "s . hash(|",
			want: "",
		},
		{
			name: "module method",
			src:  "json.encode(1, |",
			want: "encode(value, indent)",
		},
		{
			name: "local shadows module",
			src: `
				json = struct()
				json.encode(|`,
			want: "",
		},
		{
			name: "plain call still works",
			src:  "hash(|",
			want: "hash(value)",
		},
		{
			name: "plain call after dot-free expression",
			src:  "x = 1.5 + hash(|",
			want: "hash(value)",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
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
	tests := []struct {
		name   string
		src    string
		label  string
		active string
	}{
		{
			name: "tuple below a comment",
			src: `
				PAIRS = [
				    # name and hash
				    ("a",| "b"),
				]
			`,
			label:  "",
			active: "",
		},
		{
			name: "tuple in a call",
			src: `
				def foo(a, b):
				    pass
				foo(
				    # default args
				    (1,| 2),
				)
			`,
			label:  "foo(a, b)",
			active: "a",
		},
		{
			name: "tuple after two comments",
			src: `
				def foo(a, b):
				    pass
				foo(
				    # hash
				    # hash
				    (1,| 2),
				)
			`,
			label:  "foo(a, b)",
			active: "a",
		},
		{
			name: "tuple after an argument",
			src: `
				def foo(a, b):
				    pass
				foo(1,  # hash
				    (1,| 2),
				)
			`,
			label:  "foo(a, b)",
			active: "b",
		},
		{
			name: "comment with a string and a dot",
			src: `
				def foo(a, b):
				    pass
				foo(
				    # don't use json.
				    (1,| 2),
				)
			`,
			label:  "foo(a, b)",
			active: "a",
		},
		{
			name:   "comment that is not ASCII",
			src:    "def foo(a, b):\n    pass\nfoo(\n    # é\U0001F600 hash\n    (1,| 2),\n)\n",
			label:  "foo(a, b)",
			active: "a",
		},
		{
			name: "after the name",
			src: `
				def foo(a, b):
				    pass
				x = [foo  # why not
				    (1, |)]
			`,
			label:  "foo(a, b)",
			active: "b",
		},
		{
			name: "after a dot",
			src: `
				x = [json.  # why not
				    encode(1, |)]
			`,
			label:  "encode(value, indent)",
			active: "indent",
		},
		{
			name: "after the receiver",
			src: `
				x = [json  # why not
				    .encode(1, |)]
			`,
			label:  "encode(value, indent)",
			active: "indent",
		},
		{
			name: "no comment but a string",
			src: `
				def foo(a, b):
				    pass
				foo("# hash", (1,| 2))
			`,
			label:  "foo(a, b)",
			active: "b",
		},
	}

	for _, tc := range tests {
		for _, crlf := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/crlf=%t", tc.name, crlf), func(t *testing.T) {
				got := sigOutcome{}
				if h := signatureAt(t, "a.star", tc.src, crlf); h != nil {
					got = sigOutcome{
						Label:  h.Label,
						Active: h.Active,
					}
				}

				want := sigOutcome{
					Label:  tc.label,
					Active: tc.active,
				}
				if diff := cmp.Diff(want, got); diff != "" {
					t.Errorf("signature mismatch (-want +got):\n%s", diff)
				}
			})
		}
	}
}

func TestSignatureHelpLabelKeepsKeywordOnlyMarker(t *testing.T) {
	src := `
		def f(a, *, k=1):
		    pass
		f(|`

	h := signatureAt(t, "a.star", src, false)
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
	const dialect = `
		dialect(name = "svc", files = ["Svcfile"])

		def service(name, /, port, host): ...
		def only(a, b, /): ...
		def both(a, /, b, *, c): ...
		def rest(a, /, **kw): ...
	`
	const config = `
		[dialect]
		definitions = ["svc.pyi"]
	`

	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "svc.pyi", dedent(dialect))
	createTestFile(t, base, "sky.toml", dedent(config))
	newServer := func() *Server {
		s, _ := projectServer(t)
		return s
	}

	baseRel := strings.TrimPrefix(filepath.ToSlash(base), "/")
	svcFile := filepath.Join(baseRel, "Svcfile")

	const (
		service = "service(name, /, port, host)"
		both    = "both(a, /, b, *, c)"
		rest    = "rest(a, /, **kw)"
	)

	tests := []struct {
		src    string
		label  string
		active string
	}{
		{src: "service(|", label: service, active: "name"},
		{src: `service("a", |`, label: service, active: "port"},
		{src: `service("a", 1, |`, label: service, active: "host"},
		{src: `service("a", 1, 2, |`, label: service, active: ""},
		{src: `service("a", host = |`, label: service, active: "host"},
		{src: `service("a", port = 1, |`, label: service, active: "host"},
		{src: "service(name = |", label: service, active: ""},
		{src: "service(name = 1, |", label: service, active: "name"},
		{src: "only(1, |", label: "only(a, b, /)", active: "b"},
		{src: "only(1, 2, |", label: "only(a, b, /)", active: ""},
		{src: "both(1, |", label: both, active: "b"},
		{src: "both(1, 2, |", label: both, active: ""},
		{src: "both(1, c = |", label: both, active: "c"},
		{src: "rest(a = |", label: rest, active: "**kw"},
	}

	for _, tc := range tests {
		t.Run(tc.src, func(t *testing.T) {
			h := signatureWith(t, svcFile, tc.src, false, false, newServer)
			if h == nil {
				t.Fatal("no signature help")
			}

			got := sigOutcome{
				Label:  h.Label,
				Active: h.Active,
			}
			want := sigOutcome{
				Label:  tc.label,
				Active: tc.active,
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("signature mismatch (-want +got):\n%s", diff)
			}
			if slices.Contains(h.Params, "/") || slices.Contains(h.Params, "*") {
				t.Errorf("parameters %q have a marker", h.Params)
			}
		})
	}
}

func TestFindCallContextArguments(t *testing.T) {
	type callArgs struct {
		Name     string
		Receiver string
		Keyword  string
		Index    int
	}

	tests := []struct {
		name string
		src  string
		want callArgs
	}{
		{
			name: "keyword",
			src:  "foo(a, b = ",
			want: callArgs{
				Name:    "foo",
				Keyword: "b",
				Index:   1,
			},
		},
		{
			name: "receiver",
			src:  "obj.foo(",
			want: callArgs{
				Name:     "foo",
				Receiver: "obj",
			},
		},
		{
			name: "utf16 receiver",
			src:  "\U0001F600 = ñ.foo(x, ",
			want: callArgs{
				Name:     "foo",
				Receiver: "ñ",
				Index:    1,
			},
		},
		{
			name: "not a keyword",
			src:  "foo(a == ",
			want: callArgs{
				Name: "foo",
			},
		},
		{
			name: "keyword in outer",
			src:  "foo(k=bar(1), ",
			want: callArgs{
				Name:  "foo",
				Index: 1,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			line, col := offsetToPosition(tc.src, len(tc.src))
			ctx := findCallContext(tc.src, int(line), int(col))
			if ctx == nil {
				t.Fatalf("findCallContext(%q) = nil, want %+v", tc.src, tc.want)
			}

			got := callArgs{
				Name:     ctx.FunctionName,
				Receiver: ctx.Receiver,
				Keyword:  ctx.Keyword,
				Index:    ctx.ArgumentIndex,
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("findCallContext(%q) mismatch (-want +got):\n%s", tc.src, diff)
			}
		})
	}
}

func TestSignatureHelpShadowing(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "parameter",
			src: `
				def g(hash):
				    hash(|`,
			want: "",
		},
		{
			name: "typed parameter",
			src: `
				def g(hash: int):
				    hash(|`,
			want: "",
		},
		{
			name: "parameter as module",
			src: `
				def g(json):
				    json.encode(|`,
			want: "",
		},
		{
			name: "keyword-only param",
			src: `
				def g(*, hash):
				    hash(|`,
			want: "",
		},
		{
			name: "local assignment",
			src: `
				def g():
				    hash = 1
				    hash(|`,
			want: "",
		},
		{
			name: "nested def",
			src: `
				def outer():
				    def hash(x):
				        pass
				    hash(|`,
			want: "hash(x)",
		},
		{
			name: "tuple assignment",
			src: `
				a, hash = 1, 2
				hash(|`,
			want: "",
		},
		{
			name: "list assignment",
			src: `
				[hash, b] = x
				hash(|`,
			want: "",
		},
		{
			name: "paren assignment",
			src: `
				(hash, b) = x
				hash(|`,
			want: "",
		},
		{
			name: "for target",
			src: `
				for hash in xs:
				    hash(|`,
			want: "",
		},
		{
			name: "tuple for target",
			src: `
				for a, hash in xs:
				    hash(|`,
			want: "",
		},
		{
			name: "assignment in if",
			src: `
				if c:
				    hash = f
				hash(|`,
			want: "",
		},
		{
			name: "assignment in for",
			src: `
				for x in xs:
				    hash = f
				hash(|`,
			want: "",
		},
		{
			name: "lambda parameter",
			src:  "f = lambda hash: hash(|",
			want: "",
		},
		{
			name: "augmented assignment",
			src: `
				hash += 1
				hash(|`,
			want: "",
		},
		{
			name: "unrelated parameter",
			src: `
				def g(x):
				    hash(|`,
			want: "hash(value)",
		},
		{
			name: "local of other def",
			src: `
				def g():
				    hash = 1
				def h():
				    hash(|`,
			want: "hash(value)",
		},
		{
			name: "top-level def",
			src: `
				def hash(x):
				    pass
				def h():
				    hash(|`,
			want: "hash(x)",
		},
		{
			name: "inside unfinished",
			src: `
				def g(hash):
				    foo(1, bar(
				    hash(|`,
			want: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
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
	files := []string{"q.star", "q.bzl", "BUILD.bazel"}
	calls := []string{"json.encode(|", "math.floor(|", "time.now(|"}

	for _, file := range files {
		for _, src := range calls {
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

	nonRules := []string{
		"native.len(|",
		"native.print(|",
		"native.sorted(|",
		"native.nosuchrule(|",
	}
	for _, src := range nonRules {
		if h := signatureWith(t, "q.bzl", src, false, false, newBundledServer); h != nil {
			t.Errorf("%s shows %q", src, h.Label)
		}
	}

	// Shadowed by a local, native is no namespace.
	shadowed := `
		def f(native):
		    native.cc_library(|`
	if h := signatureWith(t, "q.bzl", shadowed, false, false, newBundledServer); h != nil {
		t.Errorf("shadowed native shows %q", h.Label)
	}
}

func TestSignatureHelpNoActiveParameterEncoding(t *testing.T) {
	src := `
		def foo(a, b=1):
		    pass
		foo(zzz=|`

	if h := signatureAt(t, "a.star", src, false); h == nil || h.ActiveRaw != "2" {
		t.Errorf("default client: %+v, want activeParameter 2", h)
	}

	if h := signatureWith(t, "a.star", src, false, true, newSigServer); h == nil || h.ActiveRaw != "null" {
		t.Errorf("null-capable client: %+v, want activeParameter null", h)
	}

	// The client's capability is read from initialize.
	server := newSigServer()
	raw := `{
		"processId": null,
		"rootUri": null,
		"capabilities": {
			"textDocument": {
				"signatureHelp": {
					"signatureInformation": {
						"noActiveParameterSupport": true
					}
				}
			}
		}
	}`
	if _, err := server.handleInitialize(context.Background(), json.RawMessage(raw)); err != nil {
		t.Fatal(err)
	}
	if !server.noActiveParameterSupport {
		t.Error("initialize did not record noActiveParameterSupport")
	}
}

// A bracket that is not a call must not borrow the name in front of it.
func TestSignatureHelpNotInsideIndexOrBrace(t *testing.T) {
	sources := []string{
		`
			def foo(a):
			    pass
			foo[|`,
		`
			def foo(a):
			    pass
			foo{|`,
	}

	for _, src := range sources {
		if h := signatureAt(t, "a.star", src, false); h != nil {
			t.Errorf("%q: %+v", src, h)
		}
	}
}

// The scan runs on every keystroke, so it must not panic on a string that is
// only partly typed, even one that ends the file inside its closing quotes.
func TestSignatureHelpUnfinishedStrings(t *testing.T) {
	sources := []string{
		`f("""a|`,
		`f("""a"|`,
		`f("""a""|`,
		`f('''|`,
		`f("a\|`,
		`f(""|`,
	}

	for _, src := range sources {
		signatureAt(t, "a.star", src, false)
	}
}

// As in buildtools, a carriage return alone does not end a comment or a string.
func TestLoneCarriageReturnIsNoLineBreak(t *testing.T) {
	for _, tc := range []struct {
		content string
		offset  int
		want    bool
	}{
		{"# a\rb", 5, true},
		{"'a\rb", 4, true},
		{"# a\r\nb", 6, false},
		{"'a\r\n", 3, false},
	} {
		if _, got := completionTriviaAt(tc.content, tc.offset); got != tc.want {
			t.Errorf("completionTriviaAt(%q, %d) = %v, want %v", tc.content, tc.offset, got, tc.want)
		}
	}
	if keyword, _ := argumentStart("# x\ry=1", 0, 7); keyword != "" {
		t.Errorf("keyword %q comes from a comment", keyword)
	}
}
