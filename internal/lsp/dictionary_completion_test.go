package lsp

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/starlark-cst-go/syntax"

	"github.com/albertocavalcante/sky/internal/protocol"
)

func TestDictionaryKeyCompletion(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	createTestFile(t, root, "MODULE.bazel", "")
	path := filepath.Join(root, "dict.bzl")
	fieldChoices(t, s, path, "d = {\"flavor\": 1}\nx = d[\"|\"]\n", "flavor")
	const defs = "prices = {\"mint\": 2, \"vanilla\": 3}\n"
	fieldChoices(t, s, path, defs+"cost = prices[\"mi|\"]", "mint")
	fieldChoices(t, s, path, defs+"prices.ke|", "keys")
	fieldChoices(t, s, path, defs+"prices [ '|']", "mint", "vanilla")
	fieldChoices(t, s, path, defs+"prices.clear()\nprices['|']", "mint", "vanilla")
	fieldChoices(t, s, path, "d = {'b':0,'a':1,2:2,name:3,'\\x61':4}\nd['|']", "a", "b")
	fieldChoices(t, s, path, "d = {'':1, ' ':2, 'a\\n':3, 'valid':4}\nd['|']", "valid")
	custom := NewServerWithProvider(nil, &mockProvider{dialects: []string{"starlark"}})
	custom.initialized = true
	fieldChoices(t, custom, path, defs+"prices['mi|']", "mint")
	for _, expr := range []string{
		"prices['v|':]", "prices[f('mi|')]", "x = ['mi|']", "print('mi|')",
		"# prices['mi|']", "prices['mi|", "prices['mi|'", "prices['''mi|''']",
		"prices[r'mi|']", "prices[b'mi|']", "prices['m\\|i']", "prices['mi|\\q']",
		"prices['m\\x6|9']", "prices['mi|zz\\\n']", "prices['xx|']", "load(':m.bzl', 'mi|')",
	} {
		fieldChoices(t, s, path, defs+expr)
	}
}

func TestDictionaryKeyEdits(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	createTestFile(t, root, ".buckconfig", "")
	path := filepath.Join(root, "defs.bzl")
	s.snippetSupport = true
	const defs = "\ufeffd = {\"mint\":1,\"it's\":2,'a\"b':3,'🍵tea':4,'$0':5,'c\\\\d':6}\r\n"
	for _, tc := range []struct{ src, key, want string }{
		{"x = ['🍵', d[\"mi|zz\"]] # keep", "mint", "x = ['🍵', d[\"mint\"]] # keep"},
		{"d['it|']", "it's", "d['it\\'s']"},
		{"d[\"a|\"]", "a\"b", "d[\"a\\\"b\"]"},
		{"d['🍵|x']", "🍵tea", "d['🍵tea']"},
		{"d['$|']", "$0", "d['$0']"},
		{"d['c\\\\|']", "c\\d", "d['c\\\\d']"},
		{"d['\\x6d|']", "mint", "d['mint']"},
	} {
		items := fieldChoices(t, s, path, defs+tc.src, tc.key)
		if len(items) != 1 {
			continue
		}
		item := items[0]
		edit, ok := item.TextEdit.Value.(protocol.TextEdit)
		if !ok || item.Kind != protocol.CompletionItemKindValue || item.InsertTextFormat == protocol.InsertTextFormatSnippet {
			t.Fatalf("unexpected key item %+v", item)
		}
		src := defs + strings.Replace(tc.src, "|", "", 1)
		a, b := edit.Range.Start, edit.Range.End
		start := lineCharToOffset(src, int(a.Line), int(a.Character))
		end := lineCharToOffset(src, int(b.Line), int(b.Character))
		if got := src[:start] + edit.NewText + src[end:]; got != defs+tc.want {
			t.Errorf("edit %q, want %q", got, defs+tc.want)
		}
		if decoded, ok := syntax.Unquote(src[start-1:start] + edit.NewText + src[end:end+1]); !ok || decoded != tc.key {
			t.Errorf("decoded %q, want %q", decoded, tc.key)
		}
	}
}

func TestDictionaryKeySnapshot(t *testing.T) {
	s, _ := projectServer(t)
	path := filepath.Join(t.TempDir(), "main.star")
	const src = "d = {'mint':1}\nd['|']"
	req := keywordRequest(t, s, path, src)
	fieldChoices(t, s, path, "d = {'tea':1}\nd['|']", "tea")
	result, err := s.Handle(t.Context(), req)
	if e, ok := err.(*ResponseError); !ok || e.Code != CodeContentModified || result != nil {
		t.Errorf("stale request got %v, %v", result, err)
	}
	fieldChoices(t, s, path, src, "mint")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	result, err = s.Handle(ctx, keywordRequest(t, s, path, src))
	if e, ok := err.(*ResponseError); !ok || e.Code != CodeRequestCancelled || result != nil {
		t.Errorf("cancelled request got %v, %v", result, err)
	}
}
