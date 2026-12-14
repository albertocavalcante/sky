// Package dialects composes the builtin sources shipped with Sky.
package dialects

import (
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/builtins/loader"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// NewProvider combines dialect metadata and core documentation.
func NewProvider() builtins.Provider {
	return provider{builtins.NewChainProvider(loader.NewProtoProvider(), loader.NewJSONProvider())}
}

type provider struct {
	*builtins.ChainProvider
}

func (p provider) HoverFallback(dialect string, _ filekind.Kind, name string) builtins.Builtins {
	if dialect == "bazel" {
		return bazelCoreHover(p, name)
	}
	return builtins.Builtins{}
}
