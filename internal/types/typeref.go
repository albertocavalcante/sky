// Package types provides type representation and inference for Starlark code.
//
// This package implements a gradual type system inspired by starlark-rust/buck2,
// supporting type comments, docstring extraction, and basic inference.
//
// Type representation uses a union-based approach where types can have multiple
// alternatives. Type checking succeeds if ANY alternative matches.
package types

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// TypeRef represents a type reference in Starlark code.
// Types are immutable and can be safely shared.
type TypeRef interface {
	// typeRef is a marker method to seal the interface.
	typeRef()

	// String returns the display representation of the type.
	String() string

	// Equal returns true if the types are structurally equal.
	Equal(other TypeRef) bool

	// IsUnknown returns true if this type is unknown/unresolved.
	IsUnknown() bool
}

// textWriter writes the text of a type and can stop early. A type can have its
// members many times, so its text can be much larger than the type itself.
type textWriter struct {
	strings.Builder
	limited bool
	left    int // characters until the limit
}

func (w *textWriter) text(s string) {
	if w.full() {
		return
	}
	w.WriteString(s)
	if w.limited {
		w.left -= utf8.RuneCountInString(s)
	}
}

func (w *textWriter) full() bool { return w.limited && w.left <= 0 }

// typeRef writes a type. The types that contain others write themselves.
func (w *textWriter) typeRef(t TypeRef) {
	if w.full() {
		return
	}
	if t, ok := t.(interface{ write(*textWriter) }); ok {
		t.write(w)
		return
	}
	w.text(t.String())
}

func typeText(t TypeRef) string {
	var w textWriter
	w.typeRef(t)
	return w.String()
}

// TextUpTo returns the start of t.String(): all of it, or at least limit
// characters. The work depends on the limit and not on the size of the text.
func TextUpTo(t TypeRef, limit int) string {
	w := textWriter{limited: true, left: limit}
	w.typeRef(t)
	return w.String()
}

// Ensure all type variants implement TypeRef.
var (
	_ TypeRef = (*NamedType)(nil)
	_ TypeRef = (*UnionType)(nil)
	_ TypeRef = (*FunctionType)(nil)
	_ TypeRef = (*NoneType)(nil)
	_ TypeRef = (*AnyType)(nil)
	_ TypeRef = (*UnknownType)(nil)
	_ TypeRef = (*EmptyType)(nil)
)

// NamedType represents a simple or generic type like "int" or "list[str]".
// This covers most Starlark types including builtins and user-defined types.
type NamedType struct {
	Name string    // Type name: "int", "str", "list", "dict", etc.
	Args []TypeRef // Generic arguments: list[str] -> Args: [str]
}

func (*NamedType) typeRef() {}

func (t *NamedType) String() string { return typeText(t) }

func (t *NamedType) write(w *textWriter) {
	w.text(t.Name)
	if len(t.Args) == 0 {
		return
	}
	if _, empty := isEmptyContainer(t); empty {
		return
	}

	w.text("[")
	for i, arg := range t.Args {
		if i > 0 {
			w.text(", ")
		}
		if w.full() {
			return
		}
		w.typeRef(arg)
	}
	w.text("]")
}

func (t *NamedType) Equal(other TypeRef) bool {
	o, ok := other.(*NamedType)
	if !ok {
		return false
	}
	if t == nil || o == nil {
		return t == o
	}
	if t.Name != o.Name || len(t.Args) != len(o.Args) {
		return false
	}
	for i, arg := range t.Args {
		if !typesEqual(arg, o.Args[i]) {
			return false
		}
	}
	return true
}

func (t *NamedType) IsUnknown() bool { return false }

// UnionType represents a union of types like "int | str | None".
// In Starlark type comments, unions are written with | operator.
//
// Following starlark-rust semantics: operations succeed if ANY alternative matches.
type UnionType struct {
	Types []TypeRef // At least 2 types
}

func (*UnionType) typeRef() {}

func (t *UnionType) String() string { return typeText(t) }

func (t *UnionType) write(w *textWriter) {
	for i, typ := range t.Types {
		if i > 0 {
			w.text(" | ")
		}
		if w.full() {
			return
		}

		// "|" binds tighter than "->": without parentheses, the next
		// member would read as part of the function's return type.
		if IsFunction(typ) {
			w.text("(")
			w.typeRef(typ)
			w.text(")")
			continue
		}
		w.typeRef(typ)
	}
}

func (t *UnionType) Equal(other TypeRef) bool {
	o, ok := other.(*UnionType)
	if !ok {
		return false
	}
	if t == nil || o == nil {
		return t == o
	}
	tFlat := flattenUnionTypes(t.Types, make([]TypeRef, 0, len(t.Types)))
	oFlat := flattenUnionTypes(o.Types, make([]TypeRef, 0, len(o.Types)))
	return unionSubset(tFlat, oFlat) && unionSubset(oFlat, tFlat)
}

