package debugger

import (
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// A comprehension has its own scope, but its variables are locals of the function
// around it and keep their last value. So a frame can have two locals with one name,
// and only the source tells which of them the code at a position means.

type lineCol struct{ line, col int32 }

func at(pos syntax.Position) lineCol { return lineCol{pos.Line, pos.Col} }

func (p lineCol) before(q lineCol) bool {
	return p.line < q.line || p.line == q.line && p.col < q.col
}

// compScope is the source range in which the variables of a comprehension exist.
type compScope struct {
	start, end lineCol // the brackets
	// The first operand belongs to the scope around: [x for x in x].
	operandStart, operandEnd lineCol
}

func (s compScope) contains(p lineCol) bool {
	inOperand := !p.before(s.operandStart) && p.before(s.operandEnd)
	// At the opening bracket the comprehension has not started.
	return s.start.before(p) && p.before(s.end) && !inOperand
}

// compScopes returns the scope of each comprehension variable by the position of
// the variable.
func compScopes(file *syntax.File) map[lineCol]compScope {
	scopes := make(map[lineCol]compScope)
	syntax.Walk(file, func(n syntax.Node) bool {
		comp, ok := n.(*syntax.Comprehension)
		if !ok {
			return true
		}
		start, end := comp.Span()
		operandStart, operandEnd := comp.Clauses[0].(*syntax.ForClause).X.Span()
		scope := compScope{at(start), at(end), at(operandStart), at(operandEnd)}
		for _, clause := range comp.Clauses {
			if loop, ok := clause.(*syntax.ForClause); ok {
				syntax.Walk(loop.Vars, func(n syntax.Node) bool {
					if id, ok := n.(*syntax.Ident); ok {
						scopes[at(id.NamePos)] = scope
					}
					return true
				})
			}
		}
		return true
	})
	return scopes
}

// recordStubScopes keeps the scopes of a stub file, which package tester compiles.
func (a *Adapter) recordStubScopes(name string, src []byte) {
	file, err := syntax.LegacyFileOptions().Parse(name, src, 0)
	if err != nil {
		return // the tester reports it
	}
	scopes := compScopes(file)
	a.mu.Lock()
	a.compScopes[name] = scopes
	a.mu.Unlock()
}

type localVar struct {
	name  string
	value starlark.Value // nil if not assigned yet
}

// localsInScope returns the locals of fr that code at pos can name, each name once.
func (a *Adapter) localsInScope(fr starlark.DebugFrame, pos syntax.Position) []localVar {
	a.mu.Lock()
	scopes := a.compScopes[pos.Filename()] // not changed after it is stored
	a.mu.Unlock()

	var locals []localVar
	var starts []lineCol
	index := make(map[string]int, fr.NumLocals())
	for i := range fr.NumLocals() {
		binding, value := fr.Local(i)
		scope, inComp := scopes[at(binding.Pos)]
		if inComp && !scope.contains(at(pos)) {
			continue
		}
		local := localVar{binding.Name, value}
		j, seen := index[binding.Name]
		if !seen {
			index[binding.Name] = len(locals)
			locals = append(locals, local)
			starts = append(starts, scope.start)
		} else if starts[j].before(scope.start) { // the inner one hides the outer one
			locals[j], starts[j] = local, scope.start
		}
	}
	return locals
}
