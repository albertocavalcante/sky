package dialects

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func names(b builtins.Builtins) []string {
	var out []string
	for _, f := range b.Functions {
		out = append(out, f.Name)
	}
	for _, g := range b.Globals {
		out = append(out, g.Name)
	}
	for _, t := range b.Types {
		out = append(out, t.Name)
	}
	return out
}

var bazelKinds = []filekind.Kind{
	filekind.KindBUILD, filekind.KindBzl, filekind.KindMODULE, filekind.KindWORKSPACE,
	filekind.KindScl, filekind.KindREPO, filekind.KindVENDOR,
}

// Every function Bazel documents for all files is offered in each kind.
// https://bazel.build/rules/lib/globals/all
func TestBazelKindsOfferEveryDocumentedGlobal(t *testing.T) {
	want := strings.Fields(`abs all any bool dict dir enumerate fail float getattr hasattr hash int len
		list max min print range repr reversed set sorted str tuple type zip`)
	for _, kind := range bazelKinds {
		got, err := NewProvider().Builtins("bazel", kind)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range want {
			if !slices.Contains(names(got), name) {
				t.Errorf("%s lacks %s", kind, name)
			}
		}
	}
}

func TestBazelModulesAreNotAlsoGlobals(t *testing.T) {
	got, err := NewProvider().Builtins("bazel", filekind.KindBzl)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(names(got), "json") {
		t.Error("json is offered as a global and as a module")
	}
}

func TestBazelKindsIncludeCoreBuiltins(t *testing.T) {
	p := NewProvider()
	for _, kind := range bazelKinds {
		t.Run(string(kind), func(t *testing.T) {
			got, err := p.Builtins("bazel", kind)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"len", "sorted", "print", "True", "None"} {
				if !slices.Contains(names(got), want) {
					t.Errorf("missing core %s", want)
				}
			}
			seen := map[string]bool{}
			for _, name := range names(got) {
				// .scl keeps the core types, which repeat dict and list.
				if seen[name] && kind != filekind.KindScl {
					t.Errorf("%s listed twice", name)
				}
				seen[name] = true
			}
			// The core set carries its documentation and parameters.
			i := slices.IndexFunc(got.Functions, func(f builtins.Signature) bool { return f.Name == "len" })
			if i < 0 || got.Functions[i].Doc == "" || len(got.Functions[i].Params) == 0 {
				t.Error("len lacks documentation or parameters")
			}
		})
	}
}

func TestBzlPredeclaredNamesAreOffered(t *testing.T) {
	got, err := NewProvider().Builtins("bazel", filekind.KindBzl)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"rule", "depset", "select", "provider"} {
		if !slices.Contains(names(got), want) {
			t.Errorf("missing %s", want)
		}
	}
	// skycheck knows these, but completion must not suggest them.
	for _, internal := range []string{"proto_common_do_not_use", "py_internal"} {
		if slices.Contains(names(got), internal) {
			t.Errorf("%s is offered", internal)
		}
	}
}

func TestBazelAPIMetadata(t *testing.T) {
	p := NewProvider()
	module, err := p.Builtins("bazel", filekind.KindMODULE)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"flag_alias", "use_extension", "bazel_dep"} {
		i := slices.IndexFunc(module.Functions, func(f builtins.Signature) bool { return f.Name == name })
		if i < 0 || module.Functions[i].Doc == "" || len(module.Functions[i].Params) == 0 {
			t.Errorf("missing module API for %s", name)
		} else if name == "bazel_dep" && !slices.ContainsFunc(module.Functions[i].Params, func(p builtins.Param) bool {
			return p.Name == "repo_name" && p.Type == "string | None" && !p.Required
		}) {
			t.Error("bazel_dep must accept None for repo_name")
		}
	}
	modules := p.(builtins.ModuleProvider)
	for _, kind := range bazelKinds {
		found := false
		for _, m := range modules.Modules("bazel", kind) {
			if m.Name == "attr" {
				found = true
				if !slices.ContainsFunc(m.Methods, func(f builtins.Signature) bool {
					return f.Name == "label_list_dict" && f.Doc != "" && len(f.Params) > 0
				}) {
					t.Error("missing attr.label_list_dict metadata")
				}
			}
		}
		if found != (kind == filekind.KindBzl) {
			t.Errorf("attr in %s = %v", kind, found)
		}
	}
}

func TestBazelHostDocumentationWinsOverCore(t *testing.T) {
	got, err := NewProvider().Builtins("bazel", filekind.KindBUILD)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(got.Functions, func(f builtins.Signature) bool { return f.Name == "cc_library" && len(f.Params) > 0 }) {
		t.Error("BUILD lost documented cc_library")
	}
}

