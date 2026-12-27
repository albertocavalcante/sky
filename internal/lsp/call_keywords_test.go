package lsp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
)

func keywordRequest(t *testing.T, s *Server, path, src string) *Request {
	t.Helper()
	before, after, ok := strings.Cut(src, "|")
	if !ok {
		t.Fatal("missing cursor")
	}
	uri := pathToURI(path)
	openDoc(s, uri, before+after)
	line, col := offsetToPosition(before+after, len(before))
	p, err := json.Marshal(protocol.CompletionParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: uri}, Position: protocol.Position{Line: line, Character: col},
	}})
	must(t, err)
	req := &Request{Method: "textDocument/completion", ID: rawID(1), Params: p}
	s.PrepareRequest(req)
	return req
}

func checkCallKeywords(t *testing.T, s *Server, path, src string, want ...string) []protocol.CompletionItem {
	t.Helper()
	result, err := s.Handle(t.Context(), keywordRequest(t, s, path, src))
	must(t, err)
	items := result.(*protocol.CompletionList).Items
	var got []string
	for _, item := range items {
		if strings.HasSuffix(item.Label, "=") {
			got = append(got, item.Label)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("%q: got %v, want %v", src, got, want)
	}
	return items
}

func TestCallKeywords(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "use.bzl")
	s := openFolders(t, pathToURI(root))
	const defs = "def mix(flavor, strength = (1, 2), *, hot = True): pass\ndef inner(value): pass\n"
	for _, tc := range []struct{ src, want string }{
		{"mix(|)", "flavor= strength= hot="},
		{"mix(fla|", "flavor="},
		{"mix(\"tea\", st|)", "strength="},
		{"mix(strength=2, |)", "flavor= hot="},
		{"mix(|, strength=2)", "flavor= hot="},
		{"mix(|, hot=inner((1, 2)), flavor=\"a,b\")", "strength="},
		{"mix(lambda x, y: (x,y), # , hot = True\n |)", "strength= hot="},
		{"mix(inner(|))", "value="},
		{"mix(\"🍵\", # hot=\r\n st|)", "strength="},
		{"mix(flavor=|)", ""},
		{"mix(1 + |)", ""},
		{"mix([|])", ""},
		{"mix((|))", ""},
		{"mix(**kw, |)", ""},
		{"mix(*args, |)", ""},
		{"mix(|, **kw)", ""},
		{"mix(|, strength=lambda x, y: x, hot=False)", "flavor="},
		{"mix(|, hot={1: [2, 3]}, # flavor=4,\n strength=2)", "flavor="},
		{"mix(|12)", ""},
		{"mix(|tea)", ""},
		{"mix(|, 1)", ""},
		{"mix(x| == 2)", ""},
		{"mix(| + 1)", ""},
		{"mix(\"st|\")", ""},
		{"mix(# st|\n)", ""},
		{"mix(st|]", ""},
		{"obj.mix(|)", ""},
		{"def f(mix):\n    mix(|)", ""},
		{"mix = None\nmix(|)", ""},
	} {
		checkCallKeywords(t, s, path, defs+tc.src, strings.Fields(tc.want)...)
	}
	checkCallKeywords(t, s, path, "def f(a,*args,b,**kw): pass\nf(1,2,|)", "b=")
	items := checkCallKeywords(t, s, path, defs+"tea = 1\nmix(flavor=te|)")
	if !slices.ContainsFunc(items, func(item protocol.CompletionItem) bool { return item.Label == "tea" }) {
		t.Error("expression completion missing in keyword value")
	}
}

func TestCallKeywordEdits(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "use.bzl")
	s := openFolders(t, pathToURI(root))
	const def = "def mix(flavor, strength = 1): pass\r\n"
	for _, snippets := range []bool{false, true} {
		s.snippetSupport = snippets
		for _, tc := range []struct{ src, want string }{
			{"mix(\"🍵\", st|)", "mix(\"🍵\", strength=)"},
			{"mix(\"🍵\", st|uff = 2)", "mix(\"🍵\", strength = 2)"},
			{"mix(\"🍵\", st|uff=2)", "mix(\"🍵\", strength=2)"},
			{"mix(\"🍵\", |strength=2)", "mix(\"🍵\", strength=2)"},
		} {
			items := checkCallKeywords(t, s, path, def+tc.src, "strength=")
			for _, item := range items {
				if item.Label != "strength=" {
					continue
				}
				edit, ok := item.TextEdit.Value.(protocol.TextEdit)
				if !ok || item.InsertTextFormat == protocol.InsertTextFormatSnippet {
					t.Fatalf("expected plain edit, got %+v", item)
				}
				text := strings.Replace(def+tc.src, "|", "", 1)
				start, end := edit.Range.Start, edit.Range.End
				a, b := lineCharToOffset(text, int(start.Line), int(start.Character)), lineCharToOffset(text, int(end.Line), int(end.Character))
				if got := text[:a] + edit.NewText + text[b:]; got != def+tc.want {
					t.Errorf("edited %q to %q, want %q", tc.src, got, tc.want)
				}
			}
		}
	}
}

