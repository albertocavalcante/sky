// Package lsp provides LSP server functionality for Starlark files.
package lsp

import (
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/builtins/loader"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// NewDefaultProvider creates a default builtins provider that chains
// proto-based data (for Bazel) and JSON-based data (for core Starlark).
// This is used by NewServer to provide builtins for completion and hover.
func NewDefaultProvider() builtins.Provider {
	// ProtoProvider has Bazel builtins extracted from bazelbuild/starlark
	proto := loader.NewProtoProvider()

	// JSONProvider has core Starlark builtins
	json := loader.NewJSONProvider()

	// Chain providers: proto first (more specific), JSON second (fallback)
	return defaultProvider{builtins.NewChainProvider(proto, json)}
}

type defaultProvider struct {
	*builtins.ChainProvider
}

// bazelCoreHover supplements missing documentation only. Other consumers
// (completion and signature help) have different shadowing rules.
func (p defaultProvider) bazelCoreHover(word string) string {
	core, err := p.Builtins("starlark", filekind.KindStarlark)
	if err != nil {
		return ""
	}
	// Only expose global names documented for all Bazel files.
	// https://bazel.build/rules/lib/globals/all
	for _, fn := range core.Functions {
		if fn.Name != word {
			continue
		}
		// Adapt a copy without modifying the provider's cached parameters.
		switch word {
		case "abs", "bool", "len", "str":
		case "dict":
			fn.Params = []builtins.Param{{Name: "pairs", Default: "[]"}, {Name: "kwargs", KWArgs: true}}
		case "list":
			fn.Params = []builtins.Param{{Name: "x", Default: "[]"}}
		case "print":
			fn.Doc = "Prints a debug message during Bazel evaluation."
		case "range":
			fn.Params = []builtins.Param{{Name: "start_or_stop"}, {Name: "stop", Default: "unbound"}, {Name: "step", Default: "1"}}
			fn.ReturnType = "sequence"
		default:
			return ""
		}
		return formatBuiltinFunctionHover(fn)
	}
	for _, g := range core.Globals {
		if g.Name == word && (word == "True" || word == "False" || word == "None") {
			return formatBuiltinGlobalHover(g)
		}
	}
	return ""
}

// getDialectAndKind determines the dialect and file kind based on the document URI.
// Uses the classifier to determine file type from the path.
func (s *Server) getDialectAndKind(uri string) (string, filekind.Kind) {
	path := uriToPath(uri)

	// Use the default classifier to determine dialect and kind from path
	cls := classifier.NewDefaultClassifier()
	classification, err := cls.Classify(path)
	if err != nil {
		// Fallback to generic starlark if classification fails
		return "starlark", filekind.KindUnknown
	}

	return classification.Dialect, classification.FileKind
}
