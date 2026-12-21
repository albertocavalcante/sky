// Package dialects composes the builtin sources shipped with Sky.
package dialects

import (
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/builtins/loader"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// NewProvider combines dialect metadata and core documentation.
func NewProvider() builtins.Provider {
	return provider{builtins.NewChainProvider(loader.NewProtoProvider(), loader.NewJSONProvider())}
}

type provider struct {
	*builtins.ChainProvider
}

// Builtins returns the small host-specific API for repository and vendor files.
func (p provider) Builtins(dialect string, kind filekind.Kind) (builtins.Builtins, error) {
	if strings.EqualFold(dialect, "bazel") && kind == filekind.KindScl {
		// Reuse Bazel's documented signatures, but do not expose .bzl-only
		// globals to editor features in an .scl file.
		source, _ := p.ChainProvider.Builtins("bazel", filekind.KindBzl)
		env, _ := (predeclared.Provider{}).Environment("bazel", kind)
		result, _ := p.ChainProvider.Builtins("starlark", filekind.KindStarlark)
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
		return result, nil
	}
	if strings.EqualFold(dialect, "bazel") && (kind == filekind.KindREPO || kind == filekind.KindVENDOR) {
		env, _ := (predeclared.Provider{}).Environment("bazel", kind)
		result := builtins.Builtins{}
		for _, name := range env.Names {
			result.Functions = append(result.Functions, builtins.Signature{Name: name})
		}
		return result, nil
	}
	return p.ChainProvider.Builtins(dialect, kind)
}

func (p provider) HoverFallback(dialect string, _ filekind.Kind, name string) builtins.Builtins {
	if strings.EqualFold(dialect, "bazel") {
		return bazelCoreHover(p, name)
	}
	if strings.EqualFold(dialect, "buck2") {
		core, err := p.ChainProvider.Builtins("starlark", filekind.KindStarlark)
		if err != nil {
			return builtins.Builtins{}
		}
		var result builtins.Builtins
		for _, fn := range core.Functions {
			if fn.Name == name {
				result.Functions = append(result.Functions, fn)
			}
		}
		for _, typ := range core.Types {
			if typ.Name == name {
				result.Types = append(result.Types, typ)
			}
		}
		for _, global := range core.Globals {
			if global.Name == name {
				result.Globals = append(result.Globals, global)
			}
		}
		return result
	}
	return builtins.Builtins{}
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

// Modules preserves the modules the bundled server has always suggested in
// every file. Hosts differ in which of them they predeclare.
func (provider) Modules(dialect string, kind filekind.Kind) []builtins.TypeDef {
	if strings.EqualFold(dialect, "bazel") && kind == filekind.KindScl {
		return nil
	}
	return (builtins.Builtins{Types: bundledModules}).Clone().Types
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
