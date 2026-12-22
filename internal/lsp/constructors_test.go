package lsp

import (
	"fmt"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/builtins/loader"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// Short forms of NewServerWithDialectAndLogger for tests. skyls builds its
// server with NewProjectServer and the bundled dialect providers.

// NewServer uses standard Starlark builtins regardless of the document name.
func NewServer(onExit func()) *Server {
	return NewServerWithProvider(onExit, NewDefaultProvider())
}

// NewServerWithProvider uses plain Starlark classification with a custom provider.
// A nil provider retains the hardcoded completion fallback.
func NewServerWithProvider(onExit func(), provider builtins.Provider) *Server {
	return NewServerWithDialect(onExit, nil, provider)
}

// NewServerWithDialect uses the supplied file classifier and builtin provider.
// Both must support concurrent requests and workspace indexing. A nil classifier
// selects standard Starlark for every file.
func NewServerWithDialect(onExit func(), cls classifier.Classifier, provider builtins.Provider) *Server {
	return NewServerWithDialectAndLogger(onExit, cls, provider, nil)
}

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
