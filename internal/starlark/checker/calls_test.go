package checker

import (
	"slices"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"go.starlark.net/syntax"
)

func TestKnownCalls(t *testing.T) {
	bazel := OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBzl)
	rebind := DefaultOptions()
	rebind.FileOptions = &syntax.FileOptions{GlobalReassign: true}
	other := DefaultOptions()
	other.Predeclared["depset"] = true
	for _, tt := range []struct {
		name  string
		opts  Options
		src   string
		lines []int32
	}{
		{"unused functions", bazel, `def wrapper(**kw):
    base(attrs = {}, fragments = [], **kw)
def base():
    builder()
def builder(implementation):
    pass
`, []int32{2, 2, 4}},
		{"host", bazel, `depset(items = [])
depset([], "default", transitive = [])
depset([], "default", [])
`, []int32{1, 3}},
		{"other host", other, "depset(items = [])", nil},
		{"shadowing", bazel, `def f(x):
    pass
def g(f, depset):
    f()
    depset(items = [])
[f() for f in []]
f()
`, []int32{7}},
		{"load shadows host", bazel, "load(\":a.bzl\", \"depset\")\ndepset(items = [])", nil},
		{"rebound", rebind, "def f(x): pass\nf()\nf, y = [None, None]\nf()", nil},
		{"nested", DefaultOptions(), "def outer():\n    def inner(x): pass\n    inner()", []int32{3}},
		{"expansion", bazel, "def f(x): pass\ndef caller(*args, **kwargs):\n    f(*args, **kwargs)", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := nameDiagnostics(t, tt.opts, tt.src)
			var want []codeAt
			for _, line := range tt.lines {
				want = append(want, codeAt{line, "call-arguments", SeverityError})
			}
			if !slices.Equal(got, want) {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
}

func TestHostCallSignatures(t *testing.T) {
	provider := fakeProvider{known: true, env: builtins.Environment{
		Names: []string{"render"},
		Signatures: map[string]builtins.Signature{
			"render": {Name: "render", Params: []builtins.Param{{Name: "path", Required: true}}},
		},
	}}
	opts := OptionsFor(provider, "example", filekind.KindStarlark)
	overridden := opts.WithEnvironment(builtins.Environment{Names: []string{"render"}})
	if got := nameDiagnostics(t, overridden, "render()"); len(got) != 0 {
		t.Errorf("inherited a signature for a replacement binding: %v", got)
	}
	if got := nameDiagnostics(t, opts, "render()"); !slices.Equal(got, []codeAt{{1, "call-arguments", SeverityError}}) {
		t.Errorf("original host signature lost: %v", got)
	}
}

func TestIntentionallyFailingCalls(t *testing.T) {
	opts := DefaultOptions()
	opts.Predeclared["assert"] = true
	if got := nameDiagnostics(t, opts, "def f(x): pass\nassert.fails(lambda: f())"); len(got) != 0 {
		t.Errorf("expected failure reported as a bug: %v", got)
	}
}
