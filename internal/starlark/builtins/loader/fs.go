package loader

import (
	"fmt"
	"slices"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

type cacheKey struct {
	dialect string
	kind    filekind.Kind
}

// clipBuiltins caps every slice to its length so an accidental append by a
// caller can never overwrite cached backing storage.
func clipBuiltins(b builtins.Builtins) builtins.Builtins {
	b.Functions = slices.Clip(b.Functions)
	for i := range b.Functions {
		b.Functions[i].Params = slices.Clip(b.Functions[i].Params)
	}
	b.Types = slices.Clip(b.Types)
	for i := range b.Types {
		b.Types[i].Fields = slices.Clip(b.Types[i].Fields)
		b.Types[i].Methods = slices.Clip(b.Types[i].Methods)
		for j := range b.Types[i].Methods {
			b.Types[i].Methods[j].Params = slices.Clip(b.Types[i].Methods[j].Params)
		}
	}
	b.Globals = slices.Clip(b.Globals)
	return b
}

// fsReader is an interface for reading files (allows testing and different backends).
type fsReader interface {
	ReadFile(name string) ([]byte, error)
}

// embedFS is a simple in-memory filesystem for testing.
type embedFS struct {
	files map[string][]byte
}

func (e *embedFS) ReadFile(name string) ([]byte, error) {
	if data, ok := e.files[name]; ok {
		return data, nil
	}
	return nil, fmt.Errorf("file not found: %s", name)
}
