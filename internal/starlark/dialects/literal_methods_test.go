package dialects

import (
	"slices"
	"testing"

	"go.starlark.net/starlark"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// Use the evaluator's actual attributes as a drift check without running a script.
func TestPlainLiteralMethods(t *testing.T) {
	p := NewProvider().(builtins.EnvironmentProvider)
	env, ok := p.Environment("starlark", filekind.KindStarlark)
	if !ok {
		t.Fatal("missing plain Starlark environment")
	}
	for _, tc := range []struct {
		value starlark.HasAttrs
		names []string
	}{
		{starlark.String(""), env.LiteralMethods.String},
		{starlark.NewList(nil), env.LiteralMethods.List},
		{starlark.NewDict(0), env.LiteralMethods.Dict},
	} {
		want := tc.value.AttrNames()
		slices.Sort(want)
		if !slices.Equal(tc.names, want) {
			t.Errorf("%s methods %v, want %v", tc.value.Type(), tc.names, want)
		}
	}
	// The generic dialect is also used by Please BUILD files.
	other, _ := p.Environment("starlark", filekind.KindBUILD)
	if len(other.LiteralMethods.String) != 0 {
		t.Error("plain string methods leaked into Please")
	}
}
