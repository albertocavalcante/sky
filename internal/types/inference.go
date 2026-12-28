package types

import (
	"strconv"
	"strings"

	"github.com/bazel-contrib/buildtools/v10/build"
)

// InferExprTypeInScope infers the type of a Starlark expression that appears
// in scope. A name bound there hides the builtin of the same name; a nil scope
// binds nothing.
// Returns Unknown if the type cannot be determined.
func InferExprTypeInScope(expr build.Expr, scope *Scope) TypeRef {
	return scope.infer(expr)
}

func (s *Scope) infer(expr build.Expr) TypeRef {
	if expr == nil {
		return Unknown()
	}

	switch e := expr.(type) {
	case *build.ParenExpr:
		return s.infer(e.X)

	case *build.LiteralExpr:
		return inferLiteral(e)

	case *build.StringExpr:
		return Str()

	case *build.ListExpr:
		return s.inferList(e)

	case *build.DictExpr:
		return s.inferDict(e)

	case *build.TupleExpr:
		return s.inferTuple(e)

	case *build.SetExpr:
		return s.inferSet(e)

	case *build.CallExpr:
		return s.inferCall(e)

	case *build.BinaryExpr:
		return s.inferBinary(e)

	case *build.UnaryExpr:
		return s.inferUnary(e)

	case *build.IndexExpr:
		return s.inferIndex(e)

	case *build.SliceExpr:
		return s.inferSlice(e)

	case *build.Comprehension:
		return s.inferComprehension(e)

	case *build.ConditionalExpr:
		return s.inferConditional(e)

	case *build.Ident:
		if s.binds(e.Name) {
			return Unknown()
		}
		// Check for builtin constants
		switch e.Name {
		case "True", "False":
			return Bool()
		case "None":
			return None()
		}
		// For general identifiers, we would need scope information
		return Unknown()

	default:
		return Unknown()
	}
}

// inferLiteral infers the type of a literal expression (int, float, bool).
func inferLiteral(e *build.LiteralExpr) TypeRef {
	token := e.Token

	// Boolean literals
	if token == "True" || token == "False" {
		return Bool()
	}

	// Hex, octal and binary integer literals may contain 'e'/'E' digits.
	if len(token) > 1 && token[0] == '0' && strings.ContainsRune("xXoObB", rune(token[1])) {
		return Int()
	}

	// Float: contains decimal point or exponent
	if strings.Contains(token, ".") ||
		strings.ContainsAny(token, "eE") {
		return Float()
	}

	// Otherwise, it's an integer
	return Int()
}

// inferList infers the type of a list literal.
func (s *Scope) inferList(e *build.ListExpr) TypeRef {
	if len(e.List) == 0 {
		return List(Empty())
	}

	var types []TypeRef
	for _, elem := range e.List {
		types = append(types, s.infer(elem))
	}
	return List(Union(types...))
}

// inferDict infers the type of a dict literal.
func (s *Scope) inferDict(e *build.DictExpr) TypeRef {
	if len(e.List) == 0 {
		return Dict(Empty(), Empty())
	}

	var keys, values []TypeRef
	for _, item := range e.List {
		keys = append(keys, s.infer(item.Key))
		values = append(values, s.infer(item.Value))
	}
	return Dict(Union(keys...), Union(values...))
}

// inferTuple infers the type of a tuple literal.
func (s *Scope) inferTuple(e *build.TupleExpr) TypeRef {
	elemTypes := make([]TypeRef, len(e.List))
	for i, elem := range e.List {
		elemTypes[i] = s.infer(elem)
	}
	return Tuple(elemTypes...)
}

// inferSet infers the type of a set literal.
func (s *Scope) inferSet(e *build.SetExpr) TypeRef {
	if len(e.List) == 0 {
		return Set(Empty())
	}

	var types []TypeRef
	for _, elem := range e.List {
		types = append(types, s.infer(elem))
	}
	return Set(Union(types...))
}

