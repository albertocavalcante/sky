package types

// builtinReturns maps builtin function names to their return types.
// This provides quick lookup for type inference.
var builtinReturns = map[string]TypeRef{
	// Core conversion builtins
	"str":   Str(),
	"int":   Int(),
	"bool":  Bool(),
	"float": Float(),
	"bytes": Bytes(),

	// Type constructors
	"list":  List(Unknown()),
	"dict":  Dict(Unknown(), Unknown()),
	"tuple": Tuple(),
	"set":   Set(Unknown()),

	// Sequence operations
	"len":       Int(),
	"range":     List(Int()),
	"sorted":    List(Unknown()),
	"reversed":  List(Unknown()),
	"zip":       List(Tuple()),
	"enumerate": List(Tuple(Int(), Unknown())),

	// Predicates
	"all":     Bool(),
	"any":     Bool(),
	"hasattr": Bool(),

	// Introspection
	"type":    Str(),
	"repr":    Str(),
	"hash":    Int(),
	"dir":     List(Str()),
	"getattr": Unknown(),

	// Aggregation (return type depends on args)
	"min": Unknown(),
	"max": Unknown(),
	"abs": Unknown(),

	// Output/control
	"print": None(),
	"fail":  None(),

	// String operations
	"ord": Int(),
	"chr": Str(),
}

// BuiltinReturnType returns the return type of a builtin function.
// Returns nil if the function is not a known builtin.
func BuiltinReturnType(name string) TypeRef {
	if t, ok := builtinReturns[name]; ok {
		return cloneType(t)
	}
	return nil
}

// cloneType prevents callers from mutating globally shared type metadata.
func cloneType(t TypeRef) TypeRef {
	switch v := t.(type) {
	case *NamedType:
		if v == nil {
			return nil
		}
		c := *v
		c.Args = make([]TypeRef, len(v.Args))
		for i, arg := range v.Args {
			c.Args[i] = cloneType(arg)
		}
		return &c
	case *UnionType:
		if v == nil {
			return nil
		}
		c := *v
		c.Types = make([]TypeRef, len(v.Types))
		for i, arg := range v.Types {
			c.Types[i] = cloneType(arg)
		}
		return &c
	case *FunctionType:
		if v == nil {
			return nil
		}
		c := *v
		c.Params = append([]ParamType(nil), v.Params...)
		for i := range c.Params {
			c.Params[i].Type = cloneType(c.Params[i].Type)
		}
		c.Return = cloneType(v.Return)
		return &c
	case *UnknownType:
		if v == nil {
			return nil
		}
		c := *v
		return &c
	case *NoneType:
		return None()
	case *AnyType:
		return Any()
	default:
		return nil
	}
}