func unionSubset(a, b []TypeRef) bool {
	for _, ta := range a {
		if !slices.ContainsFunc(b, func(tb TypeRef) bool { return ta.Equal(tb) }) {
			return false
		}
	}
	return true
}

func typesEqual(a, b TypeRef) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(b)
}

func (t *UnionType) IsUnknown() bool { return false }

// FunctionType represents a callable type like "(int, str) -> bool".
// Used for function signatures from type comments.
type FunctionType struct {
	Params    []ParamType // Parameter types
	AnyParams bool        // True for Callable[..., R] / (...) -> R (unspecified parameters)
	Return    TypeRef     // Return type (nil means None)
}

// ParamType represents a function parameter with optional type and metadata.
type ParamType struct {
	Name     string  // Parameter name (may be empty for positional-only)
	Type     TypeRef // Parameter type (may be nil if unknown)
	Optional bool    // Has default value
	IsArgs   bool    // *args parameter
	IsKwargs bool    // **kwargs parameter
}

func (*FunctionType) typeRef() {}

func (t *FunctionType) String() string { return typeText(t) }

func (t *FunctionType) write(w *textWriter) {
	w.text("(")
	if t.AnyParams {
		w.text("...")
	} else {
		t.writeParams(w)
	}
	w.text(") -> ")
	if t.Return == nil {
		w.text("None")
		return
	}
	w.typeRef(t.Return)
}

func (t *FunctionType) writeParams(w *textWriter) {
	for i, p := range t.Params {
		if i > 0 {
			w.text(", ")
		}
		if w.full() {
			return
		}

		if p.IsKwargs {
			w.text("**")
		}
		if p.IsArgs {
			w.text("*")
		}
		w.text(p.Name)
		switch {
		case p.Type != nil && p.Name != "":
			w.text(": ")
			w.typeRef(p.Type)
		case p.Type != nil:
			w.typeRef(p.Type)
		case p.Name == "":
			w.text("?")
		}
	}
}

func (t *FunctionType) Equal(other TypeRef) bool {
	o, ok := other.(*FunctionType)
	if !ok {
		return false
	}
	if t == nil || o == nil {
		return t == o
	}
	if t.AnyParams != o.AnyParams || len(t.Params) != len(o.Params) {
		return false
	}
	for i, p := range t.Params {
		op := o.Params[i]
		if p.Name != op.Name || p.Optional != op.Optional ||
			p.IsArgs != op.IsArgs || p.IsKwargs != op.IsKwargs {
			return false
		}
		if !typesEqual(p.Type, op.Type) {
			return false
		}
	}
	return typesEqual(t.Return, o.Return)
}

func (t *FunctionType) IsUnknown() bool { return false }

// NoneType represents the None/null type.
type NoneType struct{}

func (*NoneType) typeRef()        {}
func (*NoneType) String() string  { return "None" }
func (*NoneType) IsUnknown() bool { return false }
func (*NoneType) Equal(other TypeRef) bool {
	_, ok := other.(*NoneType)
	return ok
}

// AnyType represents a wildcard type that matches anything.
// Used for gradual typing - operations on Any always succeed.
type AnyType struct{}

func (*AnyType) typeRef()        {}
func (*AnyType) String() string  { return "Any" }
func (*AnyType) IsUnknown() bool { return false }
func (*AnyType) Equal(other TypeRef) bool {
	_, ok := other.(*AnyType)
	return ok
}

// UnknownType represents a type that could not be determined.
// Different from Any: Unknown indicates missing information,
// while Any is an explicit wildcard. Unknown types should be
// refined through inference when possible.
type UnknownType struct {
	// Reason optionally explains why the type is unknown.
	Reason string
}

func (*UnknownType) typeRef()        {}
func (*UnknownType) String() string  { return "Unknown" }
func (*UnknownType) IsUnknown() bool { return true }
func (*UnknownType) Equal(other TypeRef) bool {
	_, ok := other.(*UnknownType)
	return ok
}

// EmptyType marks the unconstrained element type of an empty collection
// literal (such as [] or {}). Unlike UnknownType, it represents the absence of
// elements rather than an uninferrable element: a union drops an empty
// container when paired with a non-empty container of the same kind, and
// formatting prints the bare container name ("list", "dict", "set").
type EmptyType struct{}

func (*EmptyType) typeRef()        {}
func (*EmptyType) String() string  { return "Unknown" }
func (*EmptyType) IsUnknown() bool { return true }
func (*EmptyType) Equal(other TypeRef) bool {
	_, ok := other.(*EmptyType)
	return ok
}

// ----------------------------------------------------------------------------
// Constructors - convenience functions for creating common types
// ----------------------------------------------------------------------------

