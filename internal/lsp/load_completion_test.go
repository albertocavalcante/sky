package lsp

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
)

func loadChoices(t *testing.T, s *Server, path, src string, want ...string) []protocol.CompletionItem {
	t.Helper()
	result, err := s.Handle(t.Context(), keywordRequest(t, s, path, src))
	must(t, err)
	items := result.(*protocol.CompletionList).Items
	var names []string
	for _, item := range items {
		names = append(names, item.Label)
	}
	if items == nil || !slices.Equal(names, want) {
		t.Errorf("completion in %q = %v, want %v", src, names, want)
	}
	return items
}

func TestLoadSymbolEdits(t *testing.T) {
	s, root := diskWorkspace(t, "def blend(flavor): pass\n")
	path := filepath.Join(root, "client.bzl")
	for _, tc := range []struct{ src, want string }{
		{`load(":lib.bzl", """bl|""")`, `load(":lib.bzl", """blend""")`},
		{`load(":lib.bzl", "blend|")`, `load(":lib.bzl", "blend")`},
		{`load("//:lib.bzl", "bl|")`, `load("//:lib.bzl", "blend")`},
		{"load(\":lib.bzl\", mix = 'bl|nd')", "load(\":lib.bzl\", mix = 'blend')"},
		{"load(\":lib.bzl\", \"bl|", "load(\":lib.bzl\", \"blend"},
		{"load(\":lib.bzl\", mix = 'bl|)", "load(\":lib.bzl\", mix = 'blend)"},
		{"load(\":lib.bzl\",\r\n # keep\r\n mix = \"|\",)", "load(\":lib.bzl\",\r\n # keep\r\n mix = \"blend\",)"},
		{"\ufeffload(\":lib.bzl\", \"🍵\", \"bl|\")", "\ufeffload(\":lib.bzl\", \"🍵\", \"blend\")"},
	} {
		items := loadChoices(t, s, path, tc.src, "blend")
		if len(items) != 1 {
			continue
		}
		item := items[0]
		edit, ok := item.TextEdit.Value.(protocol.TextEdit)
		if !ok || item.Kind != protocol.CompletionItemKindFunction || item.InsertTextFormat == protocol.InsertTextFormatSnippet {
			t.Fatalf("bad completion: %+v", item)
		}
		text := strings.Replace(tc.src, "|", "", 1)
		start, end := edit.Range.Start, edit.Range.End
		a := lineCharToOffset(text, int(start.Line), int(start.Character))
		b := lineCharToOffset(text, int(end.Line), int(end.Character))
		if got := text[:a] + edit.NewText + text[b:]; got != tc.want {
			t.Errorf("edit %q = %q, want %q", tc.src, got, tc.want)
		}
	}
}

func TestLoadSymbolChoices(t *testing.T) {
	const lib = "load(\":nested.bzl\", \"borrowed\")\nshade = 1\n_private = 1\ndef blend(flavor):\n    hidden = flavor\n    return hidden\ndup = 1\ndup = 2\n"
	s, root := diskWorkspace(t, lib)
	path := filepath.Join(root, "client.bzl")
	const all = "load(\":lib.bzl\", \"|\")"
	items := loadChoices(t, s, path, all, "blend", "shade")
	if len(items) == 2 && items[1].Kind != protocol.CompletionItemKindVariable {
		t.Errorf("assignment kind %v", items[1].Kind)
	}
	loadChoices(t, s, path, "load(\":lib.bzl\", \"s|\")", "shade")
	loadChoices(t, s, path, "load(\":lib.bzl\", \"blend\", \"|\")", "shade")
	loadChoices(t, s, path, "load(\":lib.bzl\", \"blend\", other = \"bl|\")", "blend")
	loadChoices(t, s, path, "load(\":lib.bzl\", \"|\", shade = \"blend\")", "blend")
	loadChoices(t, s, path, all+"\nshade = 2\n", "blend")
	loadChoices(t, s, path, all+"\ninvalid = (", "blend", "shade")
	loadChoices(t, s, path, `load(":other.bzl", "blend")
load(":lib.bzl", "|")`, "shade")
	for _, src := range []string{
		`load(":lib.bzl" + "", "bl|")`,
		`load(":lib.bzl", mix="bl|")
mix = 1`,
		"load(\":lib.bzl|\", \"blend\")", "load(\":lib.bzl\", \"_|\")",
		"load(\":missing.bzl\", \"|\")", "load(\":client.bzl\", \"|\")",
		"load(\":lib.bzl\", \"bl|\" + \"end\")", "load(\":lib.bzl\", \"x\" + \"bl|\")",
		"load(\":lib.bzl\", str(\"bl|\"))", "load(\":lib.bzl\", mix = \"shade\", mix = \"bl|\")",
		"load(\":lib.bzl\", \"shade\")\nprint(\"bl|\")", "print('load(\":lib.bzl\", \"bl|\")')",
		"# load(\":lib.bzl\", \"bl|\")", "def f():\n    load(\":lib.bzl\", \"bl|\")",
	} {
		loadChoices(t, s, path, src)
	}
}

