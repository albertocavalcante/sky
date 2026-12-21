package dialects

import (
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// bazelCoreHover adapts standard declarations for documentation only.
func bazelCoreHover(provider builtins.Provider, word string) builtins.Builtins {
	core, err := provider.Builtins("starlark", filekind.KindStarlark)
	if err != nil {
		return builtins.Builtins{}
	}
	// Only expose global names documented for all Bazel files.
	// https://bazel.build/rules/lib/globals/all
	for _, fn := range core.Functions {
		if fn.Name != word {
			continue
		}
		switch word {
		case "abs", "bool", "len", "str", "dict", "list", "print", "range":
			fn = adaptBazelCore(fn)
		default:
			return builtins.Builtins{}
		}
		return builtins.Builtins{Functions: []builtins.Signature{fn}}
	}
	for _, g := range core.Globals {
		if g.Name == word && (word == "True" || word == "False" || word == "None") {
			return builtins.Builtins{Globals: []builtins.Field{g}}
		}
	}
	return builtins.Builtins{}
}

// adaptBazelCore describes a core function as Bazel documents it. It changes
// a copy, never the provider's cached parameters.
func adaptBazelCore(fn builtins.Signature) builtins.Signature {
	switch fn.Name {
	case "dict":
		fn.Params = []builtins.Param{{Name: "pairs", Default: "[]"}, {Name: "kwargs", KWArgs: true}}
	case "list":
		fn.Params = []builtins.Param{{Name: "x", Default: "[]"}}
	case "print":
		fn.Doc = "Prints a debug message during Bazel evaluation."
	case "range":
		fn.Params = []builtins.Param{{Name: "start_or_stop"}, {Name: "stop", Default: "unbound"}, {Name: "step", Default: "1"}}
		fn.ReturnType = "sequence"
	}
	return fn
}
