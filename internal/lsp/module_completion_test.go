package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// complete opens content and requests completion at the end of its last line.
func complete(t *testing.T, s *Server, uri, content string) []protocol.CompletionItem {
	t.Helper()
	s.documents[uri] = &Document{URI: uri, Content: content}
	lines := strings.Split(content, "\n")
	last := lines[len(lines)-1]
	params, err := json.Marshal(protocol.CompletionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: uint32(len(lines) - 1), Character: uint32(utf16Len(last))},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.handleCompletion(t.Context(), params, nil)
	if err != nil {
		t.Fatal(err)
	}
	return result.(*protocol.CompletionList).Items
}

func labelsOfKind(items []protocol.CompletionItem, kind protocol.CompletionItemKind) []string {
	var labels []string
	for _, item := range items {
		if item.Kind == kind {
			labels = append(labels, item.Label)
		}
	}
	return labels
}

func labels(items []protocol.CompletionItem) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.Label)
	}
	return out
}

func TestPlainCompletionHasNoImplicitModules(t *testing.T) {
	for _, s := range []*Server{NewServer(nil), NewServerWithProvider(nil, nil)} {
		for _, content := range []string{"", "js", "ma", "ti", "json.", "json.en", "math.", "math.p", "time.n", "x = json."} {
			for _, uri := range []string{"file:///main.star", "file:///BUILD.bazel", "file:///main.bzl"} {
				items := complete(t, s, uri, content)
				if mods := labelsOfKind(items, protocol.CompletionItemKindModule); len(mods) != 0 {
					t.Errorf("%s %q offered modules %v", uri, content, mods)
				}
				if strings.Contains(content, ".") && len(items) != 0 {
					t.Errorf("%s %q offered members %v", uri, content, labels(items))
				}
			}
		}
	}
}

func TestPlainCompletionKeepsCoreItems(t *testing.T) {
	s := NewServer(nil)
	if got := labels(complete(t, s, "file:///main.star", "my_value = 1\npri")); !slices.Contains(got, "print") {
		t.Errorf("missing print in %v", got)
	}
	if got := labels(complete(t, s, "file:///main.star", "my_value = 1\nmy_")); !slices.Equal(got, []string{"my_value"}) {
		t.Errorf("document symbols = %v", got)
	}
}

// recipeModules is a synthetic host that advertises one module for its own
// file kind and nothing for other documents.
type recipeModules struct{ builtins.Provider }

func (recipeModules) Modules(dialect string, kind filekind.Kind) []builtins.TypeDef {
	if dialect != "recipe" || kind != "menu" {
		return nil
	}
	return []builtins.TypeDef{{
		Name:    "kitchen",
		Doc:     "Kitchen helpers.",
		Methods: []builtins.Signature{{Name: "bake", Doc: "Bake a recipe."}, {Name: "boil"}},
		Fields:  []builtins.Field{{Name: "oven_temp", Type: "int"}},
	}, {Name: "input"}}
}

func newRecipeServer() *Server {
	cls := classifier.ClassifierFunc(func(path string) (classifier.Classification, error) {
		if filepath.Ext(path) == ".menu" {
			return classifier.Classification{Dialect: "recipe", FileKind: "menu"}, nil
		}
		return classifier.Classification{}, errors.New("unknown file")
	})
	return NewServerWithDialect(nil, cls, recipeModules{NewDefaultProvider()})
}