// Primitive type constructors.
func Int() TypeRef     { return &NamedType{Name: "int"} }
func Str() TypeRef     { return &NamedType{Name: "str"} }
func Bool() TypeRef    { return &NamedType{Name: "bool"} }
func Float() TypeRef   { return &NamedType{Name: "float"} }
func Bytes() TypeRef   { return &NamedType{Name: "bytes"} }
func None() TypeRef    { return &NoneType{} }
func Any() TypeRef     { return &AnyType{} }
func Unknown() TypeRef { return &UnknownType{} }
func Empty() TypeRef   { return &EmptyType{} }

// IsEmpty reports whether t is the empty-collection element sentinel.
func IsEmpty(t TypeRef) bool {
	_, ok := t.(*EmptyType)
	return ok
}

func isEmptyContainer(t TypeRef) (string, bool) {
	n, ok := t.(*NamedType)
	if !ok || n == nil || len(n.Args) == 0 {
		return "", false
	}
	switch n.Name {
	case "list", "dict", "set":
	default:
		return "", false
	}
	for _, arg := range n.Args {
		if !IsEmpty(arg) {
			return "", false
		}
	}
	return n.Name, true
}

// UnknownWithReason creates an Unknown type with an explanation.
func UnknownWithReason(reason string) TypeRef {
	return &UnknownType{Reason: reason}
}

// Collection type constructors.

// List creates a list[T] type.
func List(elem TypeRef) TypeRef {
	return &NamedType{Name: "list", Args: []TypeRef{elem}}
}

// Dict creates a dict[K, V] type.
func Dict(key, value TypeRef) TypeRef {
	return &NamedType{Name: "dict", Args: []TypeRef{key, value}}
}

// Set creates a set[T] type.
func Set(elem TypeRef) TypeRef {
	return &NamedType{Name: "set", Args: []TypeRef{elem}}
}

// Tuple creates a tuple[T...] type with specific element types.
func Tuple(elems ...TypeRef) TypeRef {
	return &NamedType{Name: "tuple", Args: elems}
}

// Range creates the type of a range() result: an immutable sequence of ints,
// distinct from list[int].
func Range() TypeRef { return &NamedType{Name: "range"} }

// Union type constructors.

// Union creates a union of multiple types.
// Ignores nil elements, flattens nested unions, deduplicates structurally,
// and unwraps single-element unions. Returns Unknown if no non-nil types remain.
func Union(types ...TypeRef) TypeRef {
	flat := flattenUnionTypes(types, make([]TypeRef, 0, len(types)))
	if len(flat) == 0 {
		return Unknown()
	}

	// Remove duplicates structurally. Comparing with Equal rather than
	// rendering with String keeps this cheap for deeply nested types: String
	// rebuilds the whole subtree for every candidate.
	deduped := make([]TypeRef, 0, len(flat))
	for _, t := range flat {
		dup := false
		for _, d := range deduped {
			if d.Equal(t) {
				dup = true
				break
			}
		}
		if !dup {
			deduped = append(deduped, t)
		}
	}

	if len(deduped) > 1 {
		// Drop bare EmptyType when paired with any concrete or unknown type,
		// and drop an empty container (e.g. list[Empty]) when the union also
		// has a non-empty container of the same kind (e.g. list[int]).
		hasNonEmpty := false
		nonEmptyContainers := map[string]bool{}
		for _, t := range deduped {
			if !IsEmpty(t) {
				hasNonEmpty = true
			}
			if n, ok := t.(*NamedType); ok && n != nil {
				if _, empty := isEmptyContainer(n); !empty {
					nonEmptyContainers[n.Name] = true
				}
			}
		}
		filtered := deduped[:0]
		for _, t := range deduped {
			if hasNonEmpty && IsEmpty(t) {
				continue
			}
			if name, empty := isEmptyContainer(t); empty && nonEmptyContainers[name] {
				continue
			}
			filtered = append(filtered, t)
		}
		deduped = filtered
	}

	if len(deduped) == 1 {
		return deduped[0]
	}
	return &UnionType{Types: deduped}
}

func flattenUnionTypes(types []TypeRef, out []TypeRef) []TypeRef {
	for _, t := range types {
		if t == nil {
			continue
		}
		if u, ok := t.(*UnionType); ok {
			if u == nil {
				continue
			}
			out = flattenUnionTypes(u.Types, out)
		} else {
			out = append(out, t)
		}
	}
	return out
}

// Optional creates a T | None union type.
func Optional(t TypeRef) TypeRef {
	return Union(t, None())
}

// Function type constructors.

// Func creates a function type with the given parameter and return types.
func Func(params []ParamType, ret TypeRef) TypeRef {
	return &FunctionType{Params: params, Return: ret}
}

