// Package lsp provides LSP server functionality for Starlark files.
package lsp

import (
	"fmt"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/builtins/loader"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// NewDefaultProvider supplies the standard Starlark documentation.
func NewDefaultProvider() builtins.Provider {
	return standardProvider{loader.NewJSONProvider()}
}

type standardProvider struct {
	data *loader.JSONProvider
}

func (standardProvider) SupportedDialects() []string { return []string{"starlark"} }

func (p standardProvider) Builtins(dialect string, kind filekind.Kind) (builtins.Builtins, error) {
	if dialect != "starlark" || kind != filekind.KindStarlark {
		return builtins.Builtins{}, fmt.Errorf("unsupported Starlark dialect or file kind: %s/%s", dialect, kind)
	}
	return p.data.Builtins(dialect, kind)
}

// Use the same fallback for parsing and builtin lookup.
func classify(cls classifier.Classifier, path string) classifier.Classification {
	if cls != nil {
		if c, err := cls.Classify(path); err == nil {
			return c
		}
	}
	return classifier.Classification{Dialect: "starlark", FileKind: filekind.KindStarlark}
}

func (s *Server) getDialectAndKind(uri string) (string, filekind.Kind) {
	c := classify(s.classifier, uriToPath(uri))
	return c.Dialect, c.FileKind
}