func TestSyntheticModuleProvider(t *testing.T) {
	s := newRecipeServer()
	s.snippetSupport = true
	const menu, plain = "file:///dinner.menu", "file:///main.star"

	if got := labelsOfKind(complete(t, s, menu, "kit"), protocol.CompletionItemKindModule); !slices.Equal(got, []string{"kitchen"}) {
		t.Errorf("module items = %v", got)
	}
	members := complete(t, s, menu, "x = kitchen.b")
	if got := labels(members); !slices.Equal(got, []string{"bake", "boil"}) {
		t.Fatalf("members = %v", got)
	}
	if bake := members[0]; bake.Kind != protocol.CompletionItemKindFunction || bake.InsertText != "bake($0)" ||
		bake.InsertTextFormat != protocol.InsertTextFormatSnippet || bake.Detail != "kitchen.bake" {
		t.Errorf("bake item = %+v", bake)
	}
	fields := complete(t, s, menu, "kitchen.o")
	if len(fields) != 1 || fields[0].Label != "oven_temp" || fields[0].Kind != protocol.CompletionItemKindConstant ||
		fields[0].InsertText != "" || fields[0].Detail != "kitchen.oven_temp" {
		t.Errorf("field items = %+v", fields)
	}
	// Host metadata replaces the standard table rather than adding to it.
	if got := complete(t, s, menu, "json.en"); len(got) != 0 {
		t.Errorf("json members in host document = %v", labels(got))
	}
	// A plain buffer open in the same server keeps plain behavior.
	for _, content := range []string{"kit", "kitchen.b", "js"} {
		if got := labelsOfKind(complete(t, s, plain, content), protocol.CompletionItemKindModule); len(got) != 0 {
			t.Errorf("plain %q offered modules %v", content, got)
		}
		if strings.Contains(content, ".") {
			if got := complete(t, s, plain, content); len(got) != 0 {
				t.Errorf("plain %q offered members %v", content, labels(got))
			}
		}
	}
}

func TestBundledModuleCompletionsPreserved(t *testing.T) {
	s := newBundledServer()
	s.snippetSupport = true
	uris := []string{
		"file:///ws/main.star", "file:///ws/BUILD.bazel", "file:///ws/defs.bzl",
		"file:///ws/MODULE.bazel", "file:///ws/BUCK", "file:///ws/Tiltfile",
	}
	for _, uri := range uris {
		want := []string{"json", "math", "time"}
		if strings.HasSuffix(uri, ".bzl") {
			want = append(want, "attr")
		}
		slices.Sort(want)
		got := labelsOfKind(complete(t, s, uri, ""), protocol.CompletionItemKindModule)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s modules = %v", uri, got)
		}
		if got := labels(complete(t, s, uri, "json.en")); !slices.Equal(got, []string{"encode"}) {
			t.Errorf("%s json.en = %v", uri, got)
		}
		if got := labels(complete(t, s, uri, "time.")); !slices.Equal(got, []string{"now", "parse_time", "parse_duration", "time", "from_timestamp"}) {
			t.Errorf("%s time. = %v", uri, got)
		}
		pi := complete(t, s, uri, "math.p")
		if got := labels(pi); !slices.Equal(got, []string{"pow", "pi"}) {
			t.Fatalf("%s math.p = %v", uri, got)
		}
		if pi[0].InsertText != "pow($0)" || pi[1].Kind != protocol.CompletionItemKindConstant || pi[1].InsertText != "" {
			t.Errorf("%s math.p items = %+v", uri, pi)
		}
	}
}

func TestModuleCompletionShadowing(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    []string // nil means the module must not be offered
	}{
		{"unbound", "x = 1\njson.en", []string{"encode"}},
		{"global assignment", "json = {}\njson.en", nil},
		{"later global assignment", "def f():\n    return json.en\njson = {}", nil},
		{"parameter", "def f(json):\n    return json.en", nil},
		{"local assignment", "def f():\n    json = {}\n    return json.en", nil},
		{"other function local", "def f():\n    json = {}\n\ndef g():\n    return json.en", []string{"encode"}},
		{"loaded alias", "load(\"//tools:defs.bzl\", \"json\")\njson.en", nil},
		{"loop variable", "for json in []:\n    json.en", nil},
		{"comprehension", "x = [json.en for json in []]", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newBundledServer()
			content := tc.content
			// Complete after the "json.en" occurrence, not at the end of the buffer.
			before, _, _ := strings.Cut(content, "json.en")
			prefixContent := before + "json.en"
			items := completeAt(t, s, "file:///main.star", content, prefixContent)
			if got := labels(items); !slices.Equal(got, tc.want) {
				t.Errorf("members = %v, want %v", got, tc.want)
			}
		})
	}
}

