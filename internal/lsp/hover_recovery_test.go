package lsp

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
)

func TestHoverRecovery(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	createTestFile(t, root, "MODULE.bazel", "")
	uri := pathToURI(filepath.Join(root, "defs.bzl"))
	const def = "def brew(flavor, size = 1):\n    \"\"\"Prepare a drink.\"\"\"\n    return flavor\n\n"
	const call = "cup = brew(\"tea\")\n"
	const want = "```starlark\ndef brew(flavor, size=1)\n```\n\nPrepare a drink.\n"
	for _, tc := range []struct {
		name, src   string
		line, start uint32
	}{
		{"complete", def + call, 4, 6},
		{"second definition", "def other(): pass\n\n" + def + "cup = brew(", 6, 6},
		{"open call", def + "cup = brew(\n", 4, 6},
		{"later error", def + call + "y = [\n", 4, 6},
		{"one line suite", "def brew(flavor, size = 1): \"\"\"Prepare a drink.\"\"\"\ncup = brew(", 1, 6},
		{"unicode", "\ufeff" + strings.ReplaceAll(def+"x = [\"🍵\", brew(\n", "\n", "\r\n"), 4, 11},
	} {
		t.Run(tc.name, func(t *testing.T) {
			openDoc(s, uri, tc.src)
			wantRange := protocol.Range{Start: protocol.Position{Line: tc.line, Character: tc.start}, End: protocol.Position{Line: tc.line, Character: tc.start + 4}}
			for _, col := range []uint32{tc.start, tc.start + 2, tc.start + 4} {
				params, err := json.Marshal(protocol.HoverParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
					TextDocument: protocol.TextDocumentIdentifier{Uri: uri}, Position: protocol.Position{Line: tc.line, Character: col},
				}})
				must(t, err)
				result, err := s.handleHover(t.Context(), params, nil)
				must(t, err)
				h, ok := result.(*protocol.Hover)
				if !ok || h == nil || h.Range != wantRange || h.Contents.Value != (protocol.MarkupContent{Kind: protocol.MarkupKindMarkdown, Value: want}) {
					t.Errorf("column %d: got %+v, want %q at %+v", col, h, want, wantRange)
				}
			}
		})
	}
}

func TestHoverRecoveryBinding(t *testing.T) {
	s, _ := projectServer(t)
	uri := pathToURI(filepath.Join(t.TempDir(), "plain.star"))
	const def = "def brew(flavor):\n    return flavor\n"
	for _, src := range []string{
		def + "def f(brew):\n    return br|ew(\n",
		def + "def f():\n    brew = 0\n    return br|ew(\n",
		def + "[br|ew() for brew in xs]\ny = [",
		def + "x = obj.br|ew(\n", def + "other(br|ew = 1)\ny = [",
		def + "# br|ew\ny = [", def + "print('br|ew')\ny = [",
		def + "def f():\n    def brew(x): pass\n    return br|ew(\n",
		def + "br|ew(1)\nbrew = 1\ny = [",
		"load(\":other.bzl\", \"brew\")\n" + def + "br|ew(",
		"def brew(flavor):\n    return [\nbr|ew(",
		def + "brew = 1\nbr|ew(", def + def + "br|ew(",
		"def brew(flavor=):\n    pass\nbr|ew(",
		"def brew(flavor)\n    pass\nbr|ew(",
		"load(\":other.bzl\", \"brew\")\nbr|ew(", "le|n(",
	} {
		before, after, _ := strings.Cut(src, "|")
		line, col := offsetToPosition(before+after, len(before))
		if got := hoverAt(t, s, uri, before+after, int(line), int(col)); got != "" {
			t.Errorf("hover in %q = %q, want none", src, got)
		}
	}
}

func TestHoverRecoveryDialect(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	for _, tc := range []struct {
		file, marker string
		typed        bool
	}{
		{"defs.bzl", ".buckconfig", true}, {"defs.bzl", "MODULE.bazel", true}, {"BUCK", ".buckconfig", false}, {"BUILD", "MODULE.bazel", false}, {"a.star", "", false},
	} {
		root := t.TempDir()
		if tc.marker != "" {
			createTestFile(t, root, tc.marker, "")
		}
		s, _ := projectServer(t)
		uri := pathToURI(filepath.Join(root, tc.file))
		for _, def := range []string{
			"def brew(flavor, *, size = (1, 2)):\n    \"\"\"Use <tea>.\"\"\"\n    return flavor\n",
			"def brew(flavor: str) -> str:\n    return flavor\n",
		} {
			line := strings.Count(def, "\n")
			want := hoverAt(t, s, uri, def+"brew(1)\n", line, 1)
			if (tc.typed || !strings.Contains(def, "->")) != (want != "") {
				t.Fatalf("unexpected valid-file hover in %s for %q: %q", tc.marker, def, want)
			}
			if got := hoverAt(t, s, uri, def+"brew(\n", line, 1); got != want {
				t.Errorf("%s hover for %q = %q, want %q", tc.marker, def, got, want)
			}
		}
	}
}