// inferCall infers the type of a function call.
func (s *Scope) inferCall(e *build.CallExpr) TypeRef {
	switch fn := e.X.(type) {
	case *build.Ident:
		if s.binds(fn.Name) {
			// A user binding hides the builtin; its result type is not known.
			return Unknown()
		}
		// Calls whose result type depends on their arguments take
		// precedence over the generic builtin return table.
		switch fn.Name {
		case "abs":
			if len(e.List) == 1 {
				// abs keeps the numeric type of its argument.
				if argType := s.infer(e.List[0]); isNumericType(argType) {
					return argType
				}
			}
			return Unknown()
		case "list":
			// If argument is known, we might be able to infer element type
			if len(e.List) > 0 {
				argType := s.infer(e.List[0])
				if elemType := IterElementType(argType); elemType != nil {
					return List(elemType)
				}
			}
		case "dict":
			// dict() with keyword args
			if len(e.List) > 0 {
				// Check if arguments are all keyword assignments
				allKeyword := true
				var valTypes []TypeRef
				for _, arg := range e.List {
					assign, ok := arg.(*build.AssignExpr)
					if !ok {
						allKeyword = false
						break
					}
					valType := s.infer(assign.RHS)
					if valType.IsUnknown() {
						// One unknown value makes the whole value type unknown.
						valTypes = []TypeRef{Unknown()}
						continue
					}
					if len(valTypes) == 1 && valTypes[0].IsUnknown() {
						continue
					}
					valTypes = append(valTypes, valType)
				}
				if allKeyword && len(valTypes) > 0 {
					// Every keyword contributes: dict(a=1, b="s") has int | str values.
					return Dict(Str(), Union(valTypes...))
				}
			}
		case "tuple":
			if len(e.List) > 0 {
				// tuple(x) keeps the arity of a tuple argument; otherwise the
				// length is unknown, so the result is an unspecialized tuple.
				argType := s.infer(e.List[0])
				if n, ok := argType.(*NamedType); ok && n.Name == "tuple" {
					return argType
				}
				return Tuple()
			}
		case "set":
			if len(e.List) > 0 {
				argType := s.infer(e.List[0])
				if elemType := IterElementType(argType); elemType != nil {
					return Set(elemType)
				}
			}
		case "struct":
			return &NamedType{Name: "struct"}
		case "depset":
			if len(e.List) > 0 {
				argType := s.infer(e.List[0])
				if elemType := IterElementType(argType); elemType != nil {
					return &NamedType{Name: "depset", Args: []TypeRef{elemType}}
				}
			}
			return &NamedType{Name: "depset", Args: []TypeRef{Unknown()}}
		}

		// Fall back to the generic builtin return table.
		if ret := BuiltinReturnType(fn.Name); ret != nil {
			return ret
		}

	case *build.DotExpr:
		// Method calls: x.method()
		// We could infer based on known method return types
		return s.inferMethodCall(fn, e.List)
	}

	return Unknown()
}

// stringMethods records return types for methods of known string receivers.
var stringMethods = map[string]TypeRef{
	"capitalize":   Str(),
	"count":        Int(),
	"endswith":     Bool(),
	"find":         Int(),
	"format":       Str(),
	"index":        Int(),
	"isalnum":      Bool(),
	"isalpha":      Bool(),
	"isdigit":      Bool(),
	"islower":      Bool(),
	"isspace":      Bool(),
	"istitle":      Bool(),
	"isupper":      Bool(),
	"join":         Str(),
	"lower":        Str(),
	"lstrip":       Str(),
	"partition":    Tuple(Str(), Str(), Str()),
	"removeprefix": Str(),
	"removesuffix": Str(),
	"replace":      Str(),
	"rfind":        Int(),
	"rindex":       Int(),
	"rpartition":   Tuple(Str(), Str(), Str()),
	"rsplit":       List(Str()),
	"rstrip":       Str(),
	"split":        List(Str()),
	"splitlines":   List(Str()),
	"startswith":   Bool(),
	"strip":        Str(),
	"title":        Str(),
	"upper":        Str(),
}

