package lsp

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func fieldChoices(t *testing.T, s *Server, path, source string, want ...string) []protocol.CompletionItem {
	t.Helper()
	result, err := s.Handle(t.Context(), keywordRequest(t, s, path, source))
	must(t, err)
	items := result.(*protocol.CompletionList).Items
	got := labels(items)
	if items == nil || !slices.Equal(got, want) {
		t.Errorf("%q in %s: got %v, want %v", source, filepath.Base(path), got, want)
	}
	return items
}

func TestStructFields(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	createTestFile(t, root, "MODULE.bazel", "")
	path := filepath.Join(root, "defs.bzl")
	const def = "s = struct(flavor = \"mint\")\n"
	fieldChoices(t, s, path, def+"x = s.|\n", "flavor")
	fieldChoices(t, s, path, "other = struct(no = 1)\ns = struct(\n strength = f(extra=2), # nested\n flavor = [1, 2],\n)\nx = s.|", "flavor", "strength")
	fieldChoices(t, s, path, def+"def drink():\n    return s.f|\n", "flavor")
	fieldChoices(t, s, path, "def drink():\n    s = struct(local = 1)\n    return s.|", "local")
	fieldChoices(t, s, path, def+"def drink():\n    s = struct(local = 1)\n    return s.|", "local")
	fieldChoices(t, s, path, def+"print(s.|", "flavor")
	fieldChoices(t, s, path, def+"x = s.|\nbroken = [", "flavor")
	fieldChoices(t, s, path, def+"x = s.z|")
	fieldChoices(t, s, path, "json = struct(custom=1)\njson.|", "custom")
	fieldChoices(t, s, path, def+"s.| # after", "flavor")
	fieldChoices(t, s, path, def+"s.|\nstruct = make")
	fieldChoices(t, s, path, "s = struct(flavor += 1)\ns.|")
	fieldChoices(t, s, path, "s = struct(flavor = 1) + x\ns.|")
	fieldChoices(t, s, path, "if flag:\n    s = struct(f = 1)\ns.|")
	fieldChoices(t, s, path, "for item in xs:\n    s = struct(f = 1)\ns.|")
	fieldChoices(t, s, path, "s = struct(flavor=1)\nif flag:\n    s = other\ns.|")
	for _, src := range []string{
		def + "s = other\ns.|", def + "s.|\ns = other", def + "s += more\ns.|",
		def + "def drink(s):\n    return s.|",
		def + "[s.| for s in xs]", def + "def f():\n    return s.|\n    s = 1",
		def + "print('s.|')", def + "# s.|", def + "print(obj.s.|)", def + "x = s.flavor.|",
		def + "a = s\na.|", def + "obj . s.|", "s.|\n" + def,
		"struct = make\n" + def + "s.|", "def struct(flavor): pass\n" + def + "s.|",
		"load(\":other.bzl\", \"struct\")\n" + def + "s.|",
		"def f(struct):\n    s = struct(f=1)\n    return s.|",
		"s = obj.struct(f=1)\ns.|", "s = struct(f=1, **kw)\ns.|",
		"s = struct(*args, f=1)\ns.|", "s = struct(1, f=1)\ns.|",
		"s = struct(f=1, f=2)\ns.|", "s = struct(f=)\ns.|",
		"s = struct(f=1) if ok else other\ns.|", "s = struct(f=1\ns.|",
		"s, t = struct(f=1)\ns.|", "s = struct(f=1).nested\ns.|",
	} {
		fieldChoices(t, s, path, src)
	}
}

func TestStructFieldEdit(t *testing.T) {
	s, _ := projectServer(t)
	s.snippetSupport = true
	root := t.TempDir()
	createTestFile(t, root, ".buckconfig", "")
	path := filepath.Join(root, "defs.bzl")
	const def = "\ufefftea = struct(flavor = \"mint\", strength = 2)\r\n"
	for _, tc := range []struct{ src, want string }{
		{"cup = tea.f|", "cup = tea.flavor"},
		{"x = [\"🍵\", tea.fl|vor] # keep", "x = [\"🍵\", tea.flavor] # keep"},
		{"tea.f|xyz()", "tea.flavor()"},
	} {
		items := fieldChoices(t, s, path, def+tc.src, "flavor")
		if len(items) != 1 {
			continue
		}
		item := items[0]
		edit, ok := item.TextEdit.Value.(protocol.TextEdit)
		if !ok || item.Kind != protocol.CompletionItemKindField || item.InsertTextFormat == protocol.InsertTextFormatSnippet || edit.NewText != "flavor" {
			t.Fatalf("unexpected field item: %+v", item)
		}
		src := def + strings.Replace(tc.src, "|", "", 1)
		a, b := edit.Range.Start, edit.Range.End
		start := lineCharToOffset(src, int(a.Line), int(a.Character))
		end := lineCharToOffset(src, int(b.Line), int(b.Character))
		if got := src[:start] + edit.NewText + src[end:]; got != def+tc.want {
			t.Errorf("applied edit = %q, want %q", got, def+tc.want)
		}
	}
}

func TestStructFieldHosts(t *testing.T) {
	s, _ := projectServer(t)
	const src = "s = struct(flavor=1)\ns.|"
	for _, tc := range []struct {
		marker, name string
		has          bool
	}{
		{"MODULE.bazel", "defs.bzl", true}, {".buckconfig", "defs.bzl", true},
		{"MODULE.bazel", "BUILD", false}, {".buckconfig", "BUCK", true},
		{"", "plain.star", false}, {"MODULE.bazel", "MODULE.bazel", false},
	} {
		root := t.TempDir()
		if tc.marker != "" {
			createTestFile(t, root, tc.marker, "")
		}
		var want []string
		if tc.has {
			want = []string{"flavor"}
		}
		fieldChoices(t, s, filepath.Join(root, tc.name), src, want...)
	}
}

func TestStructFieldRequests(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	createTestFile(t, root, "MODULE.bazel", "")
	path := filepath.Join(root, "defs.bzl")
	const src = "s = struct(f=1)\ns.|"
	req := keywordRequest(t, s, path, src)
	fieldChoices(t, s, path, "s = struct(g=1)\ns.|", "g")
	result, err := s.Handle(t.Context(), req)
	if e, ok := err.(*ResponseError); !ok || e.Code != CodeContentModified || result != nil {
		t.Errorf("stale request got %v, %v", result, err)
	}
	fieldChoices(t, s, path, src, "f")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	result, err = s.Handle(ctx, keywordRequest(t, s, path, src))
	if e, ok := err.(*ResponseError); !ok || e.Code != CodeRequestCancelled || result != nil {
		t.Errorf("cancelled request got %v, %v", result, err)
	}
}

type fieldProvider struct{ *mockProvider }

func (fieldProvider) Environment(string, filekind.Kind) (builtins.Environment, bool) {
	return builtins.Environment{Names: []string{"record", "struct"}, StructConstructor: "record"}, true
}

func TestStructFieldProvider(t *testing.T) {
	s := NewServerWithProvider(nil, fieldProvider{&mockProvider{dialects: []string{"starlark"}}})
	s.initialized = true
	path := filepath.Join(t.TempDir(), "example.star")
	fieldChoices(t, s, path, "s = record(custom = 1)\ns.|", "custom")
	fieldChoices(t, s, path, "s = struct(ignored = 1)\ns.|")
	fieldChoices(t, s, path, "record = custom\ns = record(ignored = 1)\ns.|")
}
