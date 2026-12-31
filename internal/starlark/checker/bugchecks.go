package checker

import (
	"fmt"

	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
)

// checkStaticBugs runs Category A P0 static bug detectors on a resolved file:
//   - type-compare-nonstring (A5): type(x) == list / dict / str / ... / None
//   - unhashable-element     (A7): literal list/dict as dict key or set/depset element
//   - frozen-global-mutation (A3): mutating a module-level container in a post-freeze def
func (c *Checker) checkStaticBugs(f *syntax.File) []Diagnostic {
	sev := c.staticBugSeverity(f)
	var diagnostics []Diagnostic
	syntax.Walk(f, func(n syntax.Node) bool {
		if isAssertFailsCall(n) {
			return false
		}
		switch n := n.(type) {
		case *syntax.BinaryExpr:
			if d, ok := checkTypeCompareNonString(n, sev); ok {
				diagnostics = append(diagnostics, d)
			}
		case *syntax.DictExpr:
			diagnostics = append(diagnostics, checkUnhashableDictKeys(n, sev)...)
		case *syntax.CallExpr:
			diagnostics = append(diagnostics, checkUnhashableSetElements(n, sev)...)
		}
		return true
	})

	if !c.opts.Syntax.NoDef && !c.opts.Syntax.NoFunctions {
		diagnostics = append(diagnostics, checkFrozenGlobalMutation(f, sev)...)
	}
	return diagnostics
}

// isAssertFailsCall reports whether n is a call to assert.fails(...), which
// intentionally evaluates expressions expected to fail at runtime in tests.
func isAssertFailsCall(n syntax.Node) bool {
	call, ok := n.(*syntax.CallExpr)
	if !ok {
		return false
	}
	dot, ok := unparen(call.Fn).(*syntax.DotExpr)
	if !ok || dot.Name.Name != "fails" {
		return false
	}
	recv, ok := unparen(dot.X).(*syntax.Ident)
	return ok && recv.Name == "assert"
}

// isBuiltinBinding reports whether id resolves to a universal or predeclared
// name (not shadowed by a local, cell, free, global, or undefined binding).
func isBuiltinBinding(id *syntax.Ident) bool {
	b, ok := id.Binding.(*resolve.Binding)
	return ok && (b.Scope == resolve.Universal || b.Scope == resolve.Predeclared)
}

// nonStringTypeNames maps Starlark builtin type/constant names that are never
// strings to the string that type(...) actually returns for values of that kind.
var nonStringTypeNames = map[string]string{
	"list":   "list",
	"dict":   "dict",
	"str":    "string",
	"int":    "int",
	"bool":   "bool",
	"tuple":  "tuple",
	"set":    "set",
	"float":  "float",
	"depset": "depset",
	"None":   "NoneType",
}

// checkTypeCompareNonString detects type(x) == rhs / type(x) != rhs (and
// reversed) where type resolves to the builtin and rhs resolves to a
// non-string builtin or None (A5).
func checkTypeCompareNonString(bin *syntax.BinaryExpr, sev Severity) (Diagnostic, bool) {
	if bin.Op != syntax.EQL && bin.Op != syntax.NEQ {
		return Diagnostic{}, false
	}

	var rhsName, expectedType string
	switch {
	case isBuiltinTypeCall(bin.X):
		var ok bool
		rhsName, expectedType, ok = nonStringTypeTarget(bin.Y)
		if !ok {
			return Diagnostic{}, false
		}
	case isBuiltinTypeCall(bin.Y):
		var ok bool
		rhsName, expectedType, ok = nonStringTypeTarget(bin.X)
		if !ok {
			return Diagnostic{}, false
		}
	default:
		return Diagnostic{}, false
	}

	always := "False"
	opStr := "=="
	if bin.Op == syntax.NEQ {
		always = "True"
		opStr = "!="
	}
	suggestion := fmt.Sprintf("use %s %q", opStr, expectedType)
	if rhsName == "None" {
		suggestion = fmt.Sprintf("use %s %q or compare the value directly with None", opStr, expectedType)
	}

	start, end := bin.Span()
	return Diagnostic{
		Pos:      start,
		End:      end,
		Severity: sev,
		Code:     "type-compare-nonstring",
		Message:  fmt.Sprintf("type() returns a string; comparing with %s is always %s (%s)", rhsName, always, suggestion),
	}, true
}

