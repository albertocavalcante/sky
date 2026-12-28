package lsp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func outline(t *testing.T, s *Server, path string) []protocol.DocumentSymbol {
	t.Helper()
	got, err := lspCall(t, s, "textDocument/documentSymbol", protocol.DocumentSymbolParams{TextDocument: protocol.TextDocumentIdentifier{Uri: pathToURI(path)}})
	if err != nil {
		t.Fatal(err)
	}
	return got.([]protocol.DocumentSymbol)
}

func TestTargetOutline(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"MODULE.bazel": ""})
	path := filepath.Join(root, "BUILD.bazel")
	openDoc(s, pathToURI(path), "filegroup(name = \"my_assets\")\n")
	got := outline(t, s, path)
	if len(got) != 1 || got[0].Name != "my_assets" {
		t.Fatalf("got %+v, want my_assets", got)
	}
}

func TestTargetOutlineHosts(t *testing.T) {
	s, root := mappedProject(t)
	writeFiles(t, root, map[string]string{"app/.buckconfig": "[buildfile]\nname = TARGETS,BUILD.custom,targets.bzl,targets.star\nextra_for_test = BUCK.v2\n"})
	const src = "filegroup(name='common')\ncc_library(name='bazel')\nexport_file(name='buck')\n"
	for _, tc := range []struct {
		file string
		want []string
	}{
		{"other/BUILD", []string{"common", "bazel"}},
		{"other/BUILD.bazel", []string{"common", "bazel"}},
		{"case/BUCK", []string{"common", "buck"}},
		{"app/TARGETS", []string{"common", "buck"}},
		{"app/BUCK.v2", []string{"common", "buck"}},
		{"app/BUILD.custom", []string{"common", "buck"}},
		{"app/BUCK", nil}, {"case/BUILD", nil}, {"case/TARGETS", nil}, {"case/PACKAGE", nil}, {"case/BUCK_TREE", nil},
		{"app/targets.bzl", nil}, {"app/targets.star", nil},
		{"case/lib.bzl", nil}, {"other/lib.bzl", nil}, {"other/WORKSPACE", nil}, {"other/MODULE.bazel", nil}, {"other/BUILD.custom", nil}, {"plain.star", nil},
	} {
		t.Run(tc.file, func(t *testing.T) {
			path := filepath.Join(root, tc.file)
			openDoc(s, pathToURI(path), src)
			checkOutlineNames(t, s, path, tc.want...)
		})
	}
	writeFiles(t, root, map[string]string{"app/.buckconfig.local": "[buildfile]\nname = BUCK\n"})
	checkOutlineNames(t, s, filepath.Join(root, "app/TARGETS"))
}

func checkOutlineNames(t *testing.T, s *Server, path string, want ...string) {
	t.Helper()
	var names []string
	for _, sym := range outline(t, s, path) {
		names = append(names, sym.Name)
	}
	if !slices.Equal(names, want) {
		t.Errorf("got %q, want %q", names, want)
	}
}

func TestTargetOutlineBindings(t *testing.T) {
	s, root := mappedProject(t)
	const source = "filegroup(name='early')\nfilegroup = helper\nfilegroup(name='late')\n"
	path := filepath.Join(root, "other/BUILD")
	openDoc(s, pathToURI(path), source)
	checkOutlineNames(t, s, path, "early", "filegroup")
	path = filepath.Join(root, "case/BUCK")
	openDoc(s, pathToURI(path), source)
	checkOutlineNames(t, s, path, "filegroup")
	openDoc(s, pathToURI(path), "filegroup(name='assets', srcs=[f'{prefix}.txt'])\nfilegroup(name=f'{prefix}')\n")
	checkOutlineNames(t, s, path, "assets")
}

func TestTargetOutlineEvidence(t *testing.T) {
	s, _ := projectServer(t)
	path := filepath.Join(t.TempDir(), "BUILD.bazel")
	for _, src := range []string{
		"other(name='x')", "native.filegroup(name='x')", "other(filegroup(name='x'))", "filegroup()", "filegroup(name='')", "filegroup(name='  ')",
		"filegroup(name += 'x')", "filegroup(name=variable)", "filegroup(name='x' + suffix)", "filegroup(name='a', name='b')", "filegroup(name='a', **kwargs)", "filegroup(name='a'",
		"load(':defs.bzl','filegroup')\nfilegroup(name='x')", "load(':defs.bzl', filegroup='helper')\nfilegroup(name='x')",
	} {
		t.Run(src, func(t *testing.T) { openDoc(s, pathToURI(path), src+"\n"); checkOutlineNames(t, s, path) })
	}
	openDoc(s, pathToURI(path), "filegroup, y = helpers\nfilegroup(name='x')\n")
	checkOutlineNames(t, s, path, "filegroup", "y")
	openDoc(s, pathToURI(path), "def filegroup(name): pass\nfilegroup(name='x')\n")
	checkOutlineNames(t, s, path, "filegroup")
}

