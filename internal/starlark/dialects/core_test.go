package dialects

import (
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
	for _, kind := range []filekind.Kind{filekind.KindBUILD, filekind.KindBzl, filekind.KindMODULE, filekind.KindWORKSPACE} {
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
				if seen[name] && name != "dict" && name != "list" {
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
	// Buck2 has no bundled documentation and keeps reporting that.
	if _, err := p.Builtins("buck2", filekind.KindBUCK); err == nil {
		t.Error("buck2 BUCK unexpectedly has builtins")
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
