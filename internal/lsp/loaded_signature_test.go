package lsp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
)

func loadedCallRequest(t *testing.T, s *Server, path, text string) *Request {
	t.Helper()
	before, after, ok := strings.Cut(text, "|")
	if !ok {
		t.Fatal("missing cursor")
	}
	uri := pathToURI(path)
	openDoc(s, uri, before+after)
	line, col := offsetToPosition(before+after, len(before))
	params, err := json.Marshal(protocol.SignatureHelpParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
		Position:     protocol.Position{Line: line, Character: col},
	}})
	must(t, err)
	req := &Request{Method: "textDocument/signatureHelp", ID: rawID(1), Params: params}
	s.PrepareRequest(req)
	return req
}

func checkLoadedCall(t *testing.T, s *Server, path, text, label string, active uint32) {
	t.Helper()
	result, err := s.Handle(t.Context(), loadedCallRequest(t, s, path, text))
	must(t, err)
	if label == "" {
		if result != nil {
			t.Errorf("unexpected signature for %q: %+v", text, result)
		}
		return
	}
	help, ok := result.(*protocol.SignatureHelp)
	if !ok || len(help.Signatures) != 1 || help.Signatures[0].Label != label ||
		help.ActiveParameter == nil || *help.ActiveParameter != active {
		t.Errorf("signature for %q = %+v, want %q with active parameter %d", text, result, label, active)
	}
}

func TestLoadedCallSignature(t *testing.T) {
	const saved = "def blend(flavor, strength = 1):\n    pass\n"
	const direct = "load(\":defs.bzl\", \"blend\")\nblend(\"tea\", |)\n"
	const alias = "load(\":defs.bzl\", mix = \"blend\")\nmix(strength = |"
	root := t.TempDir()
	createTestFile(t, root, "defs.bzl", "\ufeff"+saved)
	path := filepath.Join(root, "main.bzl")
	lib := pathToURI(filepath.Join(root, "defs.bzl"))
	s := openFolders(t, pathToURI(root))
	checkLoadedCall(t, s, path, direct, "blend(flavor, strength=1)", 1)
	checkLoadedCall(t, s, path, alias, "mix(flavor, strength=1)", 1)

	openDoc(s, lib, "\n\ndef blend(color):\n    pass\n")
	checkLoadedCall(t, s, path, strings.Replace(direct, "\"tea\", ", "", 1), "blend(color)", 0)
	checkLoadedCall(t, s, path, strings.Replace(alias, "strength", "color", 1), "mix(color)", 0)
	openDoc(s, lib, "def blend(")
	checkLoadedCall(t, s, path, direct, "", 0)
	openDoc(s, lib, "x = 1\n")
	checkLoadedCall(t, s, path, direct, "", 0)
	callLSP(t, s, "textDocument/didClose", map[string]any{"textDocument": map[string]any{"uri": lib}})
	checkLoadedCall(t, s, path, direct, "blend(flavor, strength=1)", 1)
}

func TestLoadedSymbolHover(t *testing.T) {
	root := t.TempDir()
	createTestFile(t, root, "defs.bzl", `"""Tea."""
load(":far.bzl", "far")
def blend(flavor, strength = 1):
    """Blends tea."""
CUPS = 3
def twice(): pass
def twice(x): pass
A, B = pair()
`)
	createTestFile(t, root, "far.bzl", "far = 1\n")
	s := openFolders(t, pathToURI(root))
	path := filepath.Join(root, "main.bzl")
	hover := func(text string) string {
		t.Helper()
		req := loadedCallRequest(t, s, path, text)
		req.Method = "textDocument/hover"
		s.PrepareRequest(req)
		result, err := s.Handle(t.Context(), req)
		must(t, err)
		if result == nil {
			return ""
		}
		return result.(*protocol.Hover).Contents.Value.(protocol.MarkupContent).Value
	}
	const doc = "```starlark\ndef blend(flavor, strength=1)\n```\n\nBlends tea.\n"
	for _, tc := range []struct{ name, text, want string }{
		{"call", "load(':defs.bzl', 'blend')\nble|nd(1)", doc},
		{"in the load", "load(':defs.bzl', 'ble|nd')\n", doc},
		{"alias", "load(':defs.bzl', mix = 'blend')\nmi|x(1)", strings.Replace(doc, "blend", "mix", 1)},
		{"global", "load(':defs.bzl', 'CUPS')\nx = CU|PS", "```starlark\nCUPS = 3\n```\n"},
		{"unpacked global", "load(':defs.bzl', N = 'A')\nx = |N", "```starlark\n(A, B) = pair()\n```\n"},
		{"shadowed", "load(':defs.bzl', 'blend')\ndef f(blend): return ble|nd", "Local binding `blend`"},
		{"bound again", "load(':defs.bzl', 'blend')\nblend = 1\nble|nd", "```starlark\nblend = 1\n```\n"},
		{"ambiguous", "load(':defs.bzl', 'twice')\ntwi|ce()", ""},
		{"loaded there", "load(':defs.bzl', 'far')\nfa|r", ""},
		{"no such name", "load(':defs.bzl', 'len')\nle|n", ""},
		{"no such file", "load(':none.bzl', 'blend')\nble|nd", ""},
	} {
		if got := hover(tc.text); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}

	openDoc(s, pathToURI(filepath.Join(root, "defs.bzl")), "def blend(color): pass\n")
	if got := hover("load(':defs.bzl', 'blend')\nble|nd"); !strings.Contains(got, "blend(color)") {
		t.Errorf("open file: %q", got)
	}
}

