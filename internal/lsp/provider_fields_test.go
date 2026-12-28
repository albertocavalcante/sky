package lsp

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

const candySchema = "Candy = provider(fields = {\"flavor\": \"A flavor\", \"color\": \"Wrapper color\"})\n"
const candyInstance = candySchema + "c = Candy(flavor = \"mint\")\n"

func TestProviderFields(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	createTestFile(t, root, "MODULE.bazel", "")
	path := filepath.Join(root, "candy.bzl")
	items := fieldChoices(t, s, path, candyInstance+"x = c.|\n", "flavor")
	if len(items) != 1 || items[0].Documentation.Value != "A flavor" {
		t.Fatalf("missing field documentation: %+v", items)
	}
	fieldChoices(t, s, path, candySchema+"def build():\n    c = Candy(color=f(x=1), flavor='mint')\n    return c.|", "color", "flavor")
	fieldChoices(t, s, path, candyInstance+"x = c.z|")
	fieldChoices(t, s, path, candyInstance+"x = c.|\nbroken = [", "flavor")
	fieldChoices(t, s, path, "Candy = provider(doc='A treat', fields={\n 'taste': 'Plain *text*',\n})\nx = Candy(taste=1)\nx.|", "taste")
	fieldChoices(t, s, path, "Candy = provider(doc=None, fields={'taste':'Tea'})\nx = Candy(taste=1)\nx.|", "taste")
	s.snippetSupport = true
	src := "\ufeff" + strings.ReplaceAll(candyInstance, "\n", "\r\n") + "x = ['🍵', c.fl|zzz] # keep"
	items = fieldChoices(t, s, path, src, "flavor")
	if len(items) != 1 {
		t.FailNow()
	}
	edit, ok := items[0].TextEdit.Value.(protocol.TextEdit)
	if !ok || items[0].Kind != protocol.CompletionItemKindField || items[0].InsertTextFormat == protocol.InsertTextFormatSnippet {
		t.Fatalf("unexpected item %+v", items[0])
	}
	text := strings.Replace(src, "|", "", 1)
	a, b := edit.Range.Start, edit.Range.End
	start, end := lineCharToOffset(text, int(a.Line), int(a.Character)), lineCharToOffset(text, int(b.Line), int(b.Character))
	if got := text[:start] + edit.NewText + text[end:]; got != strings.Replace(src, "fl|zzz", "flavor", 1) {
		t.Fatalf("applied edit %q", got)
	}
}

func TestProviderFieldEvidence(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	createTestFile(t, root, "MODULE.bazel", "")
	path := filepath.Join(root, "candy.bzl")
	for _, schema := range []string{
		"provider()", "provider(fields=['flavor'])", "provider(fields=fields)", "provider(fields={key:'doc'})",
		"provider(fields={'flavor':'doc'}, doc=42)", "provider(fields={'flavor':'doc'}, doc=variable)", "provider(fields={'flavor', 'doc'})", "provider(fields={'flavor':doc})", "provider(fields={'flavor':'a','flavor':'b'})",
		"provider(fields={'flavor':'doc' for k in keys})", "provider(fields={'flavor':'doc'}, init=init)",
		"provider(fields={'flavor':'doc'}, **kwargs)", "other(fields={'flavor':'doc'})", "mod.provider(fields={'flavor':'doc'})",
	} {
		fieldChoices(t, s, path, "Candy = "+schema+"\nc = Candy(flavor=1)\nc.|")
	}
	for _, src := range []string{
		"provider = other\n" + candyInstance,
		"load(':defs.bzl', 'provider')\n" + candyInstance,
		"load(':defs.bzl', 'Candy')\nc=Candy(flavor=1)\n",
		candyInstance + "Candy = other\n", candyInstance + "c = other\n",
		candySchema + "c = Candy(unknown=1)\n", candySchema + "c = Candy(flavor=1, unknown=2)\n",
		candySchema + "c = Candy(flavor=1, flavor=2)\n", candySchema + "c = Candy(flavor=1, **kwargs)\n",
		candySchema + "alias = Candy\nc = alias(flavor=1)\n",
		candySchema + "def f(Candy):\n    c = Candy(flavor=1)\n    ",
		candyInstance + "def f(c):\n    ",
	} {
		fieldChoices(t, s, path, src+"c.|")
	}
}

type schemaProvider struct{ *mockProvider }

func (schemaProvider) Environment(string, filekind.Kind) (builtins.Environment, bool) {
	return builtins.Environment{Names: []string{"schema"}, ProviderFactory: builtins.ProviderFactory{Name: "schema", Fields: "keys", Doc: "description"}}, true
}

func TestProviderFieldHosts(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"bazel/MODULE.bazel": "", "buck/.buckconfig": ""})
	for _, name := range []string{"buck/lib.bzl", "buck/BUCK", "plain.star", "bazel/BUILD", "bazel/MODULE.bazel", "bazel/defs.scl"} {
		fieldChoices(t, s, filepath.Join(root, name), candyInstance+"c.|")
	}
	custom := NewServerWithProvider(nil, schemaProvider{&mockProvider{dialects: []string{"starlark"}}})
	custom.initialized = true
	path := filepath.Join(root, "demo.star")
	fieldChoices(t, custom, path, "T = schema(keys={'taste':'A taste'}, description='Tea')\nx = T(taste=1)\nx.|", "taste")
	fieldChoices(t, custom, path, candyInstance+"c.|")
}

func TestProviderFieldSnapshot(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	s, _ := projectServer(t)
	root := t.TempDir()
	s.rootURI = pathToURI(root)
	createTestFile(t, root, "MODULE.bazel", "")
	path := filepath.Join(root, "lib.bzl")
	const src = candyInstance + "c.|"
	stale := func(req *Request) {
		t.Helper()
		result, err := s.Handle(t.Context(), req)
		if e, ok := err.(*ResponseError); !ok || e.Code != CodeContentModified || result != nil {
			t.Fatalf("stale result %v, %v", result, err)
		}
	}
	req := keywordRequest(t, s, path, src)
	fieldChoices(t, s, path, strings.ReplaceAll(src, "flavor", "taste"), "taste")
	stale(req)
	fieldChoices(t, s, path, src, "flavor")
	req = keywordRequest(t, s, path, src)
	createTestFile(t, root, "sky.toml", "[dialect]\ndefault = \"buck2\"\n")
	_, err := lspCall(t, s, "workspace/didChangeWatchedFiles", map[string]any{"changes": []map[string]any{{"uri": pathToURI(filepath.Join(root, "sky.toml")), "type": 2}}})
	must(t, err)
	stale(req)
	fieldChoices(t, s, path, src)
}