func isBuiltinTypeCall(e syntax.Expr) bool {
	call, ok := unparen(e).(*syntax.CallExpr)
	if !ok || len(call.Args) != 1 {
		return false
	}
	// Reject *args, **kwargs, or keyword argument forms like type(x=1).
	switch arg := call.Args[0].(type) {
	case *syntax.UnaryExpr:
		if arg.Op == syntax.STAR || arg.Op == syntax.STARSTAR {
			return false
		}
	case *syntax.BinaryExpr:
		if arg.Op == syntax.EQ {
			return false
		}
	}
	fn, ok := unparen(call.Fn).(*syntax.Ident)
	return ok && fn.Name == "type" && isBuiltinBinding(fn)
}

func nonStringTypeTarget(e syntax.Expr) (name, expectedType string, ok bool) {
	id, ok := unparen(e).(*syntax.Ident)
	if !ok || !isBuiltinBinding(id) {
		return "", "", false
	}
	expectedType, ok = nonStringTypeNames[id.Name]
	if !ok {
		return "", "", false
	}
	return id.Name, expectedType, true
}

// unhashableLiteralKind reports whether e is a literal list or dict expression.
func unhashableLiteralKind(e syntax.Expr) (string, bool) {
	switch unparen(e).(type) {
	case *syntax.ListExpr:
		return "list", true
	case *syntax.DictExpr:
		return "dict", true
	default:
		return "", false
	}
}

// checkUnhashableDictKeys reports literal list or dict keys in a DictExpr (A7).
func checkUnhashableDictKeys(dict *syntax.DictExpr, sev Severity) []Diagnostic {
	var diagnostics []Diagnostic
	for _, entry := range dict.List {
		de, ok := entry.(*syntax.DictEntry)
		if !ok {
			continue
		}
		if kind, bad := unhashableLiteralKind(de.Key); bad {
			start, end := de.Key.Span()
			diagnostics = append(diagnostics, Diagnostic{
				Pos:      start,
				End:      end,
				Severity: sev,
				Code:     "unhashable-element",
				Message:  fmt.Sprintf("unhashable %s literal cannot be used as a dict key", kind),
			})
		}
	}
	return diagnostics
}

// checkUnhashableSetElements reports literal list or dict elements passed directly
// inside a list literal to unshadowed set([...]) or depset([...]) (A7).
func checkUnhashableSetElements(call *syntax.CallExpr, sev Severity) []Diagnostic {
	fn, ok := unparen(call.Fn).(*syntax.Ident)
	if !ok || (fn.Name != "set" && fn.Name != "depset") || !isBuiltinBinding(fn) {
		return nil
	}

	var listArg *syntax.ListExpr
	for i, arg := range call.Args {
		switch a := arg.(type) {
		case *syntax.UnaryExpr:
			if a.Op == syntax.STAR || a.Op == syntax.STARSTAR {
				continue
			}
			if i == 0 {
				if l, ok := unparen(arg).(*syntax.ListExpr); ok {
					listArg = l
				}
			}
		case *syntax.BinaryExpr:
			if a.Op == syntax.EQ {
				if fn.Name == "depset" {
					if id, ok := a.X.(*syntax.Ident); ok && id.Name == "direct" {
						if l, ok := unparen(a.Y).(*syntax.ListExpr); ok {
							listArg = l
						}
					}
				}
				continue
			}
			if i == 0 {
				if l, ok := unparen(arg).(*syntax.ListExpr); ok {
					listArg = l
				}
			}
		default:
			if i == 0 {
				if l, ok := unparen(arg).(*syntax.ListExpr); ok {
					listArg = l
				}
			}
		}
	}
	if listArg == nil {
		return nil
	}

	var diagnostics []Diagnostic
	for _, elem := range listArg.List {
		if kind, bad := unhashableLiteralKind(elem); bad {
			start, end := elem.Span()
			diagnostics = append(diagnostics, Diagnostic{
				Pos:      start,
				End:      end,
				Severity: sev,
				Code:     "unhashable-element",
				Message:  fmt.Sprintf("unhashable %s literal cannot be an element of %s", kind, fn.Name),
			})
		}
	}
	return diagnostics
}

