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
	if len(imports) == 0 {
		return nil
	}
	resolveForCalls(f)
	var stores map[*syntax.Ident]int
	lookup := func(first *syntax.Ident) (builtins.Signature, bool) {
		sig, known := imports[first]
		if !known {
			return builtins.Signature{}, false
		}
		if stores == nil {
			stores = countBindingStores(f)
		}
		return sig, stores[first] == 1
	}
	return checkCalls(f, nil, lookup, nil, nil)
}

func (c *Checker) checkLocalCalls(f *syntax.File, idx *fileIndex) []Diagnostic {
	var sigCache map[*syntax.Ident]builtins.Signature
	var lookup func(*syntax.Ident) (builtins.Signature, bool)
	if len(idx.singleDefs) > 0 {
		lookup = func(first *syntax.Ident) (builtins.Signature, bool) {
			if sig, ok := sigCache[first]; ok {
				return sig, true
			}
			def, ok := idx.singleDefs[first]
			if !ok || def.Name != first {
				return builtins.Signature{}, false
			}
			if sigCache == nil {
				sigCache = make(map[*syntax.Ident]builtins.Signature)
			}
			sig := definitionSignature(def)
			sigCache[first] = sig
			return sig, true
		}
	}
	return checkCalls(f, idx, lookup, c.opts.Signatures, c.coreSignature)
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

func checkCalls(
	f *syntax.File,
	idx *fileIndex,
	lookupDef func(*syntax.Ident) (builtins.Signature, bool),
	host map[string]builtins.Signature,
	core func(string) (builtins.Signature, bool),
) []Diagnostic {
	if lookupDef == nil && len(host) == 0 && core == nil {
		return nil
	}
	var diags []Diagnostic
	checkCall := func(call *syntax.CallExpr) {
		if dot, ok := unparen(call.Fn).(*syntax.DotExpr); ok {
			if len(host) > 0 {
				if b := identBinding(dot.X); b != nil && b.Scope == resolve.Predeclared {
					name := unparen(dot.X).(*syntax.Ident).Name + "." + dot.Name.Name
					if sig, known := host[name]; known {
						diags = append(diags, checkArguments(call, name, sig)...)
					}
				}
			}
			return
		}
		id, ok := unparen(call.Fn).(*syntax.Ident)
		if !ok {
			return
		}
		binding, ok := id.Binding.(*resolve.Binding)
		if !ok {
			return
		}
		var sig builtins.Signature
		var known bool
		switch {
		case binding.Scope == resolve.Predeclared:
			sig, known = host[id.Name]
		case binding.Scope == resolve.Universal && core != nil:
			sig, known = core(id.Name)
		case lookupDef != nil:
			sig, known = lookupDef(binding.First)
		}
		if known {
			diags = append(diags, checkArguments(call, id.Name, sig)...)
		}
	}
	if idx != nil && !idx.hasAssertFails {
		for _, call := range idx.calls {
			checkCall(call)
		}
		return diags
	}
	syntax.Walk(f, func(n syntax.Node) bool {
		if isAssertFailsCall(n) {
			return false
		}
		if call, ok := n.(*syntax.CallExpr); ok {
			checkCall(call)
		}
		return true
	})
	return diags
}
