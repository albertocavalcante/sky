// Package lsp provides LSP server functionality for Starlark files.
package lsp

import (
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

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
