package hirhost

import (
	"slices"
	"testing"

	hir "github.com/albertocavalcante/starlark-hir-go"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func TestOf(t *testing.T) {
	plain := Of(builtins.Environment{})
	if !slices.Equal(plain.Names, builtins.CoreNames()) {
		t.Errorf("names of plain Starlark = %v", plain.Names)
	}
	if plain.Openness != hir.Closed || plain.GlobalReassign || plain.RebindGlobals || plain.LoadBindsGlobally {
		t.Errorf("plain Starlark = %+v", plain)
	}

	env := builtins.Environment{Names: []string{"service"}, MissingCore: []string{"set", "bytes"}}
	names := Of(env).Names
	for name, want := range map[string]bool{"service": true, "len": true, "None": true, "set": false, "bytes": false} {
		if slices.Contains(names, name) != want {
			t.Errorf("host has %s = %v, want %v", name, !want, want)
		}
	}
	if len(env.Names) != 1 || !slices.Contains(builtins.CoreNames(), "set") {
		t.Error("Of changed its input")
	}
}

func TestOfOptions(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  builtins.Environment
		want hir.Host
	}{
		{"callees", builtins.Environment{Openness: builtins.OpenCallees}, hir.Host{Openness: hir.OpenCallees}},
		{"open", builtins.Environment{Openness: builtins.Open}, hir.Host{Openness: hir.Open}},
		{"reassign", builtins.Environment{GlobalReassign: true}, hir.Host{GlobalReassign: true}},
		{"rebind", builtins.Environment{RebindGlobals: true}, hir.Host{RebindGlobals: true}},
		{"load", builtins.Environment{LoadBindsGlobally: true}, hir.Host{LoadBindsGlobally: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Of(tc.env)
			if got.Openness != tc.want.Openness || got.GlobalReassign != tc.want.GlobalReassign ||
				got.RebindGlobals != tc.want.RebindGlobals || got.LoadBindsGlobally != tc.want.LoadBindsGlobally {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestFor(t *testing.T) {
	bazel := For(predeclared.Provider{}, "bazel", filekind.KindBUILD)
	if !bazel.GlobalReassign || !bazel.LoadBindsGlobally || bazel.Openness != hir.OpenCallees ||
		!slices.Contains(bazel.Names, "cc_library") || slices.Contains(bazel.Names, "bytes") {
		t.Errorf("Bazel BUILD file = %+v", bazel)
	}
	buck2 := For(predeclared.Provider{}, "buck2", filekind.KindBUCK)
	if buck2.GlobalReassign || !buck2.RebindGlobals || !slices.Contains(buck2.Names, "bytes") {
		t.Errorf("BUCK file = %+v", buck2)
	}
	for name, host := range map[string]hir.Host{
		"no provider":     For(nil, "bazel", filekind.KindBUILD),
		"unknown dialect": For(predeclared.Provider{}, "deploy", filekind.KindStarlark),
	} {
		if !slices.Equal(host.Names, builtins.CoreNames()) || host.GlobalReassign {
			t.Errorf("%s: %+v, want plain Starlark", name, host)
		}
	}
}
