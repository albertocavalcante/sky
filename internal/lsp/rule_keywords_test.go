package lsp

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

const ruleDecl = "def _impl(ctx):\n    pass\nmy_rule = rule(implementation = _impl, attrs = {\"flavor\": attr.string()})\n"

func TestRuleKeywords(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	createTestFile(t, root, "MODULE.bazel", "")
	path := filepath.Join(root, "rulekw.bzl")
	checkCallKeywords(t, s, path, ruleDecl+"my_rule(|)\n", "flavor=")
	checkCallKeywords(t, s, path, ruleDecl+"def mint(name):\n    my_rule(name = name, fl| = \"mint\")\n", "flavor=")
}

func TestRuleKeywordOptions(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	createTestFile(t, root, "MODULE.bazel", "")
	path := filepath.Join(root, "defs.bzl")
	for _, impl := range []string{"_impl", "implementation = _impl"} {
		checkCallKeywords(t, s, path, "def _impl(ctx): pass\ncandy = rule("+impl+", attrs={'flavor':attr.string()}, executable=True, toolchains=[])\ncandy(|)", "flavor=")
	}
}

func TestRuleKeywordEdits(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	createTestFile(t, root, "MODULE.bazel", "")
	path := filepath.Join(root, "defs.bzl")
	const decl = "\ufeffdef _impl(ctx):\r\n    return []\r\n_candy = rule(doc='Candy', implementation=_impl, attrs={\r\n    'flavor': attr.string(), '_tool': attr.label(default='//tools:tool'), 'count':attr.int(),\r\n})\r\ndef mint(name):\r\n    _candy(name = '🍵', "
	for _, tc := range []struct{ src, want string }{
		{"fl|zzz = \"mint\") # keep", "flavor = \"mint\") # keep"},
		{"fl|zzz=1)", "flavor=1)"},
		{"fl|)", "flavor=)"},
		{"fl|", "flavor="},
		{"fl|, count = f(1, 2))", "flavor=, count = f(1, 2))"},
	} {
		items := checkCallKeywords(t, s, path, decl+tc.src, "flavor=")
		for _, item := range items {
			if item.Label != "flavor=" {
				continue
			}
			edit, ok := item.TextEdit.Value.(protocol.TextEdit)
			if !ok || item.Kind != protocol.CompletionItemKindField || item.InsertTextFormat == protocol.InsertTextFormatSnippet {
				t.Fatalf("unexpected keyword %+v", item)
			}
			text := strings.Replace(decl+tc.src, "|", "", 1)
			start, end := edit.Range.Start, edit.Range.End
			a, b := lineCharToOffset(text, int(start.Line), int(start.Character)), lineCharToOffset(text, int(end.Line), int(end.Character))
			if got := text[:a] + edit.NewText + text[b:]; got != decl+tc.want {
				t.Errorf("edited %q to %q, want %q", tc.src, got, decl+tc.want)
			}
		}
	}
	checkCallKeywords(t, s, path, decl+"|)", "flavor=", "count=")
	checkCallKeywords(t, s, path, decl+"flavor='mint', |)", "count=")
	checkCallKeywords(t, s, path, decl+"|, flavor='mint')", "count=")
}

func TestRuleKeywordEvidence(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	createTestFile(t, root, "MODULE.bazel", "")
	path := filepath.Join(root, "defs.bzl")
	for _, call := range []string{
		"my_rule(1, |)", "my_rule(*args, |)", "my_rule(|, **kw)", "my_rule(flavor=|)",
		"my_rule(name=fl|)", "my_rule(flavor='mint', |)", "my_rule(|, flavor='mint')",
		"my_rule(|, 2)", "my_rule(fl| + value)", "my_rule(_|)", "mod.my_rule(|)",
		"alias=my_rule\nalias(|)", "my_rule=other\nmy_rule(|)", "def f(my_rule):\n    my_rule(|)",
	} {
		checkCallKeywords(t, s, path, ruleDecl+call)
	}
	const use = "my_rule(|)"
	for _, source := range []string{
		"load(':other.bzl','my_rule')\n",
		"rule=other\n" + ruleDecl, "attr=other\n" + ruleDecl,
		"load(':other.bzl','rule')\n" + ruleDecl,
		"load(':other.bzl','attr')\n" + ruleDecl,
		"my_rule=rule(*args,attrs={'flavor':attr.string()})\n",
		"my_rule=rule(_impl,implementation=_impl,attrs={'flavor':attr.string()})\n",
		"my_rule=rule(_impl,attrs={'flavor':attr.string()},parent=other)\n",
		"my_rule=rule(attrs={'flavor':attr.string()})\n",
		"my_rule=rule(implementation=_impl,attrs={'flavor':attr.string()},initializer=change)\n",
		"my_rule=rule(implementation=_impl,attrs={'flavor':attr.string()},**other)\n",
		"my_rule=rule(implementation=_impl,attrs={'flavor':attr.string()},attrs={})\n",
		"my_rule=rule(implementation=_impl,attrs={'flavor':attr.string(),'flavor':attr.int()})\n",
		"my_rule=rule(implementation=_impl,attrs={key:attr.string()})\n",
		"my_rule=rule(implementation=_impl,attrs={'flavor':attr.string() for k in keys})\n",
		"my_rule=rule(implementation=_impl,attrs={'flavor':attr.unknown()})\n",
		"my_rule=rule(implementation=_impl,attrs={'flavor':other.string()})\n",
		"my_rule=rule(implementation=_impl,attrs={'not valid':attr.int()})\n",
		"my_rule=rule(implementation=_impl,attrs={'for':attr.int()})\n",
		"my_rule=rule(implementation=_impl,attrs=FIELDS)\n",
	} {
		checkCallKeywords(t, s, path, source+use)
	}
	checkCallKeywords(t, s, path, ruleDecl+"def f():\n    def my_rule(local): pass\n    my_rule(|)", "local=")
	if got := signatureWith(t, "defs.bzl", ruleDecl+use, false, false, newBundledServer); got != nil {
		t.Fatalf("unexpected signature: %+v", got)
	}
}

