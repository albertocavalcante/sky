package checker

import (
	"slices"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func callDiagnostics(t *testing.T, opts Options, src string) []string {
	t.Helper()
	diags, err := New(opts).CheckFile("a.bzl", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range diags {
		if d.Code == "call-arguments" || d.Code == CodeDeprecatedArgument {
			got = append(got, d.Severity.String()+": "+d.Message)
		}
	}
	return got
}

func TestBuiltinCalls(t *testing.T) {
	bazel := OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBzl)
	tests := []struct {
		src  string
		want []string
	}{
		{"len(zz = 1)\n", []string{`error: len: missing required argument "x"`, `error: len: unexpected keyword argument "zz"`}},
		{"len()\n", []string{`error: len: missing required argument "x"`}},
		{"attr.string(zz = 1)\n", []string{`error: attr.string: unexpected keyword argument "zz"`}},
		{"rule()\n", []string{`error: rule: missing required argument "implementation"`}},
		{"rule(zz = 1, **{})\n", []string{`error: rule: unexpected keyword argument "zz"`}},
		{"def f():\n    fail(msg = 'x', attr = 'y')\n", []string{
			`warning: fail: argument "msg" is deprecated; pass it as a positional argument instead`,
			`warning: fail: argument "attr" is deprecated; pass it as a positional argument instead`,
		}},
	}
	for _, tt := range tests {
		if got := callDiagnostics(t, bazel, tt.src); !slices.Equal(got, tt.want) {
			t.Errorf("%q: got %q, want %q", tt.src, got, tt.want)
		}
	}
}

// Nothing is reported where a signature is not certain.
func TestBuiltinCallsSilent(t *testing.T) {
	bazel := OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBzl)
	ok := []string{
		// Expansions can supply what is missing.
		"a = []\nlen(*a)\nrule(*a)\nk = {}\nlen(**k)\nrule(**k)\n",
		// Arguments of every implementation, and positional ones.
		"print(1, 2, sep = '')\nsorted([], key = len, reverse = True)\nmax(1, 2, key = abs)\nmin([1], 2, 3)\n",
		"int('1', 16)\nint('1', base = 16)\nrange(1, 2, 3)\ngetattr(1, 'a', None)\ndict(zz = 1)\nfail('a', 'b', sep = '')\nzip([], [], [])\n",
		"def _impl(ctx):\n    pass\nrule(_impl, attrs = {'a': attr.label(allow_single_file = True, cfg = 'exec')})\nprovider('doc', fields = [])\nattr.string_list(True, False)\nrepository_rule(_impl, remotable = True)\n",
		// The name is not the builtin.
		"def len(zz):\n    return zz\nlen(zz = 1)\n",
		"load(':l.bzl', 'rule', 'attr')\nrule()\nattr.string(zz = 1)\n",
		"def f(print, attr):\n    print(zz = 1)\n    attr.string(zz = 1)\n",
		// A function of a module that is not listed.
		"attr.something_new(zz = 1)\nnative.filegroup(zz = 1)\n",
	}
	for _, src := range ok {
		if got := callDiagnostics(t, bazel, src); len(got) != 0 {
			t.Errorf("%q: got %q", src, got)
		}
	}

	// Only Bazel deprecates the arguments of fail.
	for _, dialect := range []string{"starlark", "buck2"} {
		opts := OptionsFor(predeclared.Provider{}, dialect, filekind.KindBzl)
		if got := callDiagnostics(t, opts, "def f():\n    fail(msg = 'x')\n"); len(got) != 0 {
			t.Errorf("%s: got %q", dialect, got)
		}
	}
	// Another host can have its own core functions.
	opts := OptionsFor(predeclared.Provider{}, "tilt", filekind.KindStarlark)
	if got := callDiagnostics(t, opts, "len(zz = 1)\n"); len(got) != 0 {
		t.Errorf("tilt: got %q", got)
	}
	// A host or --predeclared that replaces a name replaces its signatures.
	replaced := bazel.WithEnvironment(builtins.Environment{Names: []string{"len", "rule", "attr"}})
	if got := callDiagnostics(t, replaced, "len(zz = 1)\nrule()\nattr.string(zz = 1)\n"); len(got) != 0 {
		t.Errorf("replaced: got %q", got)
	}
	// BUILD files have neither rule nor attr.
	build := OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBUILD)
	if got := callDiagnostics(t, build, "rule()\n"); len(got) != 0 {
		t.Errorf("BUILD: got %q", got)
	}
}