// mutatingContainerMethods is the set of in-place mutating methods on Starlark
// list, dict, and set containers.
var mutatingContainerMethods = map[string]bool{
	"append":     true,
	"extend":     true,
	"insert":     true,
	"pop":        true,
	"remove":     true,
	"clear":      true,
	"update":     true,
	"setdefault": true,
	"popitem":    true,
	"add":        true,
	"discard":    true,
}

// checkFrozenGlobalMutation conservatively flags mutations of module-level
// mutable containers inside defs that are NOT reachable from top-level
// module initialization statements (A3).
func checkFrozenGlobalMutation(f *syntax.File, sev Severity) []Diagnostic {
	topDefs, defByBinding := collectTopLevelDefs(f)
	if len(topDefs) == 0 {
		return nil
	}

	mutableGlobals := collectMutableGlobals(f)
	if len(mutableGlobals) == 0 {
		return nil
	}

	initReachable := findInitReachableDefs(f, defByBinding)

	var diagnostics []Diagnostic
	for _, def := range topDefs {
		b, ok := def.Name.Binding.(*resolve.Binding)
		if !ok || b.First == nil {
			continue
		}
		if initReachable[b.First] {
			continue
		}
		diagnostics = append(diagnostics, checkDefFrozenMutations(def, mutableGlobals, sev)...)
	}
	return diagnostics
}

// collectTopLevelDefs returns all global-scoped DefStmts (skipping nested defs
// inside function bodies) and indexes them by their resolver binding's First ident.
func collectTopLevelDefs(f *syntax.File) ([]*syntax.DefStmt, map[*syntax.Ident][]*syntax.DefStmt) {
	var defs []*syntax.DefStmt
	byBinding := make(map[*syntax.Ident][]*syntax.DefStmt)
	walkTopLevel(f, func(n syntax.Node) bool {
		def, ok := n.(*syntax.DefStmt)
		if !ok {
			return true
		}
		defs = append(defs, def)
		if b, ok := def.Name.Binding.(*resolve.Binding); ok && b.Scope == resolve.Global && b.First != nil {
			byBinding[b.First] = append(byBinding[b.First], def)
		}
		return false
	})
	return defs, byBinding
}

// walkTopLevel walks nodes executed at module top level, skipping DefStmt and
// LambdaExpr bodies while still visiting default parameter expressions.
func walkTopLevel(f *syntax.File, fn func(syntax.Node) bool) {
	var visit func(syntax.Node) bool
	visit = func(n syntax.Node) bool {
		if !fn(n) {
			return false
		}
		switch n := n.(type) {
		case *syntax.DefStmt:
			for _, p := range n.Params {
				syntax.Walk(p, visit)
			}
			return false
		case *syntax.LambdaExpr:
			for _, p := range n.Params {
				syntax.Walk(p, visit)
			}
			return false
		}
		return true
	}
	for _, stmt := range f.Stmts {
		syntax.Walk(stmt, visit)
	}
}