func TestLoadSymbolLiveSource(t *testing.T) {
	s, root := diskWorkspace(t, "before = 1\n")
	path := filepath.Join(root, "client.bzl")
	lib := pathToURI(filepath.Join(root, "lib.bzl"))
	const src = "load(\":lib.bzl\", \"|\")"
	loadChoices(t, s, path, src, "before")
	req := keywordRequest(t, s, path, src)
	openDoc(s, lib, "during = 2\n")
	result, err := s.Handle(t.Context(), req)
	if e, ok := err.(*ResponseError); !ok || e.Code != CodeContentModified || result != nil {
		t.Errorf("stale result %T, error %v", result, err)
	}
	loadChoices(t, s, path, src, "during")
	for _, content := range []string{"", "def incomplete(", "load(\":client.bzl\", \"cycle\")\n", "load(\":other.bzl\", \"name\")\nname = 1\n"} {
		openDoc(s, lib, content)
		loadChoices(t, s, path, src)
	}
	id := map[string]any{"uri": lib}
	callLSP(t, s, "textDocument/didClose", map[string]any{"textDocument": id})
	loadChoices(t, s, path, src, "before")
	const saved = "after = 3\n"
	openDoc(s, lib, saved)
	createTestFile(t, root, "lib.bzl", saved)
	callLSP(t, s, "textDocument/didSave", map[string]any{"textDocument": id, "text": saved})
	callLSP(t, s, "textDocument/didClose", map[string]any{"textDocument": id})
	loadChoices(t, s, path, src, "after")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	result, err = s.Handle(ctx, keywordRequest(t, s, path, src))
	if e, ok := err.(*ResponseError); !ok || e.Code != CodeRequestCancelled || result != nil {
		t.Errorf("cancelled result %T, error %v", result, err)
	}
}

func TestLoadSymbolOpenTargets(t *testing.T) {
	s, root := diskWorkspace(t, "before = 1\n")
	path := filepath.Join(root, "client.bzl")
	const src = `load(":lib.bzl", "|")`
	req := keywordRequest(t, s, path, src)
	openDoc(s, pathToURI(filepath.Join(root, "other.bzl")), "other = 1\n")
	result, err := s.Handle(t.Context(), req)
	must(t, err)
	if items := result.(*protocol.CompletionList).Items; len(items) != 1 || items[0].Label != "before" {
		t.Errorf("unrelated edit changed result: %v", items)
	}
	lib := pathToURI(filepath.Join(root, "lib.bzl"))
	openDoc(s, lib, "first = 1\n")
	openDoc(s, strings.Replace(lib, "/lib.bzl", "/./lib.bzl", 1), "second = 2\n")
	loadChoices(t, s, path, src)
}

func TestLoadSymbolBoundaries(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	path := filepath.Join(root, "caller.bzl")
	lib := filepath.Join(root, "lib.bzl")
	createTestFile(t, other, "elsewhere.bzl", "outside = 1\n")
	if err := os.Symlink(filepath.Join(other, "elsewhere.bzl"), lib); err != nil {
		t.Skip(err)
	}
	s := openFolders(t, pathToURI(root))
	const src = "load(\":lib.bzl\", \"|\")"
	loadChoices(t, s, path, src)
	openDoc(s, pathToURI(lib), "outside = 2\n")
	loadChoices(t, s, path, src)
}

func TestLoadSymbolMappedAlias(t *testing.T) {
	s, root := mappedProject(t)
	path := filepath.Join(root, "app", "BUCK")
	const src = "load(\"@lib//sub:defs.bzl\", local = \"|\")"
	openDoc(s, pathToURI(filepath.Join(root, "vendor/sub/defs.bzl")), "def from_vendor(): pass\n")
	openDoc(s, pathToURI(filepath.Join(root, "tools/sub/defs.bzl")), "def from_tools(): pass\n")
	loadChoices(t, s, path, src, "from_vendor")
	req := keywordRequest(t, s, path, src)
	createTestFile(t, root, "app/.buckconfig", "[cell_aliases]\nlib = tools\n")
	sendFileEvents(t, s, 2, filepath.Join(root, "app/.buckconfig"))
	if result, err := s.Handle(t.Context(), req); err == nil || result != nil {
		t.Errorf("stale mapping %T, %v", result, err)
	}
	loadChoices(t, s, path, src, "from_tools")
}

// TestLoadSymbolReexportSemantics locks down Bazel's real .bzl re-export rules
// (verified against Bazel 9.4.0): neither plain loads nor aliased loads
// (same-name or renamed) are re-exported; only explicit top-level declarations
// (such as `foo = _foo` or `bar = loaded`) are exported.
func TestLoadSymbolReexportSemantics(t *testing.T) {
	const lib = `load(":a.bzl", "plain")
load(":a.bzl", same = "same")
load(":a.bzl", renamed = "orig")
load(":a.bzl", _priv = "priv")

explicit = _priv
forwarded = plain

def declared():
    pass
`
	s, root := diskWorkspace(t, lib)
	path := filepath.Join(root, "client.bzl")
	loadChoices(t, s, path, `load(":lib.bzl", "|")`, "declared", "explicit", "forwarded")
}
