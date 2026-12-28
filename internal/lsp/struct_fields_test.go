package lsp

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func fieldChoices(t *testing.T, s *Server, path, source string, want ...string) []protocol.CompletionItem {
	t.Helper()
	result, err := s.Handle(t.Context(), keywordRequest(t, s, path, source))
	must(t, err)
	items := result.(*protocol.CompletionList).Items
	got := labels(items)
	if items == nil || !slices.Equal(got, want) {
		t.Errorf("%q in %s: got %v, want %v", source, filepath.Base(path), got, want)
	}
	return items
}

func TestStructFields(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	createTestFile(t, root, "MODULE.bazel", "")
	path := filepath.Join(root, "defs.bzl")
	const def = "s = struct(flavor = \"mint\")\n"
	fieldChoices(t, s, path, def+"x = s.|\n", "flavor")
	fieldChoices(t, s, path, "other = struct(no = 1)\ns = struct(\n strength = f(extra=2), # nested\n flavor = [1, 2],\n)\nx = s.|", "flavor", "strength")
	fieldChoices(t, s, path, def+"def drink():\n    return s.f|\n", "flavor")
	fieldChoices(t, s, path, "def drink():\n    s = struct(local = 1)\n    return s.|", "local")
	fieldChoices(t, s, path, def+"def drink():\n    s = struct(local = 1)\n    return s.|", "local")
	fieldChoices(t, s, path, def+"print(s.|", "flavor")
	fieldChoices(t, s, path, def+"x = s.|\nbroken = [", "flavor")
	fieldChoices(t, s, path, def+"x = s.z|")
	fieldChoices(t, s, path, "json = struct(custom=1)\njson.|", "custom")
	fieldChoices(t, s, path, def+"s.| # after", "flavor")
	fieldChoices(t, s, path, def+"s.|\nstruct = make")
	fieldChoices(t, s, path, "s = struct(flavor += 1)\ns.|")
	fieldChoices(t, s, path, "s = struct(flavor = 1) + x\ns.|")
	fieldChoices(t, s, path, "if flag:\n    s = struct(f = 1)\ns.|")
	fieldChoices(t, s, path, "for item in xs:\n    s = struct(f = 1)\ns.|")
	fieldChoices(t, s, path, "s = struct(flavor=1)\nif flag:\n    s = other\ns.|")
	for _, src := range []string{
		def + "s = other\ns.|", def + "s.|\ns = other", def + "s += more\ns.|",
		def + "def drink(s):\n    return s.|",
		def + "[s.| for s in xs]", def + "def f():\n    return s.|\n    s = 1",
		def + "print('s.|')", def + "# s.|", def + "print(obj.s.|)", def + "x = s.flavor.|",
		def + "a = s\na.|", def + "obj . s.|", "s.|\n" + def,
		"struct = make\n" + def + "s.|", "def struct(flavor): pass\n" + def + "s.|",
		"load(\":other.bzl\", \"struct\")\n" + def + "s.|",
		"def f(struct):\n    s = struct(f=1)\n    return s.|",
		"s = obj.struct(f=1)\ns.|", "s = struct(f=1, **kw)\ns.|",
		"s = struct(*args, f=1)\ns.|", "s = struct(1, f=1)\ns.|",
		"s = struct(f=1, f=2)\ns.|", "s = struct(f=)\ns.|",
		"s = struct(f=1) if ok else other\ns.|", "s = struct(f=1\ns.|",
		"s, t = struct(f=1)\ns.|", "s = struct(f=1).nested\ns.|",
	} {
		fieldChoices(t, s, path, src)
	}
}

const branchCups = `def describe(mint):
    if mint:
        cup = struct(taste = "cool", leaves = 3)
    else:
        cup = struct(taste = "sweet", sugar = 1)
`

