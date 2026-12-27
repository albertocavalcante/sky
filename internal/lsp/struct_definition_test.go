package lsp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
)

func fieldUse(t *testing.T, s *Server, path, src string) protocol.DefinitionParams {
	t.Helper()
	before, after, ok := strings.Cut(src, "|")
	if !ok {
		t.Fatal("missing cursor")
	}
	p := targetRequest(t, s, path, before+after)
	p.Position.Line, p.Position.Character = offsetToPosition(before+after, len(before))
	return p
}

func TestStructFieldDefinition(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	createTestFile(t, root, "MODULE.bazel", "")
	path := filepath.Join(root, "defs.bzl")
	const src = "s = struct(flavor = 42)\ny = s.fla|vor\n"
	p := fieldUse(t, s, path, src)
	checkTarget(t, s, p, path, protocol.Position{Character: 11}, protocol.Position{Character: 17})
	p.Position.Character = 4
	checkTarget(t, s, p, path, protocol.Position{}, protocol.Position{Character: 1})
}

func TestStructFieldDefinitionIdentity(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	createTestFile(t, root, ".buckconfig", "")
	path := filepath.Join(root, "defs.bzl")
	const defs = "flavor = 0\na = struct(flavor = 1)\ns = struct(flavor = f(flavor = 2))\n"
	for _, tc := range []struct {
		src       string
		line, col uint32
	}{
		{defs + "x = a.|flavor", 1, 11},
		{defs + "x = s.flavor|", 2, 11},
		{defs + "def f():\n    s = struct(flavor = 3)\n    return s.fl|avor", 4, 15},
		{"\ufeffs = struct(note = \"🍵\", flavor = 1)\r\nx = [\"🍵\", s.fla|vor]\r\n", 0, 25},
	} {
		p := fieldUse(t, s, path, tc.src)
		checkTarget(t, s, p, path, protocol.Position{Line: tc.line, Character: tc.col}, protocol.Position{Line: tc.line, Character: tc.col + 6})
	}
	for _, src := range []string{
		defs + "x = s.le|mon",
		defs + "def f(s):\n    return s.fl|avor",
		defs + "s = other\nx = s.fl|avor",
		defs + "alias = s\nx = alias.fl|avor",
		defs + "x = obj.s.fl|avor",
		defs + "x = make().fl|avor",
		defs + "x = \"s.fl|avor\"",
		defs + "# s.fl|avor",
		defs + "x = struct(fl|avor = 1)",
		"struct = make\n" + defs + "x = s.fl|avor",
		"s = struct(flavor = 1, **kw)\nx = s.fl|avor",
	} {
		t.Run(src, func(t *testing.T) {
			p := fieldUse(t, s, path, src)
			checkTarget(t, s, p, "", protocol.Position{}, protocol.Position{})
		})
	}
}

func TestStructFieldDefinitionProvider(t *testing.T) {
	s := NewServerWithProvider(nil, fieldProvider{&mockProvider{dialects: []string{"starlark"}}})
	path := filepath.Join(t.TempDir(), "example.star")
	p := fieldUse(t, s, path, "s = record(custom = 1)\nx = s.cu|stom")
	checkTarget(t, s, p, path, protocol.Position{Character: 11}, protocol.Position{Character: 17})
	p = fieldUse(t, s, path, "s = struct(custom = 1)\nx = s.cu|stom")
	checkTarget(t, s, p, "", protocol.Position{}, protocol.Position{})
}

func TestStructFieldDefinitionEdits(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	createTestFile(t, root, "MODULE.bazel", "")
	path := filepath.Join(root, "defs.bzl")
	p := fieldUse(t, s, path, "s = struct(flavor = 1)\ny = s.fl|avor")
	params, err := json.Marshal(p)
	must(t, err)
	req := &Request{ID: rawID(1), Method: "textDocument/definition", Params: params}
	s.PrepareRequest(req)
	sendDidChange(t, s, p.TextDocument.Uri, 2, `[{"text":"s = struct(taste = 1)\ny = s.flavor"}]`)
	result, err := s.Handle(t.Context(), req)
	if e, ok := err.(*ResponseError); !ok || e.Code != CodeContentModified || result != nil {
		t.Errorf("stale navigation got %v, %v", result, err)
	}
	checkTarget(t, s, p, "", protocol.Position{}, protocol.Position{})
	sendDidChange(t, s, p.TextDocument.Uri, 3, `[{"text":"s = struct(taste = 1)\ny = s.taste"}]`)
	checkTarget(t, s, p, path, protocol.Position{Character: 11}, protocol.Position{Character: 16})
	sendDidChange(t, s, p.TextDocument.Uri, 4, `[{"text":"s = struct(flavor = 1)\ny = s.flavor"}]`)
	checkTarget(t, s, p, path, protocol.Position{Character: 11}, protocol.Position{Character: 17})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req = &Request{ID: rawID(2), Method: "textDocument/definition", Params: params}
	s.PrepareRequest(req)
	result, err = s.Handle(ctx, req)
	if e, ok := err.(*ResponseError); !ok || e.Code != CodeRequestCancelled || result != nil {
		t.Errorf("cancelled navigation got %v, %v", result, err)
	}
}