// completeAt opens content and completes at the end of upTo, a prefix of content.
func completeAt(t *testing.T, s *Server, uri, content, upTo string) []protocol.CompletionItem {
	t.Helper()
	s.documents[uri] = &Document{URI: uri, Content: content}
	lines := strings.Split(upTo, "\n")
	params, err := json.Marshal(protocol.CompletionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: uint32(len(lines) - 1), Character: uint32(utf16Len(lines[len(lines)-1]))},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.handleCompletion(t.Context(), params, nil)
	if err != nil {
		t.Fatal(err)
	}
	return result.(*protocol.CompletionList).Items
}

func TestModuleNameCompletionShadowing(t *testing.T) {
	s := newBundledServer()
	items := complete(t, s, "file:///main.star", "json = {}\njs")
	if got := labels(items); !slices.Equal(got, []string{"json"}) || items[0].Kind != protocol.CompletionItemKindVariable {
		t.Errorf("items = %+v, want only the variable", items)
	}
	// A function local does not hide the module at module level.
	items = complete(t, s, "file:///main.star", "def f():\n    time = 1\nti")
	if got := labelsOfKind(items, protocol.CompletionItemKindModule); !slices.Equal(got, []string{"time"}) {
		t.Errorf("modules = %v", got)
	}
	// Synthetic host modules follow the same precedence.
	r := newRecipeServer()
	// A prefix that is also a keyword must not defeat shadowing.
	if got := labelsOfKind(complete(t, r, "file:///dinner.menu", "in"), protocol.CompletionItemKindModule); !slices.Equal(got, []string{"input"}) {
		t.Errorf("unbound in offered modules %v", got)
	}
	if got := labelsOfKind(complete(t, r, "file:///dinner.menu", "input = 1\nin"), protocol.CompletionItemKindModule); len(got) != 0 {
		t.Errorf("bound input offered module %v", got)
	}
	if got := labels(complete(t, r, "file:///dinner.menu", "def f(kitchen):\n    kitchen.b")); len(got) != 0 {
		t.Errorf("parameter kitchen offered %v", got)
	}
}

