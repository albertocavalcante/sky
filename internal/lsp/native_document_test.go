package lsp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/dialects"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

const nativeLen = "starlark:/native/len.bzl"

func nativeSession(t *testing.T, option any) (*Server, string) {
	t.Helper()
	t.Setenv("SKY_CONFIG", "")
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		".buckroot":           "",
		".buckconfig":         "[cells]\nroot = .\nprelude = prelude\n",
		"prelude/prelude.bzl": "def helper(): pass\n",
		"other/MODULE.bazel":  "",
	})
	s, err := NewProjectServer(nil, dialects.NewProvider(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.handleShutdown(t.Context()) })
	res, err := lspCall(t, s, "initialize", map[string]any{
		"rootUri": pathToURI(root), "capabilities": map[string]any{},
		"initializationOptions": map[string]any{"starlarkFileContents": option},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(asJSON(t, res), `"starlarkFileContents":true`) != (option == true) {
		t.Errorf("unexpected negotiation: %s", asJSON(t, res))
	}
	if _, err := lspCall(t, s, "initialized", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	return s, root
}

func nativeJump(t *testing.T, s *Server, path, text string, line, col uint32) string {
	t.Helper()
	p := targetRequest(t, s, path, text)
	p.Position = protocol.Position{Line: line, Character: col}
	result, err := lspCall(t, s, "textDocument/definition", p)
	if err != nil {
		t.Fatal(err)
	}
	if result == nil {
		return ""
	}
	locations, ok := result.([]protocol.Location)
	if !ok || len(locations) != 1 {
		t.Fatalf("unexpected destination: %+v", result)
	}
	if strings.HasPrefix(locations[0].Uri, "starlark:") && locations[0].Range != (protocol.Range{}) {
		t.Errorf("expected document start: %+v", result)
	}
	return locations[0].Uri
}

func TestNativeDocument(t *testing.T) {
	s, root := nativeSession(t, true)
	for _, name := range []string{"len", "range", "sorted"} {
		path := filepath.Join(root, "defs.bzl")
		uri := nativeJump(t, s, path, "x = "+name+"([])\n", 0, 5)
		if uri != "starlark:/native/"+name+".bzl" {
			t.Errorf("%s: got %q", name, uri)
			continue
		}
		result, err := lspCall(t, s, "starlark/fileContents", map[string]any{"uri": uri})
		if err != nil {
			t.Fatal(err)
		}
		var response struct{ Contents string }
		if err := json.Unmarshal([]byte(asJSON(t, result)), &response); err != nil {
			t.Fatal(err)
		}
		body := response.Contents
		sig := s.getBuiltinSignature(name, pathToURI(path))
		if sig == nil || !strings.Contains(body, "Buck2") || !strings.Contains(body, "Sky") || !strings.HasPrefix(body, "# "+signatureText(*sig)+"\n") || !strings.Contains(body, sig.Doc) {
			t.Errorf("unexpected content: %s", body)
		}
	}
	for _, path := range []string{"other/defs.bzl", "plain.star"} {
		if got := nativeJump(t, s, filepath.Join(root, path), "x = len([])\n", 0, 5); got != "" {
			t.Errorf("%s leaked: %s", path, got)
		}
	}
}

func TestNativeDocumentNegotiation(t *testing.T) {
	for _, option := range []any{false, nil, "true", 1} {
		s, root := nativeSession(t, option)
		if got := nativeJump(t, s, filepath.Join(root, "BUCK"), "x = len([])\n", 0, 5); got != "" {
			t.Errorf("%v: %s", option, got)
		}
		if _, err := lspCall(t, s, "starlark/fileContents", map[string]string{"uri": nativeLen}); !errors.Is(err, ErrMethodNotFound) {
			t.Errorf("unexpected error: %v", err)
		}
	}
}

func TestNativeDocumentInput(t *testing.T) {
	s, _ := nativeSession(t, true)
	for _, uri := range []any{"file:///tmp/source", "starlark://other/native/len.bzl", "starlark:/native/%6cen.bzl", nativeLen + "?arg", nativeLen + "#foo", "starlark:/native/../len.bzl", "", true, nil} {
		_, err := lspCall(t, s, "starlark/fileContents", map[string]any{"uri": uri})
		if re, ok := err.(*ResponseError); !ok || re.Code != CodeInvalidParams {
			t.Errorf("%v: %v", uri, err)
		}
	}
	res, err := lspCall(t, s, "starlark/fileContents", map[string]string{"uri": "starlark:/native/missing.bzl"})
	if err != nil || asJSON(t, res) != `{"contents":null}` {
		t.Errorf("unknown: %v %v", res, err)
	}
}

func TestNativeDocumentShadow(t *testing.T) {
	s, root := nativeSession(t, true)
	path := filepath.Join(root, "use.bzl")
	const use = "x = len([])\n"
	if got := nativeJump(t, s, path, "def len(xs): pass\n"+use, 1, 5); got != pathToURI(path) {
		t.Errorf("local: %s", got)
	}
	if got := nativeJump(t, s, path, "load(\":missing.bzl\", \"len\")\n"+use, 1, 5); got == nativeLen {
		t.Fatal("overrode explicit load")
	}
	prelude := filepath.Join(root, "prelude/prelude.bzl")
	if err := os.Remove(prelude); err != nil {
		t.Fatal(err)
	}
	if got := nativeJump(t, s, path, use, 0, 5); got != "" {
		t.Errorf("unreadable prelude: %q", got)
	}
	for _, text := range []string{
		"def len(xs): pass\n",
		"def len(",
		"len = 1\nlen = 2\n",
		"load(\":missing.bzl\", \"len\")\n",
		"def _custom(xs): return 7\nload_symbols({\"len\": _custom})\n",
		"_export = load_symbols\n_export(exports)\n",
	} {
		openDoc(s, pathToURI(prelude), text)
		got := nativeJump(t, s, path, use, 0, 5)
		if strings.Contains(text, "pass") && got != pathToURI(prelude) || got == nativeLen {
			t.Errorf("prelude %q: %q", text, got)
		}
	}
}

func TestNativeDocumentReopen(t *testing.T) {
	var first string
	for range 2 {
		s, _ := nativeSession(t, true)
		result, err := lspCall(t, s, "starlark/fileContents", map[string]string{"uri": nativeLen})
		if err != nil {
			t.Fatal(err)
		}
		body := asJSON(t, result)
		if !strings.Contains(body, "len(") || first != "" && first != body {
			t.Errorf("unexpected content on reopen: %s", body)
		}
		first = body
	}
}

func TestNativeDocumentCells(t *testing.T) {
	s, root := nativeSession(t, true)
	for _, tc := range []struct{ config, want string }{
		{"[cells]\nroot = .\n", nativeLen},
		{"[cells]\nroot = .\n[cell_aliases]\nprelude = absent\n", ""},
		{"[cells]\nroot = .\nprelude = prelude\n[external_cells]\nprelude = bundled\n", ""},
	} {
		createTestFile(t, root, ".buckconfig", tc.config)
		if got := nativeJump(t, s, filepath.Join(root, "BUCK"), "x = len([])\n", 0, 5); got != tc.want {
			t.Errorf("config %q: got %q, want %q", tc.config, got, tc.want)
		}
	}
}

type syntheticNative struct{ builtins.Provider }

func (syntheticNative) NativeCatalog() (string, []builtins.Signature) {
	return "test catalog", []builtins.Signature{
		{Name: "synthetic", Doc: "Test function."},
		{Name: "../outside", Doc: "Invalid name."},
		{Name: "empty"},
	}
}

func (syntheticNative) DynamicExporter() string                                      { return "" }
func (syntheticNative) UsesNativeCatalog(string, filekind.Kind) bool                 { return true }
func (syntheticNative) ImplicitSource(string, string, string, string) (string, bool) { return "", true }

func TestNativeDocumentProvider(t *testing.T) {
	provider := syntheticNative{NewDefaultProvider()}
	s := NewServerWithDialect(nil, classifier.NewDefaultClassifier(), provider)
	root := t.TempDir()
	s.initialized = true
	s.rootURI = pathToURI(root)
	s.nativeDocuments = nativeDocuments(provider)
	s.buildWorkspaceIndexSync()
	if len(s.nativeDocuments) != 1 {
		t.Fatalf("unexpected catalog: %v", s.nativeDocuments)
	}
	if got := nativeJump(t, s, filepath.Join(root, "entry.star"), "x = synthetic()\n", 0, 5); got != "starlark:/native/synthetic.bzl" {
		t.Errorf("synthetic provider: %s", got)
	}
}