func TestCallKeywordImport(t *testing.T) {
	s, root := diskWorkspace(t, "def blend(flavor, strength=1): pass\n")
	path := filepath.Join(root, "client.bzl")
	lib := pathToURI(filepath.Join(root, "lib.bzl"))
	const load = "load(\":lib.bzl\", mix = \"blend\")\n"
	const src = load + "mix(|)"
	checkCallKeywords(t, s, path, src, "flavor=", "strength=")
	checkCallKeywords(t, s, path, load+"def f(mix):\n    mix(|)")
	req := keywordRequest(t, s, path, src)
	openDoc(s, lib, "def blend(color): pass\n")
	result, err := s.Handle(t.Context(), req)
	if e, ok := err.(*ResponseError); !ok || e.Code != CodeContentModified || result != nil {
		t.Errorf("stale result %T, error %v", result, err)
	}
	checkCallKeywords(t, s, path, src, "color=")
	req = keywordRequest(t, s, path, src)
	openDoc(s, pathToURI(filepath.Join(root, "other.bzl")), "x=1\n")
	result, err = s.Handle(t.Context(), req)
	must(t, err)
	if !slices.ContainsFunc(result.(*protocol.CompletionList).Items, func(item protocol.CompletionItem) bool { return item.Label == "color=" }) {
		t.Error("unrelated edit suppressed keyword")
	}
	openDoc(s, lib, "def blend(")
	checkCallKeywords(t, s, path, src)
	openDoc(s, lib, "x = 1\n")
	checkCallKeywords(t, s, path, src)
	callLSP(t, s, "textDocument/didClose", map[string]any{"textDocument": map[string]any{"uri": lib}})
	checkCallKeywords(t, s, path, src, "flavor=", "strength=")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	result, err = s.Handle(ctx, keywordRequest(t, s, path, src))
	if e, ok := err.(*ResponseError); !ok || e.Code != CodeRequestCancelled || result != nil {
		t.Errorf("cancelled result %T, error %v", result, err)
	}
}

func TestCallKeywordMappedAlias(t *testing.T) {
	s, root := mappedProject(t)
	caller := filepath.Join(root, "app", "BUCK")
	const src = "load(\"@lib//sub:defs.bzl\", local = \"emit\")\nlocal(|)"
	openDoc(s, pathToURI(filepath.Join(root, "vendor/sub/defs.bzl")), "def emit(from_vendor): pass\n")
	openDoc(s, pathToURI(filepath.Join(root, "tools/sub/defs.bzl")), "def emit(from_tools): pass\n")
	checkCallKeywords(t, s, caller, src, "from_vendor=")
	req := keywordRequest(t, s, caller, src)
	createTestFile(t, root, "app/.buckconfig", "[cell_aliases]\nlib = tools\n")
	sendFileEvents(t, s, 2, filepath.Join(root, "app/.buckconfig"))
	result, err := s.Handle(t.Context(), req)
	if e, ok := err.(*ResponseError); !ok || e.Code != CodeContentModified || result != nil {
		t.Errorf("stale mapping result %T, error %v", result, err)
	}
	checkCallKeywords(t, s, caller, src, "from_tools=")
}

func TestCallKeywordSaveAndClose(t *testing.T) {
	s, root := diskWorkspace(t, "def foo(before): pass\n")
	path := filepath.Join(root, "main.bzl")
	const src = "load(\":lib.bzl\", \"foo\")\nfoo(|)"
	req := keywordRequest(t, s, path, src)
	lib := pathToURI(filepath.Join(root, "lib.bzl"))
	const saved = "def foo(after): pass\n"
	openDoc(s, lib, saved)
	createTestFile(t, root, "lib.bzl", saved)
	id := map[string]any{"uri": lib}
	callLSP(t, s, "textDocument/didSave", map[string]any{"textDocument": id, "text": saved})
	callLSP(t, s, "textDocument/didClose", map[string]any{"textDocument": id})
	result, err := s.Handle(t.Context(), req)
	if e, ok := err.(*ResponseError); !ok || e.Code != CodeContentModified || result != nil {
		t.Errorf("request across save and close returned %T, error %v", result, err)
	}
	checkCallKeywords(t, s, path, src, "after=")
}
