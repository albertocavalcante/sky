// Package dialectnames gives the checker the names of dialect files. It is apart from
// package choice, because a tool such as skyfmt needs the dialect of a file but not the
// names that it has.
package dialectnames

import (
	"slices"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/dialectfile"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// Provider knows the names of the dialects of a set and of those that Sky has built in.
type Provider struct{ Set *dialectfile.Set }

var _ builtins.EnvironmentProvider = Provider{}

// Environment implements builtins.EnvironmentProvider. All files of a dialect from a
// file see the same names.
func (p Provider) Environment(dialect string, kind filekind.Kind) (builtins.Environment, bool) {
	d := p.Set.Dialect(dialect)
	if d == nil {
		return predeclared.Provider{}.Environment(dialect, kind)
	}
	env := builtins.Environment{
		Names:             make([]string, len(d.Names)),
		While:             slices.Contains(d.Syntax, "while"),
		TopLevelControl:   slices.Contains(d.Syntax, "top_level_control"),
		GlobalReassign:    slices.Contains(d.Syntax, "global_reassign"),
		LoadBindsGlobally: slices.Contains(d.Syntax, "load_binds_globally"),
		Namespaces:        map[string]*builtins.Namespace{},
		Signatures:        signatures(d.Names),
	}
	var missing []string
	if d.NoSet {
		missing = append(missing, "set")
	}
	for _, name := range d.Implementation.NoNames {
		if !slices.Contains(missing, name) {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		env.MissingCore = missing
	}
	if d.Implementation.ReservesAssert {
		env.Syntax.ReservesAssert = true
		if env.Syntax.Files == "" {
			env.Syntax.Files = dialect + " files"
		}
	}
	if d.More {
		env.Openness = builtins.Open
	}
	done := map[*dialectfile.Type]*builtins.Namespace{}
	for i, name := range d.Names {
		env.Names[i] = name.Name
		if name.Of != nil {
			env.Namespaces[name.Name] = namespace(name.Of, done)
		}
	}
	return env, true
}

// signatures returns what the checker needs of the functions among the names. There, a
// bare "*" is a variadic parameter without a name. It has no form for "/", so the checker
// does not report a parameter before "/" that is passed by name.
func signatures(names []dialectfile.Name) map[string]builtins.Signature {
	all := map[string]builtins.Signature{}
	for _, n := range names {
		if n.Kind != dialectfile.Function {
			continue
		}
		sig := builtins.Signature{Name: n.Name}
		star := false
		for _, p := range n.Params {
			if p.KeywordOnly && !star {
				sig.Params = append(sig.Params, builtins.Param{Variadic: true})
			}
			star = star || p.KeywordOnly || p.Variadic
			sig.Params = append(sig.Params, builtins.Param{Name: p.Name, Required: p.Required, Variadic: p.Variadic, KWArgs: p.KWArgs})
		}
		all[n.Name] = sig
	}
	return all
}

// namespace converts a type once, because types can lead back to themselves. It keeps
// a list and does not call itself: a chain can have as many types as a file.
func namespace(t *dialectfile.Type, done map[*dialectfile.Type]*builtins.Namespace) *builtins.Namespace {
	get := func(t *dialectfile.Type) (n *builtins.Namespace, isNew bool) {
		if t == nil {
			return nil, false
		}
		if n := done[t]; n != nil {
			return n, false
		}
		n = &builtins.Namespace{
			Members:    make(map[string]*builtins.Namespace, len(t.Names)),
			Signatures: signatures(t.Names),
			Open:       t.More,
		}
		done[t] = n
		return n, true
	}
	first, isNew := get(t)
	if !isNew {
		return first
	}
	for todo := []*dialectfile.Type{t}; len(todo) > 0; {
		t := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for _, name := range t.Names {
			n, isNew := get(name.Of)
			done[t].Members[name.Name] = n
			if isNew {
				todo = append(todo, name.Of)
			}
		}
	}
	return first
}
