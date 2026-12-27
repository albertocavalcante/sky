package dialects

import (
	"slices"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
)

// The names shared by the three bundled runtime inventories.
var commonMethods = builtins.LiteralMethods{
	List: []string{"append", "clear", "extend", "index", "insert", "pop", "remove"},
	Dict: []string{"clear", "get", "items", "keys", "pop", "popitem", "setdefault", "update", "values"},
	String: []string{
		"capitalize", "count", "elems", "endswith", "find", "format", "index",
		"isalnum", "isalpha", "isdigit", "islower", "isspace", "istitle", "isupper",
		"join", "lower", "lstrip", "partition", "removeprefix", "removesuffix",
		"replace", "rfind", "rindex", "rpartition", "rsplit", "rstrip", "split",
		"splitlines", "startswith", "strip", "title", "upper",
	},
}

// StarlarkList, Dict and StringModule in net/starlark/java/eval have the
// same annotated method names in every pin in bazelReleases, from 6.6.0
// through 10.0.0rc5. No pin read is needed for these names.
var bazelMethods = commonMethods

// Buck2 5dfdf1e344924cf034eeb3ef0352ad3ae6659022 registers codepoints
// in starlark-rust/starlark/src/values/types/string/methods.rs.
var buck2Methods = withStringMethods("codepoints")

// Plain files use the string, list and dict methods of Sky's Go evaluator.
var plainMethods = withStringMethods("codepoint_ords", "codepoints", "elem_ords")

func withStringMethods(names ...string) builtins.LiteralMethods {
	base := commonMethods
	base.String = slices.Concat(base.String, names)
	slices.Sort(base.String)
	return base
}