func TestSharedStructFields(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	createTestFile(t, root, "MODULE.bazel", "")
	path := filepath.Join(root, "branch_union.bzl")
	const src = branchCups + "    return cup.|"
	fieldChoices(t, s, path, src, "taste")
	fieldChoices(t, s, path, strings.Replace(src, "sugar", "leaves", 1), "leaves", "taste")
	fieldChoices(t, s, path, strings.Replace(src, "taste", "aroma", 1))
	fieldChoices(t, s, path, strings.Replace(src, "describe(mint)", "describe(mint, struct)", 1))
	firstArm, _, _ := strings.Cut(branchCups, "    else:")
	fieldChoices(t, s, path, firstArm+"    return cup.|")
	fieldChoices(t, s, path, firstArm+"        print(cup.|)\n    else:\n        cup = struct(taste = 1)")
	fieldChoices(t, s, path, src, "taste")

	// Each branch has a definition. Neither alone represents this use.
	p := fieldUse(t, s, path, branchCups+"    return cup.ta|ste")
	checkTarget(t, s, p, "", protocol.Position{}, protocol.Position{})
}

func TestIndexedStructFields(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	createTestFile(t, root, "MODULE.bazel", "")
	path := filepath.Join(root, "index_result.bzl")
	fieldChoices(t, s, path, "xs = [struct(taste = \"a\")]\nx = xs[0].|\n", "taste")
	const def = "cups = [struct(taste='mint', append=1), struct(color='green'), 42]\n"
	fieldChoices(t, s, path, def+"sample = cups[0].|", "append", "taste")
	fieldChoices(t, s, path, def+"sample = cups[1].co|", "color")
	fieldChoices(t, s, path, def+"print(cups[0].t|", "taste")
	fieldChoices(t, s, path, def+"cups[1].|\nbroken = [", "color")
	fieldChoices(t, s, path, "def f():\n    "+def+"    return cups[1].|", "color")
	for _, use := range []string{
		"cups[2].|", "cups[3].|", "cups[i].|", "cups[-1].|",
		"cups[0].other.|", "cups[0].c|", "obj.cups[0].|", "cups[0][0].|",
		"cups[0] = other\ncups[0].|", "alias = cups\nalias[0].|",
		"alias = cups\nalias.clear()\ncups[0].|", "cups.pop()\ncups[0].|",
		"mutate(cups)\ncups[1].|", "cups = other\ncups[1].|", "# cups[0].|",
	} {
		fieldChoices(t, s, path, def+use)
	}
	fieldChoices(t, s, path, "struct = custom\n"+def+"cups[0].|")
	fieldChoices(t, s, path, def+"cups[0:].ap|", "append")
}

func TestStructFieldsAfterDialectChange(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	s, _ := projectServer(t)
	root := t.TempDir()
	s.rootURI = pathToURI(root)
	createTestFile(t, root, ".buckconfig", "")
	path := filepath.Join(root, "defs.bzl")
	const src = "cups = [struct(taste='mint')]\ncups[0].|"
	const shared = branchCups + "    return cup.|"
	fieldChoices(t, s, path, shared, "taste")
	fieldChoices(t, s, path, src, "taste")
	for _, tc := range []struct {
		dialect string
		want    []string
	}{
		{"starlark", nil}, {"bazel", []string{"taste"}},
	} {
		createTestFile(t, root, "sky.toml", "[dialect]\ndefault = \""+tc.dialect+"\"\n")
		_, err := lspCall(t, s, "workspace/didChangeWatchedFiles", map[string]any{
			"changes": []map[string]any{{"uri": pathToURI(filepath.Join(root, "sky.toml")), "type": 2}},
		})
		must(t, err)
		fieldChoices(t, s, path, src, tc.want...)
		fieldChoices(t, s, path, shared, tc.want...)
	}
}

func TestStructFieldEdit(t *testing.T) {
	s, _ := projectServer(t)
	s.snippetSupport = true
	root := t.TempDir()
	createTestFile(t, root, ".buckconfig", "")
	path := filepath.Join(root, "defs.bzl")
	const def = "\ufefftea = struct(flavor = \"mint\", strength = 2)\r\ncups = [struct(flavor=1)]\r\n"
	shared := strings.ReplaceAll(branchCups, "taste", "flavor")
	for _, tc := range []struct{ src, want string }{
		{shared + "    return ['🍵', cup.fl|xyz]", shared + "    return ['🍵', cup.flavor]"},
		{"cup = tea.f|", "cup = tea.flavor"},
		{"x = [\"🍵\", tea.fl|vor] # keep", "x = [\"🍵\", tea.flavor] # keep"},
		{"tea.f|xyz()", "tea.flavor()"},
		{"x = ['🍵', cups[0].fl|xyz] # keep", "x = ['🍵', cups[0].flavor] # keep"},
	} {
		items := fieldChoices(t, s, path, def+tc.src, "flavor")
		if len(items) != 1 {
			continue
		}
		item := items[0]
		edit, ok := item.TextEdit.Value.(protocol.TextEdit)
		if !ok || item.Kind != protocol.CompletionItemKindField || item.InsertTextFormat == protocol.InsertTextFormatSnippet || edit.NewText != "flavor" {
			t.Fatalf("unexpected field item: %+v", item)
		}
		src := def + strings.Replace(tc.src, "|", "", 1)
		a, b := edit.Range.Start, edit.Range.End
		start := lineCharToOffset(src, int(a.Line), int(a.Character))
		end := lineCharToOffset(src, int(b.Line), int(b.Character))
		if got := src[:start] + edit.NewText + src[end:]; got != def+tc.want {
			t.Errorf("applied edit = %q, want %q", got, def+tc.want)
		}
	}
}

