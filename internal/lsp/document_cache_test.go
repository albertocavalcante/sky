package lsp

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/bazel-contrib/buildtools/v10/build"
)

// getDocumentSnapshotSignature extracts a function signature from a snapshot.
// A later binding of the same name hides the def, as in Starlark.
func (s *Server) getDocumentSnapshotSignature(doc *Document, name string, cursorLine int) *builtins.Signature {
	call := &callContext{FunctionName: name, NameOffset: -1, Offset: -1}
	if _, def := s.callScope(doc, call, cursorLine).lookup(name, -1); def != nil {
		return defSignature(def)
	}
	return nil
}

func TestDocumentHandlersReuseCachedTree(t *testing.T) {
	s := NewServer(nil)
	uri := "file:///x.star"
	openDoc(s, uri, "def f():\n    return 1\n")
	params := json.RawMessage(`{"textDocument":{"uri":"file:///x.star"}}`)
	if _, err := s.handleDocumentSymbol(context.Background(), params); err != nil {
		t.Fatal(err)
	}
	doc := s.documents[uri]
	first, err := doc.parse(uriToPath(uri), filekind.KindStarlark)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.handleFoldingRange(context.Background(), params); err != nil {
		t.Fatal(err)
	}
	second, err := doc.parse(uriToPath(uri), filekind.KindStarlark)
	if err != nil || first != second || len(doc.parsed.values) != 1 {
		t.Fatalf("handlers did not reuse parse: %v", err)
	}
}

func TestDocumentCacheConcurrentReuseAndKinds(t *testing.T) {
	doc := &Document{URI: "file:///x.bzl", Content: "value = '😀'\n"}
	const workers = 32
	trees := make([]*build.File, workers)
	lines := make([]*lineIndex, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			trees[i], err = doc.parse("/x.bzl", filekind.KindBzl)
			if err != nil {
				t.Error(err)
			}
			lines[i] = doc.lineIndex()
			if got := lines[i].utf16Col(0, 10); got != 11 {
				t.Errorf("utf16=%d", got)
			}
		}()
	}
	wg.Wait()
	for i := range workers {
		if trees[i] != trees[0] || lines[i] != lines[0] {
			t.Fatal("cache was not reused")
		}
	}
	other, err := doc.parse("/x.bzl", filekind.KindStarlark)
	if err != nil || other == trees[0] {
		t.Fatalf("parse kind was not isolated: %v", err)
	}
	named, err := doc.parse("different.star", filekind.KindBzl)
	if err != nil || named == trees[0] {
		t.Fatalf("parse path was not isolated: %v", err)
	}
}

func TestDocumentCacheInvalidatedByChange(t *testing.T) {
	s := NewServer(nil)
	uri := "file:///x.star"
	openDoc(s, uri, "x = 1\n")
	old := s.documents[uri]
	oldTree, err := old.parse("/x.star", filekind.KindStarlark)
	if err != nil {
		t.Fatal(err)
	}
	oldLines := old.lineIndex()
	sendDidChange(t, s, uri, 2, `[{"text":"y = 2\n"}]`)
	current := s.documents[uri]
	newTree, err := current.parse("/x.star", filekind.KindStarlark)
	if err != nil || current == old || newTree == oldTree || current.lineIndex() == oldLines {
		t.Fatalf("cache crossed versions: %v", err)
	}
	if old.Content != "x = 1\n" || current.Content != "y = 2\n" {
		t.Fatal("snapshot content changed")
	}
}

func TestDocumentCacheReadersKeepOldSnapshotAcrossChange(t *testing.T) {
	s := NewServer(nil)
	uri := "file:///x.star"
	openDoc(s, uri, "old = '😀'\n")
	old := s.documents[uri]
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			file, err := old.parse("/x.star", filekind.KindStarlark)
			if err != nil || file == nil || old.Content != "old = '😀'\n" {
				t.Errorf("old snapshot changed: %v", err)
				return
			}
			_ = old.lineIndex().utf16Col(0, 8)
		}()
	}
	defer wg.Wait()
	close(start)
	sendDidChange(t, s, uri, 2, `[{"text":"new = 2\n"}]`)
	current := s.documents[uri]
	if current == old || current.Content != "new = 2\n" {
		t.Fatal("didChange did not publish a new snapshot")
	}
	if _, err := current.parse("/x.star", filekind.KindStarlark); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
}

func TestDocumentCacheRetainsParseErrorsPerKind(t *testing.T) {
	doc := &Document{Content: "def broken(\n"}
	a, err1 := doc.parse("/x.star", filekind.KindStarlark)
	b, err2 := doc.parse("/x.star", filekind.KindStarlark)
	if a != b || err1 == nil || err2 == nil || err1.Error() != err2.Error() || len(doc.parsed.values) != 1 {
		t.Fatalf("parse errors not reused: %v %v", err1, err2)
	}
}

func TestCachedIncompleteDocumentKeepsFallbacks(t *testing.T) {
	doc := &Document{URI: "file:///x.star", Content: "def f(a):\n    return a\nf(\n# 😀 comment\n"}
	s := NewServer(nil)
	for range 2 {
		tokens := s.tokenizeSnapshot(doc, false)
		foundComment := false
		for _, tok := range tokens {
			if tok.Type == TokenComment {
				foundComment = true
			}
		}
		if !foundComment {
			t.Fatalf("missing fallback comment: %+v", tokens)
		}
		if sig := s.getDocumentSnapshotSignature(doc, "f", 2); sig == nil || sig.Name != "f" {
			t.Fatalf("missing recovered signature: %+v", sig)
		}
	}
}

// Handlers share one cached tree, so none of them may write to it, not even
// the value a node already holds. Meaningful under -race.
func TestConcurrentHandlersOnlyReadCachedTree(t *testing.T) {
	const uri = "file:///race.star"
	const source = "load(\":m.bzl\", \"foo\", bar = \"baz\")\n\ndef f(x = [1]):\n    y = x\n    return foo(y, bar)\n\nfoo()\n"
	at := map[string]any{"line": 6, "character": 1}
	requests := map[string]map[string]any{
		"textDocument/documentSymbol":      {},
		"textDocument/foldingRange":        {},
		"textDocument/documentLink":        {},
		"textDocument/semanticTokens/full": {},
		"textDocument/inlayHint":           {"range": map[string]any{"start": at, "end": at}},
		"textDocument/hover":               {"position": at},
		"textDocument/definition":          {"position": at},
		"textDocument/completion":          {"position": at},
		"textDocument/signatureHelp":       {"position": map[string]any{"line": 6, "character": 4}},
		"textDocument/references":          {"position": at, "context": map[string]any{"includeDeclaration": true}},
		"textDocument/prepareRename":       {"position": at},
		"textDocument/rename":              {"position": map[string]any{"line": 3, "character": 4}, "newName": "renamed"},
	}
	for range 10 {
		s := tabTestServer(t, uri, source)
		s.initialized = true
		var wg sync.WaitGroup
		for method, params := range requests {
			body := map[string]any{"textDocument": map[string]any{"uri": uri}}
			for key, value := range params {
				body[key] = value
			}
			wg.Go(func() {
				if _, err := lspCall(t, s, method, body); err != nil {
					t.Errorf("%s: %v", method, err)
				}
			})
		}
		wg.Wait()
	}
}