// collectMutableGlobals finds module-level bindings unambiguously initialized
// to mutable containers (list/dict literals, comprehensions, or unshadowed
// list()/dict()/set() calls) and maps each binding's First ident to its
// container kind ("list", "dict", "set").
func collectMutableGlobals(f *syntax.File) map[*syntax.Ident]string {
	kinds := make(map[*syntax.Ident]string)
	disqualified := make(map[*syntax.Ident]bool)

	var disqualifyTargets func(e syntax.Expr)
	disqualifyTargets = func(e syntax.Expr) {
		switch e := unparen(e).(type) {
		case *syntax.Ident:
			if b, ok := e.Binding.(*resolve.Binding); ok && b.Scope == resolve.Global && b.First != nil {
				disqualified[b.First] = true
			}
		case *syntax.TupleExpr:
			for _, elem := range e.List {
				disqualifyTargets(elem)
			}
		case *syntax.ListExpr:
			for _, elem := range e.List {
				disqualifyTargets(elem)
			}
		}
	}

	walkTopLevel(f, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.AssignStmt:
			switch n.Op {
			case syntax.EQ:
				if id, ok := unparen(n.LHS).(*syntax.Ident); ok {
					if b, ok := id.Binding.(*resolve.Binding); ok && b.Scope == resolve.Global && b.First != nil {
						if kind, ok := mutableContainerKind(n.RHS); ok {
							kinds[b.First] = kind
						} else {
							disqualified[b.First] = true
						}
					}
				} else {
					disqualifyTargets(n.LHS)
				}
			case syntax.PLUS_EQ, syntax.PIPE_EQ:
				// G += [...] / G |= {...} preserves container mutability.
			default:
				disqualifyTargets(n.LHS)
			}
		case *syntax.DefStmt:
			if b, ok := n.Name.Binding.(*resolve.Binding); ok && b.Scope == resolve.Global && b.First != nil {
				disqualified[b.First] = true
			}
		case *syntax.LoadStmt:
			for _, id := range n.To {
				if b, ok := id.Binding.(*resolve.Binding); ok && b.Scope == resolve.Global && b.First != nil {
					disqualified[b.First] = true
				}
			}
		case *syntax.ForStmt:
			disqualifyTargets(n.Vars)
		}
		return true
	})

	for first := range disqualified {
		delete(kinds, first)
	}
	return kinds
}

// mutableContainerKind returns the container kind ("list", "dict", "set") if e
// unambiguously constructs a mutable Starlark container.
func mutableContainerKind(e syntax.Expr) (string, bool) {
	switch e := unparen(e).(type) {
	case *syntax.ListExpr:
		return "list", true
	case *syntax.DictExpr:
		return "dict", true
	case *syntax.Comprehension:
		if e.Curly {
			return "dict", true
		}
		return "list", true
	case *syntax.CallExpr:
		fn, ok := unparen(e.Fn).(*syntax.Ident)
		if !ok || !isBuiltinBinding(fn) {
			return "", false
		}
		switch fn.Name {
		case "list", "dict", "set":
			return fn.Name, true
		}
	}
	return "", false
}

// deferredCallbackBuiltins are Bazel predeclared constructors that register
// Starlark callbacks to run after module load (when globals are frozen) rather
// than invoking them during top-level module evaluation.
var deferredCallbackBuiltins = map[string]bool{
	"rule":             true,
	"aspect":           true,
	"repository_rule":  true,
	"module_extension": true,
	"macro":            true,
	"transition":       true,
	"analysis_test":    true,
}

func isDeferredCallbackCall(n syntax.Node) bool {
	call, ok := n.(*syntax.CallExpr)
	if !ok {
		return false
	}
	fn, ok := unparen(call.Fn).(*syntax.Ident)
	return ok && deferredCallbackBuiltins[fn.Name] && isBuiltinBinding(fn)
}

// mayRunArguments reports whether call may run a function that it gets as an
// argument right away. Built-in functions don't, except those with a key.
func mayRunArguments(call *syntax.CallExpr) bool {
	fn := unparen(call.Fn)
	for dot, ok := fn.(*syntax.DotExpr); ok; dot, ok = fn.(*syntax.DotExpr) {
		fn = unparen(dot.X)
	}
	id, ok := fn.(*syntax.Ident)
	if !ok || !isBuiltinBinding(id) {
		return true
	}
	return id.Name == "sorted" || id.Name == "min" || id.Name == "max"
}

