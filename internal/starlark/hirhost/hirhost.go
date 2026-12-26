// Package hirhost describes the hosts that Sky knows to starlark-hir-go, the
// semantic model that says what a name in a file refers to.
package hirhost

import (
	"slices"

	hir "github.com/albertocavalcante/starlark-hir-go"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// For returns the host of the files of a dialect and kind. Without an environment
// from p, which can be nil, it is plain Starlark, as in skycheck.
func For(p builtins.EnvironmentProvider, dialect string, kind filekind.Kind) hir.Host {
	var env builtins.Environment
	if p != nil {
		if known, ok := p.Environment(dialect, kind); ok {
			env = known
		}
	}
	return Of(env)
}

// Of returns the host that has the environment env. An environment lists only the
// names that the host adds, so those of core Starlark that it has come first.
func Of(env builtins.Environment) hir.Host {
	core := slices.DeleteFunc(builtins.CoreNames(), func(name string) bool {
		return slices.Contains(env.MissingCore, name)
	})
	return hir.Host{
		Names:             append(core, env.Names...),
		Openness:          openness(env.Openness),
		GlobalReassign:    env.GlobalReassign,
		RebindGlobals:     env.RebindGlobals,
		LoadBindsGlobally: env.LoadBindsGlobally,
	}
}

func openness(o builtins.Openness) hir.Openness {
	switch o {
	case builtins.Closed:
		return hir.Closed
	case builtins.OpenCallees:
		return hir.OpenCallees
	}
	return hir.Open
}
