package lsp

import (
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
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

// Completion and definition use the same host for a document.
func (s *Server) memberEnvironment(uri string) (builtins.Environment, bool) {
	provider, ok := s.providerFor(uri).(builtins.EnvironmentProvider)
	if !ok {
		return builtins.Environment{}, false
	}
	dialect, kind := s.getDialectAndKind(uri)
	env, ok := provider.Environment(dialect, kind)
	// Skip buffer repair and analysis when this host cannot supply members.
	m := env.LiteralMethods
	return env, ok && (env.StructConstructor != "" || env.ProviderFactory.Name != "" || len(m.String)+len(m.List)+len(m.Dict) > 0)
}
