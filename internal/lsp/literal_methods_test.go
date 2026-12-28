package lsp

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func TestLiteralMethodCompletion(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	createTestFile(t, root, "MODULE.bazel", "")
	path := filepath.Join(root, "defs.bzl")
	for _, tc := range []struct{ source, want string }{
		{"s = \"mint\"\nx = s.sta|", "startswith"},
		{"lst = [1, 2]\nlst.ap|", "append"},
		{"d = {\"a\": 1}\nx = d.ke|", "keys"},
	} {
		fieldChoices(t, s, path, tc.source, tc.want)
	}
}

func TestLiteralMethodIdentity(t *testing.T) {
	s, _ := projectServer(t)
	path := filepath.Join(t.TempDir(), "main.star")
	const defs = "s = 'mint'\nlst = []\nd = {'append': 1}\n"
	fieldChoices(t, s, path, defs+"lst.ap|", "append")
	fieldChoices(t, s, path, defs+"d.ap|")
	fieldChoices(t, s, path, defs+"lst.ke|")
	fieldChoices(t, s, path, defs+"s.ke|")
	fieldChoices(t, s, path, defs+"d.sta|")
	fieldChoices(t, s, path, defs+"lst.sta|")
	fieldChoices(t, s, path, defs+"s.ap|")
	fieldChoices(t, s, path, defs+"x = d['ap|']", "append")
	fieldChoices(t, s, path, defs+"def f():\n    s = {}\n    return s.ke|", "keys")
	fieldChoices(t, s, path, "json = []\njson.ap|", "append")
	fieldChoices(t, s, path, "s = r'mint'\nprint(s.sta|", "startswith")
	for _, src := range []string{
		defs + "def f(s):\n    return s.|", defs + "def f():\n    x = s.|\n    s = 1",
		defs + "[s.| for s in xs]", defs + "s = []\ns.|",
		defs + "s.|\ns = []", defs + "# s.|", defs + "print('lst.|')", defs + "obj.s.|",
		"x = factory()\nx.|", "x = 3.14\nx.|", "x = b'mint'\nx.|",
		"x = {'a'}\nx.|", "x = [] if ok else {}\nx.|",
	} {
		fieldChoices(t, s, path, src)
	}
}

// Assignments that are not one literal need the type of the value.
func TestMethodsOfOtherAssignments(t *testing.T) {
	s, _ := projectServer(t)
	path := filepath.Join(t.TempDir(), "main.star")
	for _, src := range []string{
		"y = []\nx = y\nx.ap|", "x = [1,,2]\nx.ap|", "if ok:\n    x = []\nx.ap|", "x = [] + []\nx.ap|", "x.ap|\nx = []",
	} {
		fieldChoices(t, s, path, src, "append")
	}
}

func TestLiteralMethodEdits(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	createTestFile(t, root, ".buckconfig", "")
	path := filepath.Join(root, "defs.bzl")
	const header = "\ufefflst = [1]\r\n"
	for _, tc := range []struct {
		snippets  bool
		src, want string
		kind      protocol.CompletionItemKind
	}{
		{false, "lst.ap|", "lst.append", protocol.CompletionItemKindMethod},
		{true, "lst.ap|", "lst.append($0)", protocol.CompletionItemKindMethod},
		{true, "lst.ap|xyz(1)", "lst.append(1)", protocol.CompletionItemKindMethod},
		{true, "lst.ap|xyz (1)", "lst.append (1)", protocol.CompletionItemKindMethod},
		{true, "x = ['🍵', lst.ap|p] # keep", "x = ['🍵', lst.append($0)] # keep", protocol.CompletionItemKindMethod},
		{true, "s = struct(append = 1)\ns.ap|", "s = struct(append = 1)\ns.append", protocol.CompletionItemKindField},
	} {
		s.snippetSupport = tc.snippets
		items := fieldChoices(t, s, path, header+tc.src, "append")
		if len(items) != 1 {
			continue
		}
		item := items[0]
		edit, ok := item.TextEdit.Value.(protocol.TextEdit)
		if !ok || item.Kind != tc.kind || (item.InsertTextFormat == protocol.InsertTextFormatSnippet) != strings.Contains(tc.want, "$0") {
			t.Fatalf("%q: unexpected item %+v", tc.src, item)
		}
		src := header + strings.Replace(tc.src, "|", "", 1)
		a, b := edit.Range.Start, edit.Range.End
		start := lineCharToOffset(src, int(a.Line), int(a.Character))
		end := lineCharToOffset(src, int(b.Line), int(b.Character))
		if got := src[:start] + edit.NewText + src[end:]; got != header+tc.want {
			t.Errorf("edit %q, want %q", got, header+tc.want)
		}
	}
}

func TestLiteralMethodHosts(t *testing.T) {
	s, _ := projectServer(t)
	for _, tc := range []struct {
		marker, file string
		want         []string
	}{
		{"MODULE.bazel", "defs.bzl", nil},
		{"MODULE.bazel", "BUILD", nil},
		{".buckconfig", "defs.bzl", []string{"codepoints"}},
		{".buckconfig", "BUCK", []string{"codepoints"}},
		{"", "main.star", []string{"codepoint_ords", "codepoints"}},
	} {
		root := t.TempDir()
		if tc.marker != "" {
			createTestFile(t, root, tc.marker, "")
		}
		path := filepath.Join(root, tc.file)
		fieldChoices(t, s, path, "s = ''\ns.cod|", tc.want...)
		fieldChoices(t, s, path, "s = []\ns.|", "append", "clear", "extend", "index", "insert", "pop", "remove")
		fieldChoices(t, s, path, "s = {}\ns.|", "clear", "get", "items", "keys", "pop", "popitem", "setdefault", "update", "values")
	}
}

type methodProvider struct {
	*mockProvider
	methods builtins.LiteralMethods
}

func (p methodProvider) Environment(string, filekind.Kind) (builtins.Environment, bool) {
	return builtins.Environment{LiteralMethods: p.methods}, true
}

func TestLiteralMethodProvider(t *testing.T) {
	host := methodProvider{mockProvider: &mockProvider{dialects: []string{"starlark"}}}
	path := filepath.Join(t.TempDir(), "example.star")
	empty := NewServerWithProvider(nil, host)
	if _, ok := empty.memberEnvironment(pathToURI(path)); ok {
		t.Error("empty host should skip member analysis")
	}

	host.methods.String = []string{"zip", "blend", "zip"}
	s := NewServerWithProvider(nil, host)
	s.initialized = true
	fieldChoices(t, s, path, "s = 'mint'\ns.|", "blend", "zip")
	fieldChoices(t, s, path, "s = []\ns.|")
}

func TestLiteralMethodChanges(t *testing.T) {
	s, _ := projectServer(t)
	path := filepath.Join(t.TempDir(), "main.star")
	req := keywordRequest(t, s, path, "s = []\ns.ap|")
	fieldChoices(t, s, path, "s = {}\ns.ke|", "keys")
	result, err := s.Handle(t.Context(), req)
	if e, ok := err.(*ResponseError); !ok || e.Code != CodeContentModified || result != nil {
		t.Errorf("stale request got %v, %v", result, err)
	}
	fieldChoices(t, s, path, "s = []\ns.ap|", "append")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	result, err = s.Handle(ctx, keywordRequest(t, s, path, "s = []\ns.ap|"))
	if e, ok := err.(*ResponseError); !ok || e.Code != CodeRequestCancelled || result != nil {
		t.Errorf("cancelled request got %v, %v", result, err)
	}
}
