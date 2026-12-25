package dialects

import (
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/repository"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// bazelGlobalFunctions are the core functions Bazel predeclares in every file
// it evaluates, and the only core functions its dialects offer.
// https://bazel.build/rules/lib/globals/all
var bazelGlobalFunctions = map[string]bool{
	"abs": true, "all": true, "any": true, "bool": true, "dict": true, "dir": true,
	"enumerate": true, "fail": true, "float": true, "getattr": true, "hasattr": true,
	"hash": true, "int": true, "len": true, "list": true, "max": true, "min": true,
	"print": true, "range": true, "repr": true, "reversed": true, "set": true,
	"sorted": true, "str": true, "tuple": true, "type": true, "zip": true,
}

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
		if !bazelGlobalFunctions[word] {
			return builtins.Builtins{}
		}
		fn = adaptBazelCore(fn)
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
	case "fail":
		fn.Params = []builtins.Param{
			{Name: "args", Variadic: true},
			{Name: "msg", Type: "string | None", Default: "None"},
			{Name: "attr", Type: "string | None", Default: "None"},
			{Name: "sep", Type: "string", Default: `" "`},
			{Name: "stack_trace", Type: "bool", Default: "True"},
		}
	case "hash":
		fn.Params = []builtins.Param{{Name: "value", Type: "string", Required: true}}
		fn.Doc = "Returns a deterministic hash of a string, as Java's String.hashCode() computes it."
	case "sorted":
		// The data model has no keyword-only marker, so say it in the text.
		fn.Doc += ". The reverse parameter is keyword-only."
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

// RepositoryMarkers implements builtins.RepositoryProvider.
func (provider) RepositoryMarkers(dialect string) []string {
	return repository.Markers(dialect)
}

// PackageFiles implements builtins.PackageProvider.
func (provider) PackageFiles(dialect string) []string {
	return repository.PackageFiles(dialect)
}