func TestLoadedSymbolHoverPendingRequest(t *testing.T) {
	s, root := diskWorkspace(t, "def foo(value): pass\n")
	for name, change := range map[string]func(){
		"loaded file":   func() { openDoc(s, pathToURI(filepath.Join(root, "lib.bzl")), "def foo(new): pass\n") },
		"configuration": func() { s.mu.Lock(); s.configRevision++; s.mu.Unlock() },
	} {
		req := loadedCallRequest(t, s, filepath.Join(root, "main.bzl"), "load(\":lib.bzl\", \"foo\")\nfo|o()")
		req.Method = "textDocument/hover"
		s.PrepareRequest(req)
		change()
		result, err := s.Handle(t.Context(), req)
		if e, ok := err.(*ResponseError); !ok || e.Code != CodeContentModified || result != nil {
			t.Errorf("%s changed: %+v, %v", name, result, err)
		}
	}
}

func TestLoadedCallPendingRequest(t *testing.T) {
	s, root := diskWorkspace(t, "def foo(value): pass\n")
	const call = "load(\":lib.bzl\", \"foo\")\nfoo(|)"
	path := filepath.Join(root, "main.bzl")
	req := loadedCallRequest(t, s, path, call)
	openDoc(s, pathToURI(filepath.Join(root, "lib.bzl")), "def foo(new): pass\n")
	result, err := s.Handle(t.Context(), req)
	if e, ok := err.(*ResponseError); !ok || e.Code != CodeContentModified || result != nil {
		t.Errorf("stale response = %+v, %v", result, err)
	}
	req = loadedCallRequest(t, s, path, call)
	openDoc(s, pathToURI(filepath.Join(root, "other.bzl")), "x = 1\n")
	result, err = s.Handle(t.Context(), req)
	must(t, err)
	if help, ok := result.(*protocol.SignatureHelp); !ok || len(help.Signatures) != 1 || help.Signatures[0].Label != "foo(new)" {
		t.Errorf("unrelated edit invalidated signature: %+v", result)
	}
	req = loadedCallRequest(t, s, path, call)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	result, err = s.Handle(ctx, req)
	if e, ok := err.(*ResponseError); !ok || e.Code != CodeRequestCancelled || result != nil {
		t.Errorf("cancelled response = %+v, %v", result, err)
	}
}

