package builtins

import "strings"

// ParseSignature makes a signature for checking calls from the names of the
// parameters, separated by spaces. A leading "!" marks a required one. Such a
// signature does not say how many positional arguments the function takes,
// or their types, so it ends with a variadic parameter that takes any number.
func ParseSignature(name, params string) Signature {
	sig := Signature{Name: name}
	for param := range strings.FieldsSeq(params) {
		param, required := strings.CutPrefix(param, "!")
		sig.Params = append(sig.Params, Param{Name: param, Required: required})
	}
	sig.Params = append(sig.Params, Param{Name: "args", Variadic: true})
	return sig
}

// coreCalls holds the parameters of core functions. The names are all those of
// go.starlark.net (starlark/library.go), of Bazel 6 to 9 (MethodLibrary.java)
// and of starlark-rust, which Buck2 uses; a parameter is required only if all
// of them require it. Sources:
// https://github.com/google/starlark-go/blob/master/starlark/library.go
// https://github.com/bazelbuild/bazel/blob/9.0.0/src/main/java/net/starlark/java/eval/MethodLibrary.java
// https://github.com/facebook/starlark-rust/tree/main/starlark/src
//
// dict is missing, since it takes any keyword.
var coreCalls = map[string]string{
	"abs": "!x", "all": "!elements", "any": "!elements", "bool": "x",
	"bytes": "x", "chr": "!i", "dir": "!x", "enumerate": "!list start",
	"fail": "msg attr sep stack_trace", "float": "x", "getattr": "!x !name default",
	"hasattr": "!x !name", "hash": "!value", "int": "x base", "len": "!x",
	"list": "x", "max": "key", "min": "key", "ord": "!c", "print": "sep",
	"range": "!start_or_stop stop stop_or_none step", "repr": "!x",
	"reversed": "!sequence", "set": "elements", "sorted": "!iterable key reverse",
	"str": "!x", "tuple": "x", "type": "!x", "zip": "",
}

// CoreSignature returns the signature of a core function in a dialect. It
// reports false for a dialect other than "starlark", "bazel" and "buck2",
// since another host may have its own version of a core function.
func CoreSignature(dialect, name string) (Signature, bool) {
	switch dialect {
	case "", "starlark", "bazel", "buck2":
	default:
		return Signature{}, false
	}
	params, ok := coreCalls[name]
	if !ok {
		return Signature{}, false
	}
	sig := ParseSignature(name, params)
	if dialect == "bazel" && name == "fail" {
		// MethodLibrary.java of Bazel marks both as deprecated.
		for i := range sig.Params {
			if p := &sig.Params[i]; p.Name == "msg" || p.Name == "attr" {
				p.Deprecated = "pass it as a positional argument instead"
			}
		}
	}
	return sig, true
}
