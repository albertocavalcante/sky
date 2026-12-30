package dialects

import (
	"slices"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// The bundled provider reports the predeclared environments, so a tool that
// already holds it can check names without another source.
func TestProviderReportsEnvironments(t *testing.T) {
	ep, ok := NewProvider().(builtins.EnvironmentProvider)
	if !ok {
		t.Fatal("bundled provider does not implement builtins.EnvironmentProvider")
	}
	env, known := ep.Environment("bazel", filekind.KindBUILD)
	if !known || env.Openness != builtins.OpenCallees || !slices.Contains(env.Names, "glob") || !slices.Contains(env.Names, "cc_library") {
		t.Errorf("Environment(bazel, BUILD) = %v, %v; want callees-open with glob and cc_library", env.Openness, known)
	}
	if _, known := ep.Environment("tilt", filekind.KindStarlark); known {
		t.Error("Environment(tilt, starlark) is known; want unknown")
	}
}

func TestSclBuiltinsAreClosed(t *testing.T) {
	p := NewProvider()
	env, ok := p.(builtins.EnvironmentProvider).Environment("bazel", filekind.KindScl)
	if !ok || env.Openness != builtins.Closed || !slices.Equal(env.Names, []string{"struct", "visibility"}) {
		t.Fatalf("scl environment = %+v, %v", env, ok)
	}
	data, err := p.Builtins("bazel", filekind.KindScl)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"struct", "visibility", "len"} {
		if !slices.ContainsFunc(data.Functions, func(f builtins.Signature) bool { return f.Name == name }) {
			t.Errorf("missing %s", name)
		}
	}
	if slices.ContainsFunc(data.Functions, func(f builtins.Signature) bool { return f.Name == "rule" }) {
		t.Error("scl builtins expose rule")
	}
	if modules := p.(builtins.ModuleProvider).Modules("bazel", filekind.KindScl); len(modules) != 0 {
		t.Errorf("scl exposes modules: %+v", modules)
	}
}

func TestBuck2CoreAndModuleIsolation(t *testing.T) {
	p := NewProvider()
	data, err := p.Builtins("buck2", filekind.KindBUCK)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"len", "print"} {
		if !slices.ContainsFunc(data.Functions, func(fn builtins.Signature) bool { return fn.Name == name && fn.Doc != "" }) {
			t.Errorf("missing Buck2 core hover for %s", name)
		}
	}
	modules := p.(builtins.ModuleProvider)
	first := modules.Modules("buck2", filekind.KindBUCK)
	if len(first) == 0 || first[0].Name != "json" || len(first[0].Methods) == 0 || first[0].Methods[0].Name != "decode" {
		t.Fatalf("unexpected buck2 modules: %+v", first)
	}
	// ModuleProvider documents read-only slices; Clone isolates mutations.
	cloned := (builtins.Builtins{Types: first}).Clone().Types
	cloned[0].Name = "mutated"
	cloned[0].Methods[0].Name = "mutated"
	second := modules.Modules("buck2", filekind.KindBUCK)
	if second[0].Name != "json" || second[0].Methods[0].Name != "decode" {
		t.Fatalf("module mutation leaked: %+v", second[0])
	}
}

func TestRepoVendorProviderAndEnvironments(t *testing.T) {
	provider := NewProvider()
	envProvider := provider.(builtins.EnvironmentProvider)
	for _, tc := range []struct {
		kind            filekind.Kind
		want, forbidden string
	}{{filekind.Kind("REPO"), "repo", "pin"}, {filekind.Kind("VENDOR"), "pin", "repo"}} {
		env, ok := envProvider.Environment("bazel", tc.kind)
		if !ok || !slices.Contains(env.Names, tc.want) || slices.Contains(env.Names, tc.forbidden) {
			t.Errorf("environment %s: %+v", tc.kind, env)
		}
		data, err := provider.Builtins("bazel", tc.kind)
		if err != nil {
			t.Errorf("builtins %s: %v", tc.kind, err)
			continue
		}
		if !slices.ContainsFunc(data.Functions, func(s builtins.Signature) bool { return s.Name == tc.want }) {
			t.Errorf("missing %s: %+v", tc.want, data)
		}
	}
	if _, ok := envProvider.Environment("bazel", filekind.KindStarlark); ok {
		t.Error("generic Starlark is not a Bazel REPO/VENDOR kind")
	}
}

func TestRepoVendorBuiltinsAcceptMixedCaseDialect(t *testing.T) {
	provider := NewProvider()
	for _, tc := range []struct {
		kind filekind.Kind
		name string
	}{{filekind.KindREPO, "repo"}, {filekind.KindVENDOR, "pin"}} {
		data, err := provider.Builtins("BAZEL", tc.kind)
		if err != nil || !slices.ContainsFunc(data.Functions, func(fn builtins.Signature) bool { return fn.Name == tc.name }) {
			t.Errorf("%s: %+v, %v", tc.kind, data, err)
		}
	}
}

func TestRepositoryMarkers(t *testing.T) {
	p, ok := NewProvider().(builtins.RepositoryProvider)
	if !ok {
		t.Fatal("bundled provider does not implement builtins.RepositoryProvider")
	}
	want := []string{"MODULE.bazel", "REPO.bazel", "WORKSPACE", "WORKSPACE.bazel"}
	if got := slices.Sorted(slices.Values(p.RepositoryMarkers("bazel"))); !slices.Equal(got, want) {
		t.Errorf("RepositoryMarkers(bazel) = %v, want %v", got, want)
	}
	for _, dialect := range []string{"buck2", "starlark", "tilt", ""} {
		if got := p.RepositoryMarkers(dialect); len(got) != 0 {
			t.Errorf("RepositoryMarkers(%q) = %v, want none", dialect, got)
		}
	}
}