func TestHoverRecoveryStale(t *testing.T) {
	s, _ := projectServer(t)
	uri := pathToURI(filepath.Join(t.TempDir(), "client.bzl"))
	const src = "def brew(flavor): pass\nbrew("
	openDoc(s, uri, src)
	params, err := json.Marshal(protocol.HoverParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: uri}, Position: protocol.Position{Line: 1, Character: 1},
	}})
	must(t, err)
	for _, closeDoc := range []bool{false, true} {
		req := &Request{Method: "textDocument/hover", ID: rawID(1), Params: params}
		s.PrepareRequest(req)
		if closeDoc {
			callLSP(t, s, "textDocument/didClose", map[string]any{"textDocument": map[string]any{"uri": uri}})
		} else {
			openDoc(s, uri, strings.Replace(src, "flavor", "strength", 1))
		}
		result, err := s.Handle(t.Context(), req)
		if e, ok := err.(*ResponseError); !ok || e.Code != CodeContentModified || result != nil {
			t.Errorf("close=%v: got %+v, %v", closeDoc, result, err)
		}
	}
}

func TestDefinitionRecovery(t *testing.T) {
	root := t.TempDir()
	createTestFile(t, root, "MODULE.bazel", "")
	otherPath := filepath.Join(root, "other.bzl")
	createTestFile(t, root, "other.bzl", "def exported():\n    return 1\n")

	s, _ := projectServer(t)
	s.mu.Lock()
	s.rootURI = pathToURI(root)
	s.workspace = nil
	s.mu.Unlock()
	s.ensureWorkspace()

	uri := pathToURI(filepath.Join(root, "defs.bzl"))
	callDef := func(src string) []protocol.Location {
		t.Helper()
		before, after, ok := strings.Cut(src, "|")
		if !ok {
			t.Fatalf("missing | cursor marker in %q", src)
		}
		text := before + after
		line, col := offsetToPosition(text, len(before))
		openDoc(s, uri, text)
		params, err := json.Marshal(protocol.DefinitionParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
				Position:     protocol.Position{Line: line, Character: col},
			},
		})
		must(t, err)
		res, err := s.handleDefinition(t.Context(), params, nil)
		must(t, err)
		if res == nil {
			return nil
		}
		locs, ok := res.([]protocol.Location)
		if !ok {
			t.Fatalf("definition = %T (%v), want []protocol.Location", res, res)
		}
		return locs
	}

	t.Run("local def with unfinished line", func(t *testing.T) {
		locs := callDef("def brew(flavor):\n    return flavor\n\ncup = br|ew(\n")
		if len(locs) != 1 || locs[0].Uri != uri || locs[0].Range.Start.Line != 0 || locs[0].Range.Start.Character != 4 {
			t.Fatalf("got %+v, want defs.bzl:0:4", locs)
		}
	})

	t.Run("parameter shadowing outer global", func(t *testing.T) {
		locs := callDef("flavor = 1\ndef brew(flavor):\n    return fla|vor\ny = [\n")
		if len(locs) != 1 || locs[0].Uri != uri || locs[0].Range.Start.Line != 1 || locs[0].Range.Start.Character != 9 {
			t.Fatalf("got %+v, want defs.bzl:1:9", locs)
		}
	})

	t.Run("loaded symbol with unfinished call", func(t *testing.T) {
		locs := callDef("load(\":other.bzl\", \"exported\")\nx = expor|ted(\n")
		if len(locs) != 1 || locs[0].Uri != pathToURI(otherPath) || locs[0].Range.Start.Line != 0 {
			t.Fatalf("got %+v, want other.bzl:0", locs)
		}
	})

	t.Run("load module path with later syntax error", func(t *testing.T) {
		locs := callDef("load(\":oth|er.bzl\", \"exported\")\ny = [\n")
		if len(locs) != 1 || locs[0].Uri != pathToURI(otherPath) {
			t.Fatalf("got %+v, want other.bzl", locs)
		}
	})

	t.Run("attribute or comment or builtin returns nothing", func(t *testing.T) {
		for _, src := range []string{
			"def brew(): pass\nx = obj.br|ew(\n",
			"def brew(): pass\n# br|ew\ny = [\n",
			"x = le|n(\n",
		} {
			if locs := callDef(src); len(locs) != 0 {
				t.Errorf("%q: got %+v, want none", src, locs)
			}
		}
	})
}
