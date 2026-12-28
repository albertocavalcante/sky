package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
)

const benchURI = "file:///bench.star"

// benchSource has functions functions of eight lines and, at the end, the calls
// that the requests of benchRequests are about.
func benchSource(functions int) string {
	var b strings.Builder
	b.WriteString("load(\":lib.star\", \"helper\")\n\n")
	for i := range functions {
		fmt.Fprintf(&b, "def fill_%d(a, b = %d):\n    \"\"\"Filler %d.\"\"\"\n    items = [a, b]\n    for item in items:\n        if item:\n            b = b + 1\n    return helper(b)\n\n", i, i, i)
	}
	b.WriteString("def probe(alpha, beta = 2):\n    \"\"\"Adds.\"\"\"\n    return alpha + beta\n\nresult = probe(1, beta = len(\"a\"))\n")
	return b.String()
}

// benchRequests are requests on the last line of benchSource.
func benchRequests(source string) map[string][2]string {
	line := strings.Count(source, "\n") - 1
	at := func(character int) string {
		return fmt.Sprintf(`{"textDocument":{"uri":%q},"position":{"line":%d,"character":%d},"context":{"includeDeclaration":true}}`, benchURI, line, character)
	}
	return map[string][2]string{
		"hover":            {"textDocument/hover", at(11)},
		"hover-builtin":    {"textDocument/hover", at(27)},
		"definition":       {"textDocument/definition", at(11)},
		"references":       {"textDocument/references", at(11)},
		"references-param": {"textDocument/references", at(20)},
		"signature":        {"textDocument/signatureHelp", at(16)},
		"tokens":           {"textDocument/semanticTokens/full", at(0)},
	}
}

func benchServer(tb testing.TB, source string) *Server {
	tb.Helper()
	s := NewServerWithDialectAndLogger(nil, nil, NewDefaultProvider(), log.New(io.Discard, "", 0))
	s.initialized = true
	s.documents[benchURI] = &Document{URI: benchURI, Content: source}
	return s
}

func benchCall(tb testing.TB, s *Server, request [2]string) any {
	tb.Helper()
	req := &Request{Method: request[0], ID: rawID(1), Params: json.RawMessage(request[1])}
	s.PrepareRequest(req)
	result, err := s.Handle(context.Background(), req)
	if err != nil || result == nil || result == (*protocol.Hover)(nil) {
		tb.Fatalf("%s = %v, %v", request[0], result, err)
	}
	return result
}

// BenchmarkRequest measures requests on a file of 8,000 lines: the first one
// for a version of the text, and the ones after it.
func BenchmarkRequest(b *testing.B) {
	source := benchSource(1000)
	for name, request := range benchRequests(source) {
		b.Run(name+"/first", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				benchCall(b, benchServer(b, source), request)
			}
		})
		b.Run(name+"/warm", func(b *testing.B) {
			s := benchServer(b, source)
			benchCall(b, s, request)
			b.ReportAllocs()
			for b.Loop() {
				benchCall(b, s, request)
			}
		})
	}
}

// BenchmarkLoadedSignature measures signature help for a function of a loaded
// file of 8,000 lines.
func BenchmarkLoadedSignature(b *testing.B) {
	root := b.TempDir()
	if err := os.WriteFile(filepath.Join(root, "lib.bzl"), []byte(benchSource(1000)), 0o644); err != nil {
		b.Fatal(err)
	}
	s := NewServerWithDialectAndLogger(nil, nil, NewDefaultProvider(), log.New(io.Discard, "", 0))
	init := fmt.Sprintf(`{"rootUri":%q,"capabilities":{}}`, pathToURI(root))
	if _, err := s.Handle(b.Context(), &Request{Method: "initialize", ID: rawID(1), Params: json.RawMessage(init)}); err != nil {
		b.Fatal(err)
	}
	s.initialized = true
	s.buildWorkspaceIndexSync()
	uri := pathToURI(filepath.Join(root, "main.bzl"))
	s.documents[uri] = &Document{URI: uri, Content: "load(\":lib.bzl\", \"fill_1\")\nfill_1("}
	request := [2]string{"textDocument/signatureHelp", fmt.Sprintf(`{"textDocument":{"uri":%q},"position":{"line":1,"character":7}}`, uri)}
	b.ReportAllocs()
	for b.Loop() {
		benchCall(b, s, request)
	}
}
