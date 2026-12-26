package builtins

import "slices"

// The names of core Starlark, as go.starlark.net has them. A host can lack some:
// see [Environment.MissingCore].
var (
	coreConstants = []string{"False", "None", "True"}
	coreFunctions = []string{
		"abs", "all", "any", "bool", "bytes", "chr", "dict", "dir", "enumerate",
		"fail", "float", "getattr", "hasattr", "hash", "int", "len", "list", "max",
		"min", "ord", "print", "range", "repr", "reversed", "set", "sorted", "str",
		"tuple", "type", "zip",
	}
)

// CoreNames returns the constants and functions of core Starlark. The caller owns
// the slice.
func CoreNames() []string { return slices.Concat(coreConstants, coreFunctions) }

// IsCoreConstant reports whether name is a constant of core Starlark, such as None.
func IsCoreConstant(name string) bool { return slices.Contains(coreConstants, name) }

// IsCoreFunction reports whether name is a function of core Starlark, such as len.
func IsCoreFunction(name string) bool {
	_, found := slices.BinarySearch(coreFunctions, name)
	return found
}