// inferMethodCall infers the return type for a known receiver.
func (s *Scope) inferMethodCall(dot *build.DotExpr, args []build.Expr) TypeRef {
	recv, ok := s.infer(dot.X).(*NamedType)
	if !ok {
		return Unknown()
	}
	method := dot.Name
	if recv.Name == "str" {
		if ret, ok := stringMethods[method]; ok {
			return cloneType(ret)
		}
		return Unknown()
	}
	if recv.Name == "list" {
		switch method {
		case "append", "extend", "insert", "remove", "clear", "reverse":
			return None()
		case "pop":
			if len(recv.Args) > 0 {
				return recv.Args[0]
			}
			return Unknown()
		case "index", "count":
			return Int()
		case "copy":
			return recv
		}
	}
	if recv.Name == "dict" {
		key, value := Unknown(), Unknown()
		if len(recv.Args) > 0 {
			key = recv.Args[0]
		}
		if len(recv.Args) > 1 {
			value = recv.Args[1]
		}
		switch method {
		case "keys":
			return List(key)
		case "values":
			return List(value)
		case "items":
			return List(Tuple(key, value))
		case "popitem":
			return Tuple(key, value)
		case "update", "clear":
			return None()
		case "get", "setdefault", "pop":
			if len(args) > 1 {
				return Union(value, s.infer(args[1]))
			}
			if method == "get" || method == "setdefault" {
				return Union(value, None())
			}
			return value
		}
	}
	return Unknown()
}

// inferBinary infers the type of a binary operation.
func (s *Scope) inferBinary(e *build.BinaryExpr) TypeRef {
	op := e.Op

	// Comparison operators always return bool
	switch op {
	case "==", "!=", "<", ">", "<=", ">=", "in", "not in", "is", "is not":
		return Bool()
	case "and", "or":
		// Logical operators return one of the operands
		// In Starlark, 'and' returns the first falsy or the last value
		// 'or' returns the first truthy or the last value
		// For type inference, we can say it returns one of the types
		leftType := s.infer(e.X)
		rightType := s.infer(e.Y)
		if leftType.Equal(rightType) {
			return leftType
		}
		return Union(leftType, rightType)
	}

	leftType := s.infer(e.X)
	rightType := s.infer(e.Y)

	switch op {
	case "+":
		// String concatenation
		if isStringType(leftType) && isStringType(rightType) {
			return Str()
		}
		// List concatenation
		if isListType(leftType) && isListType(rightType) {
			return mergeCollections(leftType, rightType, e.X, e.Y)
		}
		if l, ok := leftType.(*NamedType); ok && l.Name == "tuple" {
			if r, ok := rightType.(*NamedType); ok && r.Name == "tuple" {
				if (len(l.Args) == 0 && !isEmptyTuple(e.X)) || (len(r.Args) == 0 && !isEmptyTuple(e.Y)) {
					return Tuple()
				}
				return Tuple(append(append([]TypeRef{}, l.Args...), r.Args...)...)
			}
		}
		// Numeric addition
		if isNumericType(leftType) && isNumericType(rightType) {
			// If either is float, result is float
			if isFloatType(leftType) || isFloatType(rightType) {
				return Float()
			}
			return Int()
		}

	case "-", "*", "//", "%":
		// Numeric operations
		if isNumericType(leftType) && isNumericType(rightType) {
			if isFloatType(leftType) || isFloatType(rightType) {
				return Float()
			}
			return Int()
		}
		if op == "%" && isStringType(leftType) {
			return Str()
		}
		if op == "-" && isSetType(leftType) && isSetType(rightType) {
			return leftType
		}
		multiplier := e.Y
		if op == "*" && isIntType(leftType) {
			leftType, rightType = rightType, leftType
			multiplier = e.X
		}
		if op == "*" && isIntType(rightType) {
			if n, ok := leftType.(*NamedType); ok && n.Name == "tuple" {
				count, known := integerIndex(multiplier)
				if !known {
					return Unknown()
				}
				if count <= 0 {
					return Tuple()
				}
				if count > 1024 || int64(len(n.Args)) > 1024/count {
					return Unknown()
				}
				var elems []TypeRef
				for range count {
					elems = append(elems, n.Args...)
				}
				return Tuple(elems...)
			}
		}
		// String repetition
		if op == "*" && isStringType(leftType) && isIntType(rightType) {
			return Str()
		}
		if op == "*" && isListType(leftType) && isIntType(rightType) {
			return leftType
		}

	case "/":
		// Division always returns float in Python 3 style
		return Float()

	case "|":
		// Dict merge (Python 3.9+)
		if isDictType(leftType) && isDictType(rightType) {
			return mergeCollections(leftType, rightType, e.X, e.Y)
		}
		// Set union
		if isSetType(leftType) && isSetType(rightType) {
			return mergeCollections(leftType, rightType, e.X, e.Y)
		}
		// Bitwise or for ints
		if isIntType(leftType) && isIntType(rightType) {
			return Int()
		}

	case "&", "^":
		// Set operations or bitwise
		if isSetType(leftType) && isSetType(rightType) {
			return mergeCollections(leftType, rightType, e.X, e.Y)
		}
		if isIntType(leftType) && isIntType(rightType) {
			return Int()
		}

	case "<<", ">>":
		// Bit shifts
		return Int()
	}

	return Unknown()
}

