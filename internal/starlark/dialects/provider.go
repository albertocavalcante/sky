// Package dialects composes the builtin sources shipped with Sky.
package dialects

import (
	"errors"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/builtins/loader"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// NewProvider combines dialect metadata and core documentation.
func NewProvider() builtins.Provider {
	return provider{ChainProvider: builtins.NewChainProvider(loader.NewProtoProvider(), loader.NewJSONProvider())}
}

type provider struct {
	*builtins.ChainProvider
	root string
}

// ForProject returns a copy. Only the embedded data cache is shared.
func (p provider) ForProject(root string) builtins.Provider {
	p.root = root
	return p
}

// Builtins returns the names a file of the given kind can use.
func (p provider) Builtins(dialect string, kind filekind.Kind) (builtins.Builtins, error) {
	if strings.EqualFold(dialect, "bazel") && kind == filekind.KindScl {
		// Reuse Bazel's documented signatures, but do not expose .bzl-only
		// globals to editor features in an .scl file.
		source, _ := p.ChainProvider.Builtins("bazel", filekind.KindBzl)
		env, _ := (predeclared.Provider{}).Environment("bazel", kind)
		result, err := p.bazelCore()
		for _, name := range env.Names {
			found := false
			for _, fn := range source.Functions {
				if fn.Name == name {
					result.Functions = append(result.Functions, fn)
					found = true
					break
				}
			}
			if !found {
				result.Functions = append(result.Functions, builtins.Signature{Name: name})
			}
		}
		return result, err
	}
	if strings.EqualFold(dialect, "bazel") && (kind == filekind.KindREPO || kind == filekind.KindVENDOR) {
		env, _ := (predeclared.Provider{}).Environment("bazel", kind)
		result, err := p.bazelCore()
		// The core types repeat dict and list, and string is not a global.
		result.Types = nil
		for _, name := range env.Names {
			result.Functions = append(result.Functions, builtins.Signature{Name: name})
		}
		return result, err
	}
	if strings.EqualFold(dialect, "bazel") && bazelCoreKinds[kind] {
		return p.withCore(kind)
	}
	if p.UsesNativeCatalog(dialect, kind) {
		return p.buck2Core()
	}
	// The classifier gives Please's .plz files the generic dialect.
	if strings.EqualFold(dialect, "starlark") && kind == filekind.KindBUILD {
		return p.pleaseCore()
	}
	return p.ChainProvider.Builtins(dialect, kind)
}

// bazelCore returns the core Starlark declarations as Bazel predeclares them.
func (p provider) bazelCore() (builtins.Builtins, error) {
	core, err := p.ChainProvider.Builtins("starlark", filekind.KindStarlark)
	if err != nil {
		return builtins.Builtins{}, err
	}
	var functions []builtins.Signature
	for _, fn := range core.Functions {
		if bazelGlobalFunctions[fn.Name] {
			functions = append(functions, adaptBazelCore(fn))
		}
	}
	core.Functions = functions
	return core, nil
}

// bazelCoreKinds are the Bazel files whose core builtins are layered under
// bundled host documentation by withCore.
var bazelCoreKinds = map[filekind.Kind]bool{
	filekind.KindBUILD:     true,
	filekind.KindBzl:       true,
	filekind.KindMODULE:    true,
	filekind.KindWORKSPACE: true,
}

// withCore composes the bundled Bazel documentation for kind, then the names
// the host predeclares without documentation, then the core Starlark
// builtins. Earlier sources win, so documented host signatures are kept.
// Missing generated host data is tolerated because the other layers still
// describe the file; any other load failure is reported.
func (p provider) withCore(kind filekind.Kind) (builtins.Builtins, error) {
	result, err := p.ChainProvider.Builtins("bazel", kind)
	if err != nil && !errors.Is(err, loader.ErrEmptyData) {
		return builtins.Builtins{}, err
	}
	core, err := p.bazelCore()
	if err != nil {
		return builtins.Builtins{}, err
	}
	known := map[string]bool{}
	note := func(b builtins.Builtins) {
		for _, f := range b.Functions {
			known[f.Name] = true
		}
		for _, t := range b.Types {
			known[t.Name] = true
		}
		for _, g := range b.Globals {
			known[g.Name] = true
		}
	}
	note(result)
	// The proto stores attr's methods on a type. Offer it once, as a
	// module, so completion never inserts a constructor call for attr.
	if kind == filekind.KindBzl {
		result.Types = slices.DeleteFunc(result.Types, func(t builtins.TypeDef) bool { return t.Name == "attr" })
	}
	// Modules are offered separately, see Modules.
	for _, m := range bundledModules {
		known[m.Name] = true
	}
	// These exist, but new code should not use them: do not offer them.
	known["proto_common_do_not_use"], known["py_internal"] = true, true
	env, _ := (predeclared.Provider{}).Environment("bazel", kind)
	for _, name := range env.Names {
		if !known[name] {
			known[name] = true
			result.Globals = append(result.Globals, builtins.Field{Name: name})
		}
	}
	for _, fn := range core.Functions {
		if !known[fn.Name] {
			result.Functions = append(result.Functions, fn)
		}
	}
	for _, g := range core.Globals {
		if !known[g.Name] {
			result.Globals = append(result.Globals, g)
		}
	}
	// Apply release differences last so the predeclared names above cannot
	// restore a function that the project pin excludes.
	if kind == filekind.KindMODULE {
		p.bazelPin().adjustModule(&result)
	}
	return result, nil
}

func (p provider) HoverFallback(dialect string, _ filekind.Kind, name string) builtins.Builtins {
	if strings.EqualFold(dialect, "bazel") {
		return bazelCoreHover(p, name)
	}
	return builtins.Builtins{}
}

// A project can select Buck2 for a .bzl file while keeping KindBzl.
func (provider) UsesNativeCatalog(dialect string, kind filekind.Kind) bool {
	return strings.EqualFold(dialect, "buck2") && (kind == filekind.KindBUCK || kind == filekind.KindBzl || kind == filekind.KindBzlBuck)
}

func (provider) DynamicExporter() string { return "load_symbols" }

func (p provider) NativeCatalog() (string, []builtins.Signature) {
	core, err := p.buck2Core()
	if err != nil {
		return "", nil
	}
	return "Sky’s bundled Buck2 core functions", core.Functions
}

// buck2Core returns the core Starlark builtins that starlark-rust, Buck2's
// interpreter, predeclares.
// https://github.com/facebook/starlark-rust/tree/main/starlark/src/stdlib
func (p provider) buck2Core() (builtins.Builtins, error) {
	core, err := p.ChainProvider.Builtins("starlark", filekind.KindStarlark)
	if err != nil {
		return builtins.Builtins{}, err
	}
	result := builtins.Builtins{Globals: core.Globals}
	for _, fn := range core.Functions {
		switch fn.Name {
		case "fail":
			fn.Params = []builtins.Param{{Name: "args", Variadic: true}}
		case "print":
			fn.Doc = "Prints a debug message to stderr."
		case "sorted":
			fn = adaptBazelCore(fn) // reverse is keyword-only here too
		}
		result.Functions = append(result.Functions, fn)
	}
	return result, nil
}

// pleaseBuiltins are the core functions Please predeclares, with the
// parameters it declares for them.
// https://github.com/thought-machine/please/blob/master/rules/builtins.build_defs
var pleaseBuiltins = map[string][]builtins.Param{
	"all":       {{Name: "seq", Type: "list", Required: true}},
	"any":       {{Name: "seq", Type: "list", Required: true}},
	"bool":      {{Name: "b", Required: true}},
	"chr":       {{Name: "i", Type: "int", Required: true}},
	"enumerate": {{Name: "seq", Type: "list", Required: true}},
	"fail":      {{Name: "msg", Type: "str", Required: true}},
	"int":       {{Name: "s", Type: "str", Required: true}},
	"len":       {{Name: "obj", Type: "list | dict | str", Required: true}},
	"max":       {{Name: "seq", Type: "list", Required: true}, {Name: "key", Type: "function", Default: "None"}},
	"min":       {{Name: "seq", Type: "list", Required: true}, {Name: "key", Type: "function", Default: "None"}},
	"ord":       {{Name: "c", Type: "str", Required: true}},
	"range":     {{Name: "start", Type: "int", Required: true}, {Name: "stop", Type: "int", Default: "None"}, {Name: "step", Type: "int", Default: "1"}},
	"reversed":  {{Name: "seq", Type: "list", Required: true}},
	"sorted":    {{Name: "seq", Type: "list", Required: true}, {Name: "key", Type: "function", Default: "None"}, {Name: "reverse", Type: "bool", Default: "False"}},
	"str":       {{Name: "s", Required: true}},
	"zip":       {{Name: "args", Variadic: true}},
}

// pleaseDocs replaces the core documentation where it describes arguments
// that Please does not accept.
var pleaseDocs = map[string]string{
	"fail": "Stops evaluation with an error message",
	"int":  "Converts a string to an integer",
	"max":  "Returns the greatest item of a list",
	"min":  "Returns the least item of a list",
	"ord":  "Returns the code point of a single-character string",
}

// pleaseCore returns the core builtins of a Please BUILD file.
func (p provider) pleaseCore() (builtins.Builtins, error) {
	core, err := p.ChainProvider.Builtins("starlark", filekind.KindStarlark)
	if err != nil {
		return builtins.Builtins{}, err
	}
	result := builtins.Builtins{Globals: core.Globals}
	for _, fn := range core.Functions {
		if params, ok := pleaseBuiltins[fn.Name]; ok {
			fn.Params = slices.Clone(params)
			if doc, ok := pleaseDocs[fn.Name]; ok {
				fn.Doc = doc
			}
			result.Functions = append(result.Functions, fn)
		}
	}
	// Calling either fails; they exist to be named, as in isinstance(x, list).
	for _, name := range []string{"dict", "list"} {
		result.Globals = append(result.Globals, builtins.Field{Name: name, Doc: "Type name for isinstance(). Please cannot call it."})
	}
	return result, nil
}

func (provider) SemanticRules(dialect string, kind filekind.Kind) builtins.SemanticRules {
	var rules builtins.SemanticRules
	if dialect == "bazel" || dialect == "buck2" {
		rules.LabelPrefixes = []string{"//", ":", "@"}
	}
	if dialect == "bazel" && (kind == filekind.KindBzl || kind == filekind.KindBzlmod) {
		rules.Namespaces = []string{"native"}
	}
	return rules
}

// Modules adds Bazel's attr namespace only in .bzl files.
func (p provider) Modules(dialect string, kind filekind.Kind) []builtins.TypeDef {
	if strings.EqualFold(dialect, "bazel") && kind == filekind.KindScl {
		return nil
	}
	modules := (builtins.Builtins{Types: bundledModules}).Clone().Types
	if strings.EqualFold(dialect, "bazel") && kind == filekind.KindBzl {
		source, _ := p.ChainProvider.Builtins("bazel", kind)
		for _, t := range source.Types {
			if t.Name == "attr" {
				p.bazelPin().adjustAttr(&t)
				modules = append(modules, t)
			}
		}
	}
	return modules
}

var bundledModules = []builtins.TypeDef{
	{Name: "json", Methods: methods("decode", "encode", "indent")},
	{
		Name:    "math",
		Methods: methods("ceil", "floor", "round", "sqrt", "pow", "log", "exp"),
		Fields:  []builtins.Field{{Name: "pi"}, {Name: "e"}, {Name: "inf"}},
	},
	{Name: "time", Methods: methods("now", "parse_time", "parse_duration", "time", "from_timestamp")},
}

func methods(names ...string) []builtins.Signature {
	out := make([]builtins.Signature, len(names))
	for i, name := range names {
		out[i] = builtins.Signature{Name: name}
	}
	return out
}