func TestRuleKeywordHosts(t *testing.T) {
	s, _ := projectServer(t)
	root := t.TempDir()
	for name, text := range map[string]string{"bazel/MODULE.bazel": "", "buck/.buckconfig": "", "rc/MODULE.bazel": "", "bazel/.bazelversion": "6.6.0\n", "rc/.bazelversion": "10.0.0rc5\n"} {
		createTestFile(t, root, name, text)
	}
	const src = ruleDecl + "my_rule(|)"
	for _, name := range []string{"buck/defs.bzl", "buck/BUCK", "plain.star", "bazel/BUILD", "bazel/MODULE.bazel", "bazel/defs.scl"} {
		checkCallKeywords(t, s, filepath.Join(root, name), src)
	}
	newer := strings.Replace(src, "attr.string()", "attr.label_list_dict()", 1)
	checkCallKeywords(t, s, filepath.Join(root, "bazel/defs.bzl"), newer)
	checkCallKeywords(t, s, filepath.Join(root, "rc/defs.bzl"), newer, "flavor=")
	checkCallKeywords(t, s, filepath.Join(root, "bazel/defs.bzl"), src, "flavor=")
}

func TestRuleKeywordSnapshot(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	s, _ := projectServer(t)
	root := t.TempDir()
	s.rootURI = pathToURI(root)
	createTestFile(t, root, "MODULE.bazel", "")
	path := filepath.Join(root, "defs.bzl")
	const src = ruleDecl + "my_rule(|)"
	stale := func(req *Request) {
		t.Helper()
		result, err := s.Handle(t.Context(), req)
		if e, ok := err.(*ResponseError); !ok || e.Code != CodeContentModified || result != nil {
			t.Fatalf("stale result %v, %v", result, err)
		}
	}
	req := keywordRequest(t, s, path, src)
	checkCallKeywords(t, s, path, strings.Replace(src, "flavor", "taste", 1), "taste=")
	stale(req)
	req = keywordRequest(t, s, path, src)
	createTestFile(t, root, "sky.toml", "[dialect]\ndefault = \"buck2\"\n")
	_, err := lspCall(t, s, "workspace/didChangeWatchedFiles", map[string]any{"changes": []map[string]any{{"uri": pathToURI(filepath.Join(root, "sky.toml")), "type": 2}}})
	must(t, err)
	stale(req)
	checkCallKeywords(t, s, path, src)
}

type recipeRuleProvider struct{ *mockProvider }

func (recipeRuleProvider) Environment(string, filekind.Kind) (builtins.Environment, bool) {
	return builtins.Environment{Names: []string{"make_recipe", "option", "rule", "attr"}, RuleFactory: builtins.RuleFactory{
		Name: "make_recipe", Implementation: "cook", Attributes: "options", Module: "option", PrivatePrefix: "hidden_",
	}}, true
}
func (recipeRuleProvider) Modules(string, filekind.Kind) []builtins.TypeDef {
	return []builtins.TypeDef{{Name: "option", Methods: []builtins.Signature{{Name: "spice"}}}, {Name: "attr", Methods: []builtins.Signature{{Name: "string"}}}}
}
func TestRuleKeywordContract(t *testing.T) {
	s := NewServerWithProvider(nil, recipeRuleProvider{&mockProvider{dialects: []string{"starlark"}}})
	s.initialized = true
	path := filepath.Join(t.TempDir(), "recipe.star")
	checkCallKeywords(t, s, path, "def bake(ctx): pass\ntea=make_recipe(cook=bake,options={'sugar':option.spice(),'hidden_milk':option.spice()})\ntea(|)", "sugar=")
	checkCallKeywords(t, s, path, ruleDecl+"my_rule(|)")
}
