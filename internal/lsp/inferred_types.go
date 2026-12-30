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

// typesOf returns the types of the values in doc, see types.
func (s *Server) typesOf(doc *Document) *typeinfo.File {
	var env builtins.Environment
	if provider, ok := s.providerFor(doc.URI).(builtins.EnvironmentProvider); ok {
		dialect, kind := s.getDialectAndKind(doc.URI)
		env, _ = provider.Environment(dialect, kind)
	}
	return doc.types(env)
}

// typeOfName returns the type of the variable whose name is at a place in doc, see
// typeinfo.File.Variable.
func (s *Server) typeOfName(ctx context.Context, doc *Document, at protocol.Range) (t types.Type, once bool, err error) {
	typed := s.typesOf(doc)
	if typed == nil {
		return nil, false, nil
	}
	bom := doc.syntaxTree().bom
	lines := doc.lineIndex()
	offset := func(p protocol.Position) int {
		return lines.offset(int(p.Line), int(p.Character)) - bom
	}
	return typed.Variable(ctx, syntax.Span{Start: offset(at.Start), End: offset(at.End)})
}

// declarationText writes the type of a name as Starlark does, such as
// `x: list[int]`. A function that has a def shows its signature.
func declarationText(name string, t types.Type) string {
	if function, ok := t.(*types.Function); ok && !function.Signature().Builtin && function.Signature().Name != "lambda" {
		return strings.TrimSuffix(function.String(), " -> Unknown")
	}
	return name + ": " + simplified(t).String()
}

var someFunction = types.NewNamed(&types.Definition{ID: "function", Name: "function"})

// simplified replaces the signatures in t by the word function, because the types
// around a signature read as a part of it. Literals become their types.
func simplified(t types.Type) types.Type {
	switch t := types.Widen(t).(type) {
	case *types.Function:
		return someFunction
	case *types.Collection:
		return types.NewCollection(t.Kind(), simplified(t.Elem()))
	case *types.Dict:
		return types.NewDict(simplified(t.Key()), simplified(t.Value()))
	case *types.Tuple:
		if t.Variadic() {
			return types.NewVariadicTuple(simplified(t.At(0)))
		}
		elems := make([]types.Type, t.Len())
		for i := range elems {
			elems[i] = simplified(t.At(i))
		}
		return types.NewTuple(elems...)
	case *types.Union:
		members := make([]types.Type, t.Len())
		for i := range members {
			members[i] = simplified(t.At(i))
		}
		return types.NewUnion(members...)
	default:
		return t
	}
}