// findInitReachableDefs builds an intra-file call/reference graph over
// top-level defs and returns the set of def bindings reachable from top-level
// statements (including default parameter expressions). Bare function
// references passed to deferred Bazel callback constructors such as
// rule(implementation = _impl) do not mark the callback as init-reachable,
// unless they are passed to another call inside it that may run them.
func findInitReachableDefs(f *syntax.File, defByBinding map[*syntax.Ident][]*syntax.DefStmt) map[*syntax.Ident]bool {
	// Build adjacency edges: caller binding -> called/referenced top-level def bindings.
	edges := make(map[*syntax.Ident][]*syntax.Ident, len(defByBinding))
	for callerFirst, defs := range defByBinding {
		seen := make(map[*syntax.Ident]bool)
		addEdge := func(target *syntax.Ident) {
			if target != nil && !seen[target] {
				seen[target] = true
				edges[callerFirst] = append(edges[callerFirst], target)
			}
		}
		var walkBody func(n syntax.Node, inDeferred bool) bool
		walkBody = func(n syntax.Node, inDeferred bool) bool {
			switch n := n.(type) {
			case *syntax.CallExpr:
				addEdge(calledTopLevelDef(n, defByBinding))
				if !inDeferred && isDeferredCallbackCall(n) {
					for _, arg := range n.Args {
						syntax.Walk(arg, func(child syntax.Node) bool {
							return walkBody(child, true)
						})
					}
					return false
				}
				if inDeferred && mayRunArguments(n) {
					syntax.Walk(n.Fn, func(child syntax.Node) bool {
						return walkBody(child, true)
					})
					for _, arg := range n.Args {
						syntax.Walk(arg, func(child syntax.Node) bool {
							return walkBody(child, false)
						})
					}
					return false
				}
			case *syntax.Ident:
				if !inDeferred {
					addEdge(referencedTopLevelDef(n, defByBinding))
				}
			}
			return true
		}
		for _, def := range defs {
			for _, stmt := range def.Body {
				syntax.Walk(stmt, func(n syntax.Node) bool {
					return walkBody(n, false)
				})
			}
		}
	}

	// Collect roots called or referenced at top level (and in default expressions).
	reachable := make(map[*syntax.Ident]bool)
	var queue []*syntax.Ident
	addRoot := func(target *syntax.Ident) {
		if target != nil && !reachable[target] {
			reachable[target] = true
			queue = append(queue, target)
		}
	}
	var walkRoots func(n syntax.Node, inDeferred bool) bool
	walkRoots = func(n syntax.Node, inDeferred bool) bool {
		switch n := n.(type) {
		case *syntax.DefStmt:
			for _, p := range n.Params {
				syntax.Walk(p, func(child syntax.Node) bool {
					return walkRoots(child, false)
				})
			}
			return false
		case *syntax.LambdaExpr:
			for _, p := range n.Params {
				syntax.Walk(p, func(child syntax.Node) bool {
					return walkRoots(child, false)
				})
			}
			return false
		case *syntax.CallExpr:
			addRoot(calledTopLevelDef(n, defByBinding))
			if !inDeferred && isDeferredCallbackCall(n) {
				for _, arg := range n.Args {
					syntax.Walk(arg, func(child syntax.Node) bool {
						return walkRoots(child, true)
					})
				}
				return false
			}
			if inDeferred && mayRunArguments(n) {
				syntax.Walk(n.Fn, func(child syntax.Node) bool {
					return walkRoots(child, true)
				})
				for _, arg := range n.Args {
					syntax.Walk(arg, func(child syntax.Node) bool {
						return walkRoots(child, false)
					})
				}
				return false
			}
		case *syntax.Ident:
			if !inDeferred {
				addRoot(referencedTopLevelDef(n, defByBinding))
			}
		}
		return true
	}
	for _, stmt := range f.Stmts {
		syntax.Walk(stmt, func(n syntax.Node) bool {
			return walkRoots(n, false)
		})
	}

	// BFS over intra-file call/reference graph.
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, next := range edges[cur] {
			if !reachable[next] {
				reachable[next] = true
				queue = append(queue, next)
			}
		}
	}
	return reachable
}

func calledTopLevelDef(n syntax.Node, defByBinding map[*syntax.Ident][]*syntax.DefStmt) *syntax.Ident {
	call, ok := n.(*syntax.CallExpr)
	if !ok {
		return nil
	}
	fn, ok := unparen(call.Fn).(*syntax.Ident)
	if !ok {
		return nil
	}
	return referencedTopLevelDef(fn, defByBinding)
}

