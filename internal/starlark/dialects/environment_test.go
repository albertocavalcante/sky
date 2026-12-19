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