func TestTargetOutlinePositions(t *testing.T) {
	s, _ := projectServer(t)
	path := filepath.Join(t.TempDir(), "BUILD.bazel")
	const src = "\ufefffilegroup(name='one')\r\nX = 1\r\ndef f(filegroup):\r\n    filegroup(name='nested')\r\nfilegroup(\r\n    tags=['🍵'], name='one', # label\r\n)\r\n"
	openDoc(s, pathToURI(path), src)
	checkOutlineNames(t, s, path, "one", "X", "f", "one")
	got := outline(t, s, path)
	span := func(a, b, c, d uint32) protocol.Range {
		return protocol.Range{Start: protocol.Position{Line: a, Character: b}, End: protocol.Position{Line: c, Character: d}}
	}
	if got[0].Kind != protocol.SymbolKindObject || got[0].Detail != "filegroup" || got[0].Range != span(0, 1, 0, 22) || got[0].SelectionRange != span(0, 16, 0, 21) || got[2].Detail != "def f(filegroup)" || got[3].Range != span(4, 0, 6, 1) || got[3].SelectionRange != span(5, 22, 5, 27) {
		t.Errorf("unexpected symbols %+v", got)
	}
}

type outlineProvider struct{ builtins.Provider }

func (outlineProvider) TargetRules(string, filekind.Kind, string, string) (builtins.Environment, string) {
	return builtins.Environment{Names: []string{"make"}}, "id"
}

func TestTargetOutlineProvider(t *testing.T) {
	path := filepath.Join(t.TempDir(), "demo.star")
	for _, tc := range []struct {
		p    builtins.Provider
		want []string
	}{
		{fakeTargetProvider{NewDefaultProvider()}, nil},
		{outlineProvider{NewDefaultProvider()}, []string{"custom"}},
	} {
		s := NewServerWithDialect(nil, classifier.NewDefaultClassifier(), tc.p)
		openDoc(s, pathToURI(path), "make(id='custom')\nmake(name='other')\nfilegroup(name='x')\n")
		checkOutlineNames(t, s, path, tc.want...)
	}
}

func TestTargetOutlineSnapshot(t *testing.T) {
	s, root := mappedProject(t)
	path := filepath.Join(root, "case/BUCK")
	uri := pathToURI(path)
	openDoc(s, uri, "filegroup(name='old')\n")
	checkOutlineNames(t, s, path, "old")
	raw, _ := json.Marshal(protocol.DocumentSymbolParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}})
	pending := func() *Request {
		req := &Request{Method: "textDocument/documentSymbol", ID: rawID(7), Params: raw}
		s.PrepareRequest(req)
		return req
	}
	stale := func(req *Request) {
		t.Helper()
		result, err := s.Handle(t.Context(), req)
		if e, ok := err.(*ResponseError); !ok || e.Code != CodeContentModified || result != nil {
			t.Fatalf("stale result %v, %v", result, err)
		}
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(errClientCancelled)
	if got, err := s.Handle(ctx, pending()); got != nil || err == nil {
		t.Errorf("cancelled request got %v, %v", got, err)
	} else if e, ok := err.(*ResponseError); !ok || e.Code != CodeRequestCancelled {
		t.Errorf("cancelled request got %v", err)
	}
	req := pending()
	sendDidChange(t, s, uri, 2, `[{"text":"filegroup(name='new')\n"}]`)
	stale(req)
	checkOutlineNames(t, s, path, "new")
	req = pending()
	cfg := filepath.Join(root, ".buckconfig")
	writeFiles(t, root, map[string]string{".buckconfig": "[cells]\nroot = .\n[buildfile]\nname = TARGETS\n"})
	if _, err := lspCall(t, s, "workspace/didChangeWatchedFiles", map[string]any{"changes": []any{map[string]any{"uri": pathToURI(cfg), "type": 2}}}); err != nil {
		t.Fatal(err)
	}
	stale(req)
	checkOutlineNames(t, s, path)
	req = pending()
	if _, err := lspCall(t, s, "textDocument/didClose", protocol.DidCloseTextDocumentParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}}); err != nil {
		t.Fatal(err)
	}
	stale(req)
	checkOutlineNames(t, s, path)
}
