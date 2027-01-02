package checker

import (
	"strings"

	"go.starlark.net/resolve"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
)

// The workspace checker owns a separate parse. Only lexical bindings matter
// here. Leave host-name validation to the dialect-aware checker.
func resolveForCalls(f *syntax.File) {
	_ = resolve.File(f, func(string) bool { return true }, func(string) bool { return false })
}

// FunctionSignatures resolves a freshly parsed module and returns the
// signatures of top-level definitions whose bindings never change.
func FunctionSignatures(f *syntax.File) map[string]builtins.Signature {
	var sigs map[string]builtins.Signature
	var stores map[*syntax.Ident]int
	for _, stmt := range f.Stmts {
		def, ok := stmt.(*syntax.DefStmt)
		if !ok {
			continue
		}
		if sigs == nil {
			resolveForCalls(f)
			stores = countBindingStores(f)
			sigs = make(map[string]builtins.Signature)
		}
		if stores[def.Name] == 1 {
			sigs[def.Name.Name] = definitionSignature(def)
		}
	}
	return sigs
}

// CheckLoadedCalls resolves a freshly parsed caller and checks only calls
// bound to a known import. Keys are the local (To) identifiers of its loads.
func CheckLoadedCalls(f *syntax.File, imports map[*syntax.Ident]builtins.Signature) []Diagnostic {
	resolveForCalls(f)
	return checkCalls(f, imports, nil, nil, nil)
}

func (c *Checker) checkLocalCalls(f *syntax.File) []Diagnostic {
	definitions := make(map[*syntax.Ident]builtins.Signature)
	syntax.Walk(f, func(n syntax.Node) bool {
		if def, ok := n.(*syntax.DefStmt); ok {
			definitions[def.Name] = definitionSignature(def)
		}
		return true
	})
	return checkCalls(f, definitions, c.opts.Signatures, c.coreSignature, c.memberSignature)
}

// memberSignature returns the full name and the signature of a function of a predeclared
// namespace, such as os.path.join.
func (c *Checker) memberSignature(dot *syntax.DotExpr) (string, builtins.Signature, bool) {
	if len(c.opts.Namespaces) == 0 || c.opts.GuessedHost {
		return "", builtins.Signature{}, false
	}
	namespace, full := c.namespace(dot.X, maxNamespaceDepth)
	if namespace == nil {
		return "", builtins.Signature{}, false
	}
	sig, known := namespace.Signatures[dot.Name.Name]
	return full + "." + dot.Name.Name, sig, known
}

// coreSignature returns the signature of a core function that the file can
// call. Keys of Options.Universal that the host lacks are already removed.
func (c *Checker) coreSignature(name string) (builtins.Signature, bool) {
	dialect := strings.ToLower(c.opts.Dialect)
	if !c.opts.Universal[name] {
		return builtins.Signature{}, false
	}
	// Plain Starlark has the parameters of every host, and no deprecations.
	if c.opts.GuessedHost {
		dialect = "starlark"
	}
	return builtins.CoreSignature(dialect, name)
}

func checkCalls(f *syntax.File, definitions map[*syntax.Ident]builtins.Signature, host map[string]builtins.Signature, core func(string) (builtins.Signature, bool), member func(*syntax.DotExpr) (string, builtins.Signature, bool)) []Diagnostic {
	if len(definitions) == 0 && len(host) == 0 && core == nil {
		return nil
	}
	var stores map[*syntax.Ident]int
	var diags []Diagnostic
	syntax.Walk(f, func(n syntax.Node) bool {
		if isAssertFailsCall(n) {
			return false
		}
		call, ok := n.(*syntax.CallExpr)
		if !ok {
			return true
		}
		if dot, ok := unparen(call.Fn).(*syntax.DotExpr); ok {
			if b := identBinding(dot.X); b != nil && b.Scope == resolve.Predeclared {
				name := unparen(dot.X).(*syntax.Ident).Name + "." + dot.Name.Name
				if sig, known := host[name]; known {
					diags = append(diags, checkArguments(call, name, sig)...)
					return true
				}
			}
			if member != nil {
				if name, sig, known := member(dot); known {
					diags = append(diags, checkArguments(call, name, sig)...)
				}
			}
			return true
		}
		id, ok := unparen(call.Fn).(*syntax.Ident)
		if !ok {
			return true
		}
		binding, ok := id.Binding.(*resolve.Binding)
		if !ok {
			return true
		}
		sig, known := definitions[binding.First]
		if binding.Scope == resolve.Predeclared {
			sig, known = host[id.Name]
		} else if binding.Scope == resolve.Universal && core != nil {
			sig, known = core(id.Name)
		} else if known {
			if stores == nil {
				stores = countBindingStores(f)
			}
			known = stores[binding.First] == 1
		}
		if known {
			diags = append(diags, checkArguments(call, id.Name, sig)...)
		}
		return true
	})
	return diags
}