func referencedTopLevelDef(id *syntax.Ident, defByBinding map[*syntax.Ident][]*syntax.DefStmt) *syntax.Ident {
	b, ok := id.Binding.(*resolve.Binding)
	if !ok || b.Scope != resolve.Global || b.First == nil {
		return nil
	}
	if _, exists := defByBinding[b.First]; !exists {
		return nil
	}
	return b.First
}

// checkDefFrozenMutations walks a non-init-reachable def body and reports
// mutating method calls or subscript assignments targeting any binding in
// mutableGlobals.
func checkDefFrozenMutations(def *syntax.DefStmt, mutableGlobals map[*syntax.Ident]string, sev Severity) []Diagnostic {
	var diagnostics []Diagnostic
	for _, stmt := range def.Body {
		syntax.Walk(stmt, func(n syntax.Node) bool {
			if isAssertFailsCall(n) {
				return false
			}
			switch n := n.(type) {
			case *syntax.CallExpr:
				if d, ok := checkFrozenMethodCall(n, mutableGlobals, sev); ok {
					diagnostics = append(diagnostics, d)
				}
			case *syntax.AssignStmt:
				diagnostics = append(diagnostics, checkFrozenSubscriptAssign(n, mutableGlobals, sev)...)
			}
			return true
		})
	}
	return diagnostics
}

func checkFrozenMethodCall(call *syntax.CallExpr, mutableGlobals map[*syntax.Ident]string, sev Severity) (Diagnostic, bool) {
	dot, ok := unparen(call.Fn).(*syntax.DotExpr)
	if !ok || !mutatingContainerMethods[dot.Name.Name] {
		return Diagnostic{}, false
	}
	recv, ok := unparen(dot.X).(*syntax.Ident)
	if !ok {
		return Diagnostic{}, false
	}
	b, ok := recv.Binding.(*resolve.Binding)
	if !ok || b.Scope != resolve.Global || b.First == nil {
		return Diagnostic{}, false
	}
	kind, ok := mutableGlobals[b.First]
	if !ok {
		return Diagnostic{}, false
	}
	start, end := call.Span()
	return Diagnostic{
		Pos:      start,
		End:      end,
		Severity: sev,
		Code:     "frozen-global-mutation",
		Message:  fmt.Sprintf("cannot mutate frozen module-level %s %q via .%s() after module load", kind, recv.Name, dot.Name.Name),
	}, true
}

func checkFrozenSubscriptAssign(assign *syntax.AssignStmt, mutableGlobals map[*syntax.Ident]string, sev Severity) []Diagnostic {
	var diagnostics []Diagnostic
	var checkLHS func(e syntax.Expr)
	checkLHS = func(e syntax.Expr) {
		switch e := unparen(e).(type) {
		case *syntax.IndexExpr:
			root := e.X
			for {
				sub, ok := unparen(root).(*syntax.IndexExpr)
				if !ok {
					break
				}
				root = sub.X
			}
			recv, ok := unparen(root).(*syntax.Ident)
			if !ok {
				return
			}
			b, ok := recv.Binding.(*resolve.Binding)
			if !ok || b.Scope != resolve.Global || b.First == nil {
				return
			}
			kind, ok := mutableGlobals[b.First]
			if !ok {
				return
			}
			start, end := assign.Span()
			diagnostics = append(diagnostics, Diagnostic{
				Pos:      start,
				End:      end,
				Severity: sev,
				Code:     "frozen-global-mutation",
				Message:  fmt.Sprintf("cannot mutate frozen module-level %s %q via subscript assignment after module load", kind, recv.Name),
			})
		case *syntax.TupleExpr:
			for _, elem := range e.List {
				checkLHS(elem)
			}
		case *syntax.ListExpr:
			for _, elem := range e.List {
				checkLHS(elem)
			}
		}
	}
	checkLHS(assign.LHS)
	return diagnostics
}