func TestModuleCompletionIncompleteEdits(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    []string
	}{
		{"trailing dot", "x = json.", []string{"decode", "encode", "indent"}},
		{"bound trailing dot", "json = {}\nx = json.", []string{"clear", "get", "items", "keys", "pop", "popitem", "setdefault", "update", "values"}},
		{"unknown trailing dot", "json = make()\nx = json.", nil},
		{"open call", "print(json.en", []string{"encode"}},
		{"bound open call", "json = {}\nprint(json.en", nil},
		{"parameter in open call", "def f(json):\n    return str(json.", nil},
		{"broken later line", "json = {}\njson.en\ndef broken(:", nil},
		{"unicode before prefix", "s = \"é😀\"; json.en", []string{"encode"}},
		{"bound unicode before prefix", "json = {}\ns = \"é😀\"; json.en", nil},
		{"bound with CRLF", "json = {}\r\nx = 1\r\njson.en", nil},
		{"cursor inside name", "json = {}\njson.en|code(1)", nil},
		{"cursor inside unbound name", "json.en|code(1)", []string{"encode"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newBundledServer()
			before, _, _ := strings.Cut(tc.content, "\ndef broken")
			before, _, _ = strings.Cut(before, "|")
			content := strings.Replace(tc.content, "|", "", 1)
			got := labels(completeAt(t, s, "file:///main.star", content, before))
			if !slices.Equal(got, tc.want) {
				t.Errorf("members = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCompletionPrefixUnicodeRegression(t *testing.T) {
	if got := getCompletionPrefix("café", 0, 4); got != "café" {
		t.Errorf("got %q", got)
	}
}

func TestCompletionSnippetCapabilityRegression(t *testing.T) {
	for _, support := range []bool{false, true} {
		server := NewServer(nil)
		init, _ := json.Marshal(map[string]any{"capabilities": map[string]any{"textDocument": map[string]any{"completion": map[string]any{"completionItem": map[string]any{"snippetSupport": support}}}}})
		if _, err := server.handleInitialize(context.Background(), init); err != nil {
			t.Fatal(err)
		}
		uri := "file:///test.star"
		server.documents[uri] = &Document{URI: uri, Content: "len"}
		params, _ := json.Marshal(protocol.CompletionParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}, Position: protocol.Position{Character: 3}}})
		result, err := server.handleCompletion(context.Background(), params, nil)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, item := range result.(*protocol.CompletionList).Items {
			if item.Label == "len" {
				found = true
				if (item.InsertTextFormat == protocol.InsertTextFormatSnippet) != support {
					t.Errorf("support %v: %+v", support, item)
				}
			}
		}
		if !found {
			t.Fatal("missing len")
		}
	}
}

// A call that already has its "(" gets only the name.
func TestCompletionBeforeExistingParenthesis(t *testing.T) {
	const helper = "def helper(x):\n    return x\n\n"
	for _, tc := range []struct{ before, after, label, want string }{
		{"prin", "(\"x\")\n", "print", "print"},
		{helper + "x = [hel", "(1)]\n", "helper", "helper"},
		{"json.enc", "(1)\n", "encode", "encode"},
		{"pr", "in(\"x\")\n", "print", "print"}, // the cursor is inside the name
		{"prin", " \t(\"x\")\n", "print", "print"},
		{"prin", "(\"x\")\r\n", "print", "print"},
		{"x = \"\U0001F600\"; prin", "(\"x\")\n", "print", "print"},

		{"prin", "", "print", "print($0)"},
		{"prin", "\n(1, 2)\n", "print", "print($0)"},
		{"x = [prin", ", (1, 2)]\n", "print", "print($0)"},
		{"f(prin", ")\n", "print", "print($0)"},
		{"prin", "  # (x)\n", "print", "print($0)"},
	} {
		t.Run(tc.before+"|"+tc.after, func(t *testing.T) {
			s := newBundledServer()
			s.snippetSupport = true
			items := completeAt(t, s, "file:///ws/main.star", tc.before+tc.after, tc.before)
			i := slices.IndexFunc(items, func(item protocol.CompletionItem) bool { return item.Label == tc.label })
			if i < 0 {
				t.Fatalf("no %q in %v", tc.label, labels(items))
			}

			format := protocol.InsertTextFormatPlainText
			if strings.Contains(tc.want, "$0") {
				format = protocol.InsertTextFormatSnippet
			}
			if got := items[i]; got.InsertText != tc.want || got.InsertTextFormat != format {
				t.Errorf("inserts %q with format %d, want %q with %d", got.InsertText, got.InsertTextFormat, tc.want, format)
			}
		})
	}
}

type failingCompletionProvider struct{ builtins.Provider }

func (f failingCompletionProvider) Builtins(string, filekind.Kind) (builtins.Builtins, error) {
	return builtins.Builtins{}, errors.New("unavailable")
}

func TestCompletionProviderFailureKeepsConstants(t *testing.T) {
	server := NewServerWithProvider(nil, failingCompletionProvider{NewDefaultProvider()})
	got := labels(complete(t, server, "file:///test.star", ""))
	for _, name := range []string{"True", "False", "None"} {
		if !slices.Contains(got, name) {
			t.Errorf("missing %s", name)
		}
	}
}

func TestCompletionSuppressesCommentsAndStringsRegression(t *testing.T) {
	for _, source := range []string{"# pri", `value = "pri`, "value = '''\npri", `value = r"pri`} {
		t.Run(source, func(t *testing.T) {
			if got := complete(t, NewServer(nil), "file:///test.star", source); len(got) != 0 {
				t.Errorf("completion inside comment or string: %+v", got)
			}
		})
	}
}

func TestCompletionLexicalBoundaryRegression(t *testing.T) {
	server := NewServer(nil)
	for _, tc := range []struct {
		source, before string
		suppressed     bool
	}{
		{`value = "print"`, `value = "pri`, true},
		{`value = "a\"print"`, `value = "a\"pri`, true},
		{`value = "a""print"`, `value = "a""pri`, true},
		{"value = '''first\nprint'''", "value = '''first\npri", true},
		{"# print\npri", "# print\npri", false},
		{`value = "hello"; pri`, `value = "hello"; pri`, false},
		{`value = "# not comment"; pri`, `value = "# not comment"; pri`, false},
	} {
		t.Run(tc.source+tc.before, func(t *testing.T) {
			got := completeAt(t, server, "file:///test.star", tc.source, tc.before)
			if tc.suppressed && len(got) != 0 {
				t.Errorf("completion in literal: %+v", got)
			}
			if !tc.suppressed && !slices.Contains(labels(got), "print") {
				t.Errorf("missing completion after literal/comment: %+v", got)
			}
		})
	}
}

func TestBazel9NativeRuleCompletions(t *testing.T) {
	s := newBundledServer()
	for _, name := range []string{"cc_shared_library", "cc_static_library", "java_plugins_flag_alias", "memprof_profile", "propeller_optimize", "starlark_doc_extract"} {
		items := complete(t, s, "file:///BUILD.bazel", name)
		if !slices.Contains(labelsOfKind(items, protocol.CompletionItemKindFunction), name) {
			t.Errorf("missing Bazel native function completion %s: %v", name, labels(items))
		}
	}
}

// A name is offered once, as the innermost binding that the cursor can see.
func TestCompletionOffersEachNameOnce(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		want          map[string]string // label to detail
	}{
		{"tuple assignment", "first, second = 1, 2\nse", map[string]string{"second": "variable"}},
		{"nested targets", "(sea, [seb, sec]) = v\nse", map[string]string{"sea": "variable", "seb": "variable", "sec": "variable"}},
		{"reassigned", "value = 1\nvalue = 2\nval", map[string]string{"value": "variable"}},
		{"reassigned function", "def value():\n    pass\n\nvalue = 2\nval", map[string]string{"value": "variable"}},
		{"parameter over global", "value = 1\ndef f(value):\n    val", map[string]string{"value": "parameter"}},
		{"function over builtin", "def len(x):\n    pass\n\nle", map[string]string{"len": "function"}},
		{"parameter over builtin", "def f(len):\n    le", map[string]string{"len": "parameter"}},
		{"load over global", "load(\":m.bzl\", \"value\")\ndef f():\n    val", map[string]string{"value": "loaded symbol"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := map[string]string{}
			for _, item := range complete(t, NewServer(nil), "file:///a.star", tc.content) {
				if previous, twice := got[item.Label]; twice {
					t.Errorf("%q offered as %q and %q", item.Label, previous, item.Detail)
				}
				got[item.Label] = item.Detail
			}
			for label, detail := range tc.want {
				if got[label] != detail {
					t.Errorf("%q offered as %q, want %q", label, got[label], detail)
				}
			}
		})
	}
}

func TestSyntheticModuleMemberHover(t *testing.T) {
	s := newRecipeServer()
	for _, tc := range []struct {
		uri, text  string
		line, char int
		want       string
	}{
		{"file:///dinner.menu", "kitchen.bake()", 0, 9, "bake("},
		{"file:///dinner.menu", "kitchen.boil()", 0, 9, ""},
		{"file:///dinner.menu", "kitchen.oven_temp", 0, 10, "oven_temp: int"},
		{"file:///main.star", "kitchen.bake()", 0, 9, ""},
		{"file:///dinner.menu", "kitchen = 1\nkitchen.bake()", 1, 9, ""},
	} {
		got := hoverAt(t, s, tc.uri, tc.text, tc.line, tc.char)
		if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
			t.Errorf("%s %q: hover = %q, want %q", tc.uri, tc.text, got, tc.want)
		}
	}
}

func TestUndocumentedBundledModuleMemberHover(t *testing.T) {
	s := newBundledServer()
	for _, text := range []string{"math.sqrt(4)", "json.encode(4)"} {
		if got := hoverAt(t, s, "file:///main.star", text, 0, strings.IndexByte(text, '.')+2); got != "" {
			t.Errorf("%q: unexpected hover %q", text, got)
		}
	}
}
