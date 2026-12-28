package lsp

import (
	"context"
	"strings"

	"github.com/albertocavalcante/starlark-cst-go/syntax"
	"github.com/albertocavalcante/starlark-hir-go/types"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/hirhost"
	"github.com/albertocavalcante/sky/internal/starlark/typeinfo"
)

// types returns the types of the values in the document, in the environment env. It
// is nil if there is no tree. Offsets are those of syntaxTree.
func (d *Document) types(env builtins.Environment) *typeinfo.File {
	parsed := d.syntaxTree()
	if !parsed.ok {
		return nil
	}
	names := d.semanticModel(hirhost.Of(env))
	d.typesMu.Lock()
	defer d.typesMu.Unlock()
	if d.typed == nil || d.typed.Names() != names {
		d.typed = typeinfo.New(parsed.file, names, env)
	}
	return d.typed
}

// typeOfName returns the type of the variable whose name is at a place in doc, see
// typeinfo.File.Variable.
func (s *Server) typeOfName(ctx context.Context, doc *Document, at protocol.Range) (t types.Type, once bool, err error) {
	var env builtins.Environment
	if provider, ok := s.providerFor(doc.URI).(builtins.EnvironmentProvider); ok {
		dialect, kind := s.getDialectAndKind(doc.URI)
		env, _ = provider.Environment(dialect, kind)
	}
	typed := doc.types(env)
	if typed == nil {
		return nil, false, nil
	}
	bom := doc.syntaxTree().bom
	offset := func(p protocol.Position) int {
		return positionToOffset(doc.Content, int(p.Line), int(p.Character)) - bom
	}
	return typed.Variable(ctx, syntax.Span{Start: offset(at.Start), End: offset(at.End)})
}

// declarationText writes the type of a name as Starlark does, such as
// `x: list[int]`. A function shows its signature.
func declarationText(name string, t types.Type) string {
	if function, ok := t.(*types.Function); ok {
		return strings.TrimSuffix(function.String(), " -> Unknown")
	}
	return name + ": " + t.String()
}