// inferUnary infers the type of a unary operation.
func (s *Scope) inferUnary(e *build.UnaryExpr) TypeRef {
	switch e.Op {
	case "not":
		return Bool()
	case "-", "+":
		innerType := s.infer(e.X)
		if isNumericType(innerType) {
			return innerType
		}
		return Unknown()
	case "~":
		return Int()
	}
	return Unknown()
}

// inferIndex infers the type of an index expression (e.g., x[i]).
func (s *Scope) inferIndex(e *build.IndexExpr) TypeRef {
	baseType := s.infer(e.X)

	// String indexing returns string
	if isStringType(baseType) {
		return Str()
	}

	// List and range indexing return the element type
	if elemType := ElementType(baseType); (isListType(baseType) || isRangeType(baseType)) && elemType != nil {
		return elemType
	}

	// Dict indexing returns value type
	if named, ok := baseType.(*NamedType); ok && named.Name == "dict" && len(named.Args) > 1 {
		return named.Args[1]
	}

	if named, ok := baseType.(*NamedType); ok && named.Name == "tuple" && len(named.Args) > 0 {
		if n, ok := integerIndex(e.Y); ok {
			if n < 0 {
				n += int64(len(named.Args))
			}
			if n >= 0 && n < int64(len(named.Args)) {
				return named.Args[n]
			}
			return Unknown()
		}
		return Union(named.Args...)
	}

	return Unknown()
}

// inferSlice infers the type of a slice expression (e.g., x[i:j]).
func (s *Scope) inferSlice(e *build.SliceExpr) TypeRef {
	baseType := s.infer(e.X)

	// Slicing preserves the collection type
	if isStringType(baseType) {
		return Str()
	}
	if isListType(baseType) || isRangeType(baseType) {
		return baseType
	}
	if named, ok := baseType.(*NamedType); ok && named.Name == "tuple" {
		// Arity of the result is unknown: return an unspecialized tuple.
		return Tuple()
	}

	return Unknown()
}

// inferComprehension infers the type of a list/dict/set comprehension.
func (s *Scope) inferComprehension(e *build.Comprehension) TypeRef {
	s = s.newComprehensionScope(e)
	// Determine if it's a list, dict, or set comprehension
	// based on the body expression
	switch body := e.Body.(type) {
	case *build.KeyValueExpr:
		// Dict comprehension
		keyType := s.infer(body.Key)
		valType := s.infer(body.Value)
		return Dict(keyType, valType)
	default:
		// List comprehension (or generator)
		elemType := s.infer(e.Body)
		// Check if curly braces indicate set comprehension
		// The AST doesn't distinguish easily, so we assume list
		if e.Curly {
			return Set(elemType)
		}
		return List(elemType)
	}
}

