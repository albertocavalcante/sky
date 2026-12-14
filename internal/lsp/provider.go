// Package lsp provides LSP server functionality for Starlark files.
package lsp

import (
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/dialects"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// NewDefaultProvider supplies the builtin sources shipped with Sky.
func NewDefaultProvider() builtins.Provider {
	return dialects.NewProvider()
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
