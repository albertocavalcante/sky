// Package typeinfo finds the types of the values in a file. The rules of the language
// are in starlark-hir-go. This package adds the hosts that Sky knows.
package typeinfo

import (
	"context"
	"slices"

	"github.com/albertocavalcante/starlark-cst-go/ast"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
	hir "github.com/albertocavalcante/starlark-hir-go"
	"github.com/albertocavalcante/starlark-hir-go/infer"
	"github.com/albertocavalcante/starlark-hir-go/ir"
	"github.com/albertocavalcante/starlark-hir-go/types"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
)

// File answers questions about one version of a file. It is safe for concurrent
// use. Offsets do not count a byte order mark.
type File struct {
	code  *ir.File
	names *hir.Model
	infer *infer.File
}

// New reads the tree of a file once. Each question then costs the function that it
// is about and the globals that the function reads. names must be the model of the
// tree in the environment env.
func New(tree ast.File, names *hir.Model, env builtins.Environment) *File {
	code := ir.Lower(tree, nil)
	return &File{code, names, infer.New(code, names, infer.Config{Host: host{env: env}}, nil)}
}

// Names returns the model that New got.
func (f *File) Names() *hir.Model { return f.names }

// A host knows the functions of core Starlark that an environment has, and the
// opaque constructors. The other names that the environment adds or replaces have no
// type yet.
type host struct {
	infer.Standard
	env builtins.Environment
}

func (h host) Builtin(name string) (types.Type, bool) {
	if slices.Contains(h.env.OpaqueConstructors, name) {
		result := types.NewNamed(&types.Definition{ID: "opaque " + name, Name: name, Opaque: true})
		return types.NewFunction(types.Signature{Name: name, Builtin: true, Result: result}), true
	}
	if slices.Contains(h.env.Names, name) || slices.Contains(h.env.MissingCore, name) {
		return nil, false
	}
	return h.Standard.Builtin(name)
}

// Type returns a type that only values of the same name fit. What else a value can do
// is not known, so every operation on it is right. Another name of the host stands for
// Unknown, which still makes `list[Provider]` a list.
func (h host) Type(name string) (types.Type, bool) {
	if slices.Contains(h.env.TypeNames, name) {
		return types.NewNamed(&types.Definition{ID: "host " + name, Name: name}), true
	}
	return types.Unknown, slices.Contains(h.env.Names, name)
}

// Variable returns the type of the variable whose name is at span, and whether that
// is its only definition. The type is nil if it is not known. The only error is that
// of ctx.
func (f *File) Variable(ctx context.Context, span syntax.Span) (_ types.Type, once bool, _ error) {
	unit, id, ok := f.code.Innermost(span)
	if !ok || unit.Span(unit.Body.ExprRange(id)) != span {
		return nil, false, nil
	}
	if _, ok := unit.Body.Expr(id).(ir.Name); !ok {
		return nil, false, nil
	}
	variable, _, ok := f.names.VariableAt(span.Start)
	if !ok {
		return nil, false, nil
	}
	found, err := f.infer.TypeOf(ctx, unit, id)
	if err != nil {
		return nil, false, err
	}
	if found = types.Widen(found); !isKnown(found) {
		return nil, false, nil
	}
	definitions := 0
	for range variable.Definitions() {
		definitions++
	}
	return found, definitions == 1, nil
}

// Methods returns the methods of the value in front of the dot of a selector, such
// as those of a list for the dot in `f(x)[0].append`. The dot does not count a byte
// order mark.
func (f *File) Methods(ctx context.Context, dot int, methods builtins.LiteralMethods) []string {
	unit, id, ok := f.code.Innermost(syntax.Span{Start: dot, End: dot + 1})
	if !ok {
		return nil
	}
	selector, ok := unit.Body.Expr(id).(ir.Dot)
	if !ok || unit.Span(unit.Body.ExprRange(selector.X)).End > dot {
		return nil
	}
	value, err := f.infer.TypeOf(ctx, unit, selector.X)
	if err != nil {
		return nil
	}
	return methodsOf(value, methods)
}

// methodsOf returns the methods of a type. A union can say that only some paths assign
// a variable, as in `string | None`. If one of its types is not known or two of them
// have methods, it is not clear which ones the value has here.
func methodsOf(t types.Type, methods builtins.LiteralMethods) []string {
	switch t := types.Widen(t).(type) {
	case types.Basic:
		if t == types.String {
			return methods.String
		}
	case *types.Collection:
		if t.Kind() == types.List {
			return methods.List
		}
	case *types.Dict:
		return methods.Dict
	case *types.Union:
		var found []string
		for i := range t.Len() {
			if member := t.At(i); member == types.Unknown || member == types.Any {
				return nil
			}
			of := methodsOf(t.At(i), methods)
			if of != nil && found != nil {
				return nil
			}
			found = append(found, of...)
		}
		return found
	}
	return nil
}

// isKnown reports whether t says something about every value that it stands for.
func isKnown(t types.Type) bool {
	if union, ok := t.(*types.Union); ok {
		for i := range union.Len() {
			if !isKnown(union.At(i)) {
				return false
			}
		}
	}
	switch t {
	case types.Unknown, types.Any, types.Never, types.Unbound:
		return false
	}
	return true
}