// inferConditional infers the type of a conditional expression (x if cond else y).
func (s *Scope) inferConditional(e *build.ConditionalExpr) TypeRef {
	thenType := s.infer(e.Then)
	elseType := s.infer(e.Else)

	if thenType.Equal(elseType) {
		return thenType
	}
	return Union(thenType, elseType)
}

// Type checking helpers

func isStringType(t TypeRef) bool {
	if named, ok := t.(*NamedType); ok {
		return named.Name == "str"
	}
	return false
}

func isIntType(t TypeRef) bool {
	if named, ok := t.(*NamedType); ok {
		return named.Name == "int"
	}
	return false
}

func isFloatType(t TypeRef) bool {
	if named, ok := t.(*NamedType); ok {
		return named.Name == "float"
	}
	return false
}

func isNumericType(t TypeRef) bool {
	return isIntType(t) || isFloatType(t)
}

func isListType(t TypeRef) bool {
	if named, ok := t.(*NamedType); ok {
		return named.Name == "list"
	}
	return false
}

func isRangeType(t TypeRef) bool {
	if named, ok := t.(*NamedType); ok {
		return named.Name == "range"
	}
	return false
}

func isDictType(t TypeRef) bool {
	if named, ok := t.(*NamedType); ok {
		return named.Name == "dict"
	}
	return false
}

func isSetType(t TypeRef) bool {
	if named, ok := t.(*NamedType); ok {
		return named.Name == "set"
	}
	return false
}

// mergeCollections combines generic arguments; empty literals contribute no elements.
func mergeCollections(left, right TypeRef, x, y build.Expr) TypeRef {
	l, lok := left.(*NamedType)
	r, rok := right.(*NamedType)
	if !lok || !rok || l.Name != r.Name || len(l.Args) != len(r.Args) {
		return Unknown()
	}
	if _, empty := isEmptyContainer(left); empty || isEmptyLiteral(x) {
		return right
	}
	if _, empty := isEmptyContainer(right); empty || isEmptyLiteral(y) {
		return left
	}
	args := make([]TypeRef, len(l.Args))
	for i := range args {
		args[i] = Union(l.Args[i], r.Args[i])
	}
	return &NamedType{Name: l.Name, Args: args}
}
func isEmptyLiteral(e build.Expr) bool {
	switch x := e.(type) {
	case *build.ListExpr:
		return len(x.List) == 0
	case *build.DictExpr:
		return len(x.List) == 0
	case *build.SetExpr:
		return len(x.List) == 0
	case *build.ParenExpr:
		return isEmptyLiteral(x.X)
	}
	return false
}

func integerIndex(expr build.Expr) (int64, bool) {
	sign := int64(1)
	if unary, ok := expr.(*build.UnaryExpr); ok {
		if unary.Op != "-" && unary.Op != "+" {
			return 0, false
		}
		if unary.Op == "-" {
			sign = -1
		}
		expr = unary.X
	}
	lit, ok := expr.(*build.LiteralExpr)
	if !ok {
		return 0, false
	}
	value, err := strconv.ParseInt(lit.Token, 0, 64)
	if err != nil {
		return 0, false
	}
	return sign * value, true
}

// isEmptyTuple identifies syntactically empty tuples; an unparameterized
// tuple type from an arbitrary iterable has unknown arity.
func isEmptyTuple(e build.Expr) bool {
	switch v := e.(type) {
	case *build.TupleExpr:
		return len(v.List) == 0
	case *build.ParenExpr:
		return isEmptyTuple(v.X)
	case *build.CallExpr:
		id, ok := v.X.(*build.Ident)
		return ok && id.Name == "tuple" && len(v.List) == 0
	}
	return false
}