func TestStructFieldHosts(t *testing.T) {
	s, _ := projectServer(t)
	const src = "s = struct(flavor=1)\ns.|"
	for _, tc := range []struct {
		marker, name string
		has          bool
	}{
		{"MODULE.bazel", "defs.bzl", true}, {".buckconfig", "defs.bzl", true},
		{"MODULE.bazel", "BUILD", false}, {".buckconfig", "BUCK", true},
		{"", "plain.star", false}, {"MODULE.bazel", "MODULE.bazel", false},
	} {
		root := t.TempDir()
		if tc.marker != "" {
			createTestFile(t, root, tc.marker, "")
		}
		var want []string
		if tc.has {
			want = []string{"flavor"}
		}
		fieldChoices(t, s, filepath.Join(root, tc.name), src, want...)
		fieldChoices(t, s, filepath.Join(root, tc.name), strings.ReplaceAll(branchCups, "taste", "flavor")+"    return cup.|", want...)
		fieldChoices(t, s, filepath.Join(root, tc.name), "s = [struct(flavor=1)]\ns[0].|", want...)
	}
}

func TestStructFieldRequests(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	createTestFile(t, root, "MODULE.bazel", "")
	path := filepath.Join(root, "defs.bzl")
	for _, src := range []string{
		"s = struct(f=1)\ns.|",
		"s = [struct(f=1)]\ns[0].|",
		strings.ReplaceAll(branchCups, "taste = ", "f=") + "    return cup.|",
	} {
		req := keywordRequest(t, s, path, src)
		fieldChoices(t, s, path, strings.ReplaceAll(src, "f=", "g="), "g")
		result, err := s.Handle(t.Context(), req)
		if e, ok := err.(*ResponseError); !ok || e.Code != CodeContentModified || result != nil {
			t.Errorf("stale request got %v, %v", result, err)
		}
		fieldChoices(t, s, path, src, "f")
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		result, err = s.Handle(ctx, keywordRequest(t, s, path, src))
		if e, ok := err.(*ResponseError); !ok || e.Code != CodeRequestCancelled || result != nil {
			t.Errorf("cancelled request got %v, %v", result, err)
		}
	}
}

type fieldProvider struct{ *mockProvider }

func (fieldProvider) Environment(string, filekind.Kind) (builtins.Environment, bool) {
	return builtins.Environment{Names: []string{"record", "struct"}, StructConstructor: "record"}, true
}

func TestStructFieldProvider(t *testing.T) {
	s := NewServerWithProvider(nil, fieldProvider{&mockProvider{dialects: []string{"starlark"}}})
	s.initialized = true
	path := filepath.Join(t.TempDir(), "example.star")
	const shared = branchCups + "    return cup.|"
	fieldChoices(t, s, path, strings.ReplaceAll(shared, "struct(", "record("), "taste")
	fieldChoices(t, s, path, shared)
	fieldChoices(t, s, path, "s = [record(custom = 1)]\ns[0].|", "custom")
	fieldChoices(t, s, path, "s = [struct(ignored = 1)]\ns[0].|")
	fieldChoices(t, s, path, "s = record(custom = 1)\ns.|", "custom")
	fieldChoices(t, s, path, "s = struct(ignored = 1)\ns.|")
	fieldChoices(t, s, path, "record = custom\ns = record(ignored = 1)\ns.|")
}