// SimpleFunc creates a function type from just the parameter types and return type.
func SimpleFunc(paramTypes []TypeRef, ret TypeRef) TypeRef {
	params := make([]ParamType, len(paramTypes))
	for i, pt := range paramTypes {
		params[i] = ParamType{Type: pt}
	}
	return &FunctionType{Params: params, Return: ret}
}

// ----------------------------------------------------------------------------
// Type predicates and utilities
// ----------------------------------------------------------------------------

// IsNone returns true if the type is None.
func IsNone(t TypeRef) bool {
	_, ok := t.(*NoneType)
	return ok
}

// IsAny returns true if the type is Any.
func IsAny(t TypeRef) bool {
	_, ok := t.(*AnyType)
	return ok
}

// IsFunction returns true if the type is a function type.
func IsFunction(t TypeRef) bool {
	_, ok := t.(*FunctionType)
	return ok
}

// IsUnion returns true if the type is a union type.
func IsUnion(t TypeRef) bool {
	_, ok := t.(*UnionType)
	return ok
}

// IsCollection returns true if the type is list, dict, set, or tuple.
func IsCollection(t TypeRef) bool {
	n, ok := t.(*NamedType)
	if !ok {
		return false
	}
	switch n.Name {
	case "list", "dict", "set", "tuple":
		return true
	}
	return false
}

// ElementType returns the element type for collections.
// For list[T] and set[T], returns T.
// For range, returns int.
// For dict[K,V], returns V (the value type).
// For tuple, returns Unknown (heterogeneous).
// For non-collections, returns nil.
func ElementType(t TypeRef) TypeRef {
	n, ok := t.(*NamedType)
	if !ok {
		return nil
	}
	switch n.Name {
	case "list", "set":
		if len(n.Args) > 0 {
			return n.Args[0]
		}
		return Unknown()
	case "range":
		return Int()
	case "dict":
		if len(n.Args) > 1 {
			return n.Args[1]
		}
		return Unknown()
	case "tuple":
		// Tuples are heterogeneous, can't give single element type
		return Unknown()
	}
	return nil
}

// IterElementType returns the type produced by iterating over t (as list(),
// set() and for-loops do): the key type for dicts, the element type for lists
// and sets. It returns nil if t is not a known iterable. Unlike ElementType,
// which models indexing, a dict yields its keys.
func IterElementType(t TypeRef) TypeRef {
	if n, ok := t.(*NamedType); ok && n.Name == "dict" {
		if len(n.Args) > 0 {
			return n.Args[0]
		}
		return Unknown()
	}
	return ElementType(t)
}

// ContainsUnknown returns true if the type or any nested type is Unknown.
func ContainsUnknown(t TypeRef) bool {
	if t == nil {
		return false
	}
	if t.IsUnknown() {
		return true
	}
	switch typ := t.(type) {
	case *NamedType:
		if typ == nil {
			return false
		}
		if _, empty := isEmptyContainer(typ); empty {
			return false
		}
		return slices.ContainsFunc(typ.Args, ContainsUnknown)
	case *UnionType:
		if typ == nil {
			return false
		}
		return slices.ContainsFunc(typ.Types, ContainsUnknown)
	case *FunctionType:
		if typ == nil {
			return false
		}
		for _, p := range typ.Params {
			if p.Type != nil && ContainsUnknown(p.Type) {
				return true
			}
		}
		if typ.Return != nil && ContainsUnknown(typ.Return) {
			return true
		}
	}
	return false
}

// Simplify reduces a type and its nested components to canonical form.
// - Flattens nested unions
// - Removes duplicate union members
// - Unwraps single-element unions
// - Recursively simplifies generic arguments and function parameter/return types
func Simplify(t TypeRef) TypeRef {
	if t == nil {
		return nil
	}
	switch typ := t.(type) {
	case *UnionType:
		if typ == nil {
			return nil
		}
		simplified := make([]TypeRef, 0, len(typ.Types))
		for _, member := range typ.Types {
			if member == nil {
				continue
			}
			simplified = append(simplified, Simplify(member))
		}
		return Union(simplified...)
	case *NamedType:
		if typ == nil || len(typ.Args) == 0 {
			return t
		}
		args := make([]TypeRef, len(typ.Args))
		for i, arg := range typ.Args {
			args[i] = Simplify(arg)
		}
		return &NamedType{Name: typ.Name, Args: args}
	case *FunctionType:
		if typ == nil {
			return nil
		}
		var params []ParamType
		if len(typ.Params) > 0 {
			params = make([]ParamType, len(typ.Params))
			for i, p := range typ.Params {
				p.Type = Simplify(p.Type)
				params[i] = p
			}
		}
		return &FunctionType{
			Params:    params,
			AnyParams: typ.AnyParams,
			Return:    Simplify(typ.Return),
		}
	default:
		return t
	}
}
