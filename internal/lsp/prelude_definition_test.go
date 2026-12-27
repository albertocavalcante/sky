package lsp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
)

const preludeConfig = "[cells]\nroot = .\napp = app\napi = vendor\nother = tools\n[cell_aliases]\nprelude = api\n"
const preludeText = "def welcome():\n    return 1\n"
const preludeUse = "x = welcome()\n"

func preludeProject(t *testing.T) (*Server, string) {
	t.Helper()
	s, root := mappedProject(t)
	writeFiles(t, root, map[string]string{
		".buckconfig":        preludeConfig,
		"app/.buckconfig":    "[cell_aliases]\nprelude = other\n",
		"vendor/prelude.bzl": preludeText + "def _hidden(): pass\n",
		"tools/prelude.bzl":  "\n" + preludeText,
	})
	return s, root
}

func TestPreludeDefinition(t *testing.T) {
	s, root := preludeProject(t)
	src := filepath.Join(root, "vendor/prelude.bzl")
	for _, file := range []string{"case/rule.bzl", "app/use.bzl", "app/BUCK", "vendor/BUCK"} {
		p := targetRequest(t, s, filepath.Join(root, file), preludeUse)
		checkTarget(t, s, p, src, protocol.Position{Character: 4}, protocol.Position{Character: 11})
	}
	p := targetRequest(t, s, filepath.Join(root, "app/use.bzl"), preludeUse)
	openDoc(s, pathToURI(src), "\n"+preludeText)
	checkTarget(t, s, p, src, protocol.Position{Line: 1, Character: 4}, protocol.Position{Line: 1, Character: 11})
	for _, text := range []string{"", "def welcome(", preludeText + preludeText} {
		openDoc(s, pathToURI(src), text)
		checkTarget(t, s, p, "", protocol.Position{}, protocol.Position{})
	}
	createTestFile(t, root, ".buckconfig", strings.Replace(preludeConfig, "prelude = api", "prelude = other", 1))
	checkTarget(t, s, p, filepath.Join(root, "tools/prelude.bzl"), protocol.Position{Line: 1, Character: 4}, protocol.Position{Line: 1, Character: 11})
}

func TestPreludeDefinitionBoundaries(t *testing.T) {
	s, root := preludeProject(t)
	for _, tc := range []struct{ file, text string }{
		{"case/use.star", preludeUse}, {"other/rule.bzl", preludeUse},
		{"vendor/module.bzl", preludeUse}, {"app/use.bzl", "x = _hidden()\n"},
		{"app/use.bzl", "x = m.welcome()\n"}, {"app/use.bzl", "x = f(welcome = 1)\n"},
		{"app/use.bzl", "x = missing()\n"}, {"app/use.bzl", "# x = welcome()\n"},
	} {
		p := targetRequest(t, s, filepath.Join(root, tc.file), tc.text)
		checkTarget(t, s, p, "", protocol.Position{}, protocol.Position{})
	}
	caller := filepath.Join(root, "app/use.bzl")
	p := targetRequest(t, s, caller, preludeText+preludeUse)
	p.Position.Line = 2
	checkTarget(t, s, p, caller, protocol.Position{Character: 4}, protocol.Position{Character: 11})
	explicit := filepath.Join(root, "app/helpers.bzl")
	createTestFile(t, root, "app/helpers.bzl", "def greet(): pass\n")
	p = targetRequest(t, s, caller, "load(\":helpers.bzl\", welcome = \"greet\")\n"+preludeUse)
	p.Position.Line = 1
	checkTarget(t, s, p, explicit, protocol.Position{Character: 4}, protocol.Position{Character: 9})
	p = targetRequest(t, s, caller, preludeUse)
	src := filepath.Join(root, "vendor/prelude.bzl")
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	checkTarget(t, s, p, "", protocol.Position{}, protocol.Position{})
	if err := os.Symlink(explicit, src); err == nil {
		openDoc(s, pathToURI(src), preludeText)
		checkTarget(t, s, p, "", protocol.Position{}, protocol.Position{})
	}
}

func TestPreludeDefinitionPending(t *testing.T) {
	s, root := preludeProject(t)
	p := targetRequest(t, s, filepath.Join(root, "app/use.bzl"), preludeUse)
	params, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	req := &Request{ID: rawID(1), Method: "textDocument/definition", Params: params}
	s.PrepareRequest(req)
	openDoc(s, pathToURI(filepath.Join(root, "vendor/prelude.bzl")), "\n"+preludeText)
	result, err := s.Handle(t.Context(), req)
	if re, ok := err.(*ResponseError); !ok || re.Code != CodeContentModified || result != nil {
		t.Fatalf("stale definition %v, %v", result, err)
	}
}

type implicitProvider struct{ builtins.Provider }

func (implicitProvider) ImplicitSource(dialect, root, from, name string) (string, bool) {
	if dialect == "starlark" && from == filepath.Join(root, "entry.star") && name == "welcome" {
		return filepath.Join(root, "globals.star"), true
	}
	return "", false
}

func TestPreludeDefinitionProvider(t *testing.T) {
	s := NewServerWithDialect(nil, classifier.NewDefaultClassifier(), implicitProvider{NewDefaultProvider()})
	root := t.TempDir()
	s.initialized = true
	s.rootURI = pathToURI(root)
	s.buildWorkspaceIndexSync()
	createTestFile(t, root, "globals.star", preludeText)
	p := targetRequest(t, s, filepath.Join(root, "entry.star"), preludeUse)
	checkTarget(t, s, p, filepath.Join(root, "globals.star"), protocol.Position{Character: 4}, protocol.Position{Character: 11})
}

func TestPreludeDefinitionConfigChange(t *testing.T) {
	s, root := preludeProject(t)
	caller := filepath.Join(root, "app/use.bzl")
	p := targetRequest(t, s, caller, preludeUse)
	params, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	req := &Request{ID: rawID(1), Method: "textDocument/definition", Params: params}
	s.PrepareRequest(req)
	// The root cell named prelude now contains a different definition.
	createTestFile(t, root, ".buckconfig", "[cells]\nroot = .\napp = app\nprelude = tools\n")
	config := pathToURI(filepath.Join(root, ".buckconfig"))
	if _, err := lspCall(t, s, "workspace/didChangeWatchedFiles", map[string]any{"changes": []any{map[string]any{"uri": config, "type": 2}}}); err != nil {
		t.Fatal(err)
	}
	result, err := s.Handle(t.Context(), req)
	if re, ok := err.(*ResponseError); !ok || re.Code != CodeContentModified || result != nil {
		t.Fatalf("stale mapping %v, %v", result, err)
	}
	checkTarget(t, s, p, filepath.Join(root, "tools/prelude.bzl"), protocol.Position{Line: 1, Character: 4}, protocol.Position{Line: 1, Character: 11})
	createTestFile(t, root, ".buckconfig", "[cells]\nroot = .\napp = app\n")
	checkTarget(t, s, p, "", protocol.Position{}, protocol.Position{})
}
