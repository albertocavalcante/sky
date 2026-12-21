package lsp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
)

// coreBuiltinFiles are the file kinds the bundled server supports. Each must
// see the core Starlark builtins, whatever its host documents.
var coreBuiltinFiles = []string{
	"q.bzl", "BUILD", "BUILD.bazel", "MODULE.bazel", "WORKSPACE", "q.star", "q.scl",
}

func completionLabels(t *testing.T, s *Server, uri string, line, char uint32) []string {
	t.Helper()
	params, _ := json.Marshal(protocol.CompletionParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
		Position:     protocol.Position{Line: line, Character: char},
	}})
	result, err := s.handleCompletion(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}
	var labels []string
	for _, item := range result.(*protocol.CompletionList).Items {
		labels = append(labels, item.Label)
	}
	return labels
}

func TestCoreBuiltinsInEveryFileKind(t *testing.T) {
	for _, name := range coreBuiltinFiles {
		t.Run(name, func(t *testing.T) {
			s := newBundledServer()
			uri := "file:///ws/" + name

			openDoc(s, uri, "le")
			count := 0
			for _, label := range completionLabels(t, s, uri, 0, 2) {
				if label == "len" {
					count++
				}
			}
			if count != 1 {
				t.Errorf("completion offered len %d times, want once", count)
			}

			openDoc(s, uri, "len(")
			params, _ := json.Marshal(protocol.SignatureHelpParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
				Position:     protocol.Position{Character: 4},
			}})
			result, err := s.handleSignatureHelp(context.Background(), params)
			if err != nil {
				t.Fatal(err)
			}
			help, _ := result.(*protocol.SignatureHelp)
			if help == nil || len(help.Signatures) == 0 || !strings.HasPrefix(help.Signatures[0].Label, "len(") {
				t.Errorf("signature help for len = %+v", result)
			}

			openDoc(s, uri, "sorted([])")
			params, _ = json.Marshal(protocol.HoverParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
				Position:     protocol.Position{Character: 2},
			}})
			result, err = s.handleHover(context.Background(), params)
			if err != nil {
				t.Fatal(err)
			}
			hover, _ := result.(*protocol.Hover)
			if hover == nil {
				t.Fatal("no hover for sorted")
			}
			if text, _ := json.Marshal(hover.Contents); !strings.Contains(string(text), "sorted") {
				t.Errorf("hover = %s", text)
			}
		})
	}
}

func TestBazelGlobalsComplete(t *testing.T) {
	for _, tc := range []struct{ file, prefix, want string }{
		{"q.bzl", "sel", "select"},
		{"q.bzl", "dep", "depset"},
		{"q.bzl", "ru", "rule"},
		{"BUILD", "sel", "select"},
		{"WORKSPACE", "sel", "select"},
		{"MODULE.bazel", "bazel_d", "bazel_dep"},
	} {
		t.Run(tc.file+"/"+tc.want, func(t *testing.T) {
			s := newBundledServer()
			uri := "file:///ws/" + tc.file
			openDoc(s, uri, tc.prefix)
			found := 0
			for _, label := range completionLabels(t, s, uri, 0, uint32(len(tc.prefix))) {
				if label == tc.want {
					found++
				}
			}
			if found != 1 {
				t.Errorf("%s offered %d times, want once", tc.want, found)
			}
		})
	}
}

// Plain Starlark must not learn Bazel names.
func TestBazelGlobalsStayOutOfPlainStarlark(t *testing.T) {
	s := newBundledServer()
	openDoc(s, "file:///ws/q.star", "dep")
	for _, label := range completionLabels(t, s, "file:///ws/q.star", 0, 3) {
		if label == "depset" {
			t.Error("plain Starlark completes depset")
		}
	}
}

// Bazel does not predeclare bytes, chr or ord. Plain Starlark keeps them.
// https://bazel.build/rules/lib/globals/all
func TestStarlarkOnlyCoreBuiltinsStayOutOfBazelFiles(t *testing.T) {
	for _, name := range coreBuiltinFiles {
		bazel := name != "q.star"
		for _, fn := range []string{"bytes", "chr", "ord"} {
			t.Run(name+"/"+fn, func(t *testing.T) {
				s := newBundledServer()
				uri := "file:///ws/" + name

				openDoc(s, uri, fn[:2])
				offered := false
				for _, label := range completionLabels(t, s, uri, 0, 2) {
					offered = offered || label == fn
				}

				openDoc(s, uri, fn+"(")
				params, _ := json.Marshal(protocol.SignatureHelpParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
					TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
					Position:     protocol.Position{Character: uint32(len(fn) + 1)},
				}})
				result, err := s.handleSignatureHelp(context.Background(), params)
				if err != nil {
					t.Fatal(err)
				}
				help, _ := result.(*protocol.SignatureHelp)
				signed := help != nil && len(help.Signatures) > 0

				openDoc(s, uri, fn+"(1)")
				params, _ = json.Marshal(protocol.HoverParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
					TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
					Position:     protocol.Position{Character: 1},
				}})
				result, err = s.handleHover(context.Background(), params)
				if err != nil {
					t.Fatal(err)
				}
				hover, _ := result.(*protocol.Hover)

				if bazel && (offered || signed || hover != nil) {
					t.Errorf("%s offers %s: completion %v, signature %v, hover %v", name, fn, offered, signed, hover != nil)
				}
				if !bazel && (!offered || !signed || hover == nil) {
					t.Errorf("%s lost %s: completion %v, signature %v, hover %v", name, fn, offered, signed, hover != nil)
				}
			})
		}
	}
}
