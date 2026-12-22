package dialectnames

import (
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/dialectfile"
)

// Lookup returns the declaration of a name such as "service" or "env.region".
func Lookup(d *dialectfile.Dialect, name string) (dialectfile.Name, bool) {
	names := d.Names
	for {
		first, rest, more := strings.Cut(name, ".")
		i := slices.IndexFunc(names, func(n dialectfile.Name) bool { return n.Name == first })
		if i < 0 {
			return dialectfile.Name{}, false
		}
		if !more {
			return names[i], true
		}
		if names[i].Of == nil {
			return dialectfile.Name{}, false
		}
		names, name = names[i].Of.Names, rest
	}
}

// Builtins returns the functions and values of a dialect. Modules has the namespaces.
func Builtins(d *dialectfile.Dialect) builtins.Builtins {
	var b builtins.Builtins
	for _, n := range d.Names {
		switch {
		case n.Kind == dialectfile.Function:
			b.Functions = append(b.Functions, Signature(n))
		case n.Of == nil:
			b.Globals = append(b.Globals, field(n))
		}
	}
	return b
}

// Modules returns the global namespaces of a dialect. Module has those inside them.
func Modules(d *dialectfile.Dialect) []builtins.TypeDef {
	var modules []builtins.TypeDef
	for _, n := range d.Names {
		if n.Of != nil {
			modules = append(modules, module(n.Name, n))
		}
	}
	return modules
}

// Module returns a namespace such as "os.path". Classes can refer to themselves, so
// there is no list of all.
func Module(d *dialectfile.Dialect, name string) (builtins.TypeDef, bool) {
	n, ok := Lookup(d, name)
	if !ok || n.Of == nil {
		return builtins.TypeDef{}, false
	}
	return module(name, n), true
}

func module(name string, n dialectfile.Name) builtins.TypeDef {
	m := builtins.TypeDef{Name: name, Doc: Doc(n)}
	for _, member := range n.Of.Names {
		if member.Kind == dialectfile.Function {
			m.Methods = append(m.Methods, Signature(member))
		} else {
			m.Fields = append(m.Fields, field(member))
		}
	}
	return m
}

// Doc returns the description of a name, or else of its class.
func Doc(n dialectfile.Name) string {
	if n.Doc == "" && n.Of != nil {
		return n.Of.Doc
	}
	return n.Doc
}

func field(n dialectfile.Name) builtins.Field {
	return builtins.Field{Name: n.Name, Type: n.Type, Doc: Doc(n)}
}

// Signature returns the signature of a function. A bare "/" and "*" are parameters
// with these names.
func Signature(n dialectfile.Name) builtins.Signature {
	s := builtins.Signature{Name: n.Name, Doc: n.Doc, ReturnType: n.Type}
	var last dialectfile.Param
	for _, p := range n.Params {
		if last.PositionalOnly && !p.PositionalOnly {
			s.Params = append(s.Params, builtins.Param{Name: "/"})
		}
		if p.KeywordOnly && !last.KeywordOnly && !last.Variadic {
			s.Params = append(s.Params, builtins.Param{Name: "*"})
		}
		s.Params = append(s.Params, builtins.Param{
			Name: p.Name, Type: p.Type, Default: p.Default, Required: p.Required, Variadic: p.Variadic, KWArgs: p.KWArgs,
		})
		last = p
	}
	if last.PositionalOnly {
		s.Params = append(s.Params, builtins.Param{Name: "/"})
	}
	return s
}