func TestLoadedCallScope(t *testing.T) {
	s, root := diskWorkspace(t, "def foo(value): pass\n")
	path := filepath.Join(root, "main.bzl")
	const load = "load(\":lib.bzl\", \"foo\")\n"
	for _, src := range []string{
		"def f(foo):\n    foo(|)\n",
		"def f():\n    foo = None\n    foo(|)\n",
		"foo = None\nfoo(|)\n",
		"def foo(local): pass\nfoo(|)\n",
		"load(\":lib.bzl\", \"foo\")\nfoo(|)\n",
		"[foo(|) for foo in xs]\n",
		"obj.foo(|)\n",
	} {
		checkLoadedCall(t, s, path, load+src, "", 0)
	}
	checkLoadedCall(t, s, path, load+"def f():\n    foo(|", "foo(value)", 0)
	checkLoadedCall(t, s, path, "\ufeff"+load+"foo(|)", "foo(value)", 0)
	checkLoadedCall(t, s, path, load+"x = [\"🍵\", foo(|)]", "foo(value)", 0)
	checkLoadedCall(t, s, path, load+"x = 1; foo(|)", "foo(value)", 0)
	checkLoadedCall(t, s, path, "\ufeff"+load+"x = \"🍵\"; foo(|)", "foo(value)", 0)
	checkLoadedCall(t, s, path, "load(\":lib.bzl\", len = \"foo\")\nlen(|)", "len(value)", 0)
	checkLoadedCall(t, s, path, "load(\":missing.bzl\", \"len\")\nlen(|)", "", 0)
	checkLoadedCall(t, s, path, "load(\":main.bzl\", \"foo\")\nfoo(|)", "", 0)
	lib := pathToURI(filepath.Join(root, "lib.bzl"))
	for _, content := range []string{
		"load(\":main.bzl\", \"foo\")\n",
		"foo = 1\n",
		"load(\":other.bzl\", \"foo\")\ndef foo(first): pass\n",
		"def foo(first): pass\ndef foo(second): pass\n",
		"def foo(first): pass\nfoo = 1\n",
	} {
		openDoc(s, lib, content)
		checkLoadedCall(t, s, path, load+"foo(|)", "", 0)
	}
}

func TestLoadedCallBoundaries(t *testing.T) {
	other := t.TempDir()
	root := filepath.Join(other, "repo")
	must(t, os.Mkdir(root, 0o700))
	createTestFile(t, other, "external.bzl", "def outside(hidden): pass\n")
	path := filepath.Join(root, "main.bzl")
	s := openFolders(t, pathToURI(root))
	checkLoadedCall(t, s, path, "load(\"../external.bzl\", \"outside\")\noutside(|)", "", 0)
	lib := filepath.Join(root, "lib.bzl")
	if err := os.Symlink(filepath.Join(other, "external.bzl"), lib); err != nil {
		t.Skip(err)
	}
	const call = "load(\":lib.bzl\", \"outside\")\noutside(|)"
	checkLoadedCall(t, s, path, call, "", 0)
	openDoc(s, pathToURI(lib), "def outside(overlay): pass\n")
	checkLoadedCall(t, s, path, call, "", 0)
}

func TestLoadedCallProjects(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	buck, bazel := t.TempDir(), t.TempDir()
	createTestFile(t, buck, ".buckconfig", "[cells]\nroot = .\n")
	createTestFile(t, bazel, "MODULE.bazel", "")
	for _, root := range []string{buck, bazel} {
		createTestFile(t, root, "BUILD.bazel", "")
		createTestFile(t, root, "defs.bzl", "def blend(parent): pass\n")
		createTestFile(t, root, "pkg/defs.bzl", "def blend(sibling): pass\n")
	}
	s, _ := projectServer(t)
	s.workspace = NewWorkspaceIndex(buck, bazel)
	const text = "load(\":defs.bzl\", mix = \"blend\")\nmix(|)"
	for _, root := range []string{buck, bazel, buck} {
		dst, label := "pkg/defs.bzl", "mix(sibling)"
		if root == bazel {
			dst, label = "defs.bzl", "mix(parent)"
		}
		path := filepath.Join(root, "pkg/use.bzl")
		checkLoadedCall(t, s, path, text, label, 0)
		checkTarget(t, s, mappedPosition(pathToURI(path), 1), filepath.Join(root, dst),
			protocol.Position{Character: 4}, protocol.Position{Character: 9})
	}
}

func TestLoadedCallMappedAlias(t *testing.T) {
	s, root := mappedProject(t)
	caller := filepath.Join(root, "app", "BUCK")
	const text = "load(\"@lib//sub:defs.bzl\", local = \"emit\")\nlocal(|)"
	openDoc(s, pathToURI(filepath.Join(root, "vendor/sub/defs.bzl")), "def emit(from_vendor): pass\n")
	checkLoadedCall(t, s, caller, text, "local(from_vendor)", 0)
	req := loadedCallRequest(t, s, caller, text)
	createTestFile(t, root, "app/.buckconfig", "[cell_aliases]\nlib = tools\n")
	sendFileEvents(t, s, 2, filepath.Join(root, "app/.buckconfig"))
	if result, err := s.Handle(t.Context(), req); err == nil || result != nil {
		t.Errorf("stale mapping = %+v, %v", result, err)
	}
	openDoc(s, pathToURI(filepath.Join(root, "tools/sub/defs.bzl")), "def emit(from_tools): pass\n")
	checkLoadedCall(t, s, caller, text, "local(from_tools)", 0)
}