func TestOtherDialectsKeepTheirBuiltins(t *testing.T) {
	p := NewProvider()
	plain, err := p.Builtins("starlark", filekind.KindStarlark)
	if err != nil || slices.Contains(names(plain), "select") || !slices.Contains(names(plain), "len") {
		t.Errorf("plain Starlark = %v, %v", names(plain), err)
	}
	for _, tc := range []struct {
		dialect string
		kind    filekind.Kind
	}{{"buck2", filekind.KindBUCK}, {"buck2", filekind.KindBzlBuck}, {"starlark", filekind.KindBUILD}} {
		got, err := p.Builtins(tc.dialect, tc.kind)
		if err != nil || !slices.Contains(names(got), "len") || slices.Contains(names(got), "select") ||
			slices.Contains(names(got), "bytes") != (tc.dialect == "buck2") {
			t.Errorf("%s %s = %v, %v", tc.dialect, tc.kind, names(got), err)
		}
	}
}

// starlark-rust's fail takes only positional values, and the key and reverse
// arguments of its sorted are keyword-only.
func TestBuck2SignaturesMatchStarlarkRust(t *testing.T) {
	for _, kind := range []filekind.Kind{filekind.KindBUCK, filekind.KindBzlBuck} {
		got, err := NewProvider().Builtins("buck2", kind)
		if err != nil {
			t.Fatal(err)
		}
		found := 0
		for _, fn := range got.Functions {
			switch fn.Name {
			case "fail":
				found++
				if params := paramNames(fn); !slices.Equal(params, []string{"args"}) || !fn.Params[0].Variadic {
					t.Errorf("%s fail params = %+v", kind, fn.Params)
				}
			case "sorted":
				found++
				if !strings.Contains(fn.Doc, "keyword-only") {
					t.Errorf("%s sorted doc does not say reverse is keyword-only: %q", kind, fn.Doc)
				}
			}
		}
		if found != 2 {
			t.Errorf("%s: found %d of fail and sorted", kind, found)
		}
	}
}

// notInBazel are core Starlark functions that Bazel does not predeclare.
// https://bazel.build/rules/lib/globals/all
var notInBazel = []string{"bytes", "chr", "ord"}

func TestBazelKindsOmitGlobalsBazelLacks(t *testing.T) {
	p := NewProvider().(provider)
	for _, kind := range []filekind.Kind{filekind.KindBUILD, filekind.KindBzl, filekind.KindMODULE, filekind.KindWORKSPACE, filekind.KindScl, filekind.KindREPO, filekind.KindVENDOR} {
		t.Run(string(kind), func(t *testing.T) {
			got, err := p.Builtins("bazel", kind)
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range notInBazel {
				if slices.Contains(names(got), name) {
					t.Errorf("%s offers %s, which Bazel does not have", kind, name)
				}
			}
		})
	}
	for _, name := range notInBazel {
		if hover := p.HoverFallback("bazel", filekind.KindBzl, name); len(names(hover)) != 0 {
			t.Errorf("hover offers %s", name)
		}
	}
	plain, err := p.Builtins("starlark", filekind.KindStarlark)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range notInBazel {
		if !slices.Contains(names(plain), name) {
			t.Errorf("plain Starlark lost %s", name)
		}
	}
}

func bazelFunction(t *testing.T, kind filekind.Kind, name string) builtins.Signature {
	t.Helper()
	got, err := NewProvider().Builtins("bazel", kind)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range got.Functions {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("no function %s", name)
	return builtins.Signature{}
}

func paramNames(f builtins.Signature) []string {
	var out []string
	for _, p := range f.Params {
		out = append(out, p.Name)
	}
	return out
}

func TestBazelSignaturesMatchDocumentation(t *testing.T) {
	// https://bazel.build/rules/lib/globals/all
	for _, kind := range bazelKinds {
		t.Run(string(kind), func(t *testing.T) {
			fail := bazelFunction(t, kind, "fail")
			if got, want := paramNames(fail), []string{"args", "msg", "attr", "sep", "stack_trace"}; !slices.Equal(got, want) {
				t.Errorf("fail params = %v, want %v", got, want)
			} else if !fail.Params[0].Variadic {
				t.Error("fail args is not variadic")
			}
			hash := bazelFunction(t, kind, "hash")
			if len(hash.Params) != 1 || hash.Params[0].Type != "string" {
				t.Errorf("hash params = %+v, want one string", hash.Params)
			}
			if doc := bazelFunction(t, kind, "sorted").Doc; !strings.Contains(doc, "keyword-only") {
				t.Errorf("sorted doc does not say reverse is keyword-only: %q", doc)
			}
		})
	}
	// The cached core data keeps its own signatures.
	plain, _ := NewProvider().Builtins("starlark", filekind.KindStarlark)
	for _, f := range plain.Functions {
		if f.Name == "hash" && f.Params[0].Type != "string | bytes" {
			t.Error("hash adaptation leaked into plain Starlark")
		}
	}
}

type errProvider struct {
	builtins.Provider
	err error
}

func (e errProvider) Builtins(string, filekind.Kind) (builtins.Builtins, error) {
	return builtins.Builtins{}, e.err
}

func TestBazelSclPropagatesCoreError(t *testing.T) {
	want := errors.New("core load failed")
	p := provider{ChainProvider: builtins.NewChainProvider(errProvider{err: want})}
	if _, err := p.Builtins("bazel", filekind.KindScl); !errors.Is(err, want) {
		t.Fatalf("Builtins(bazel, KindScl) err = %v, want %v", err, want)
	}
}
