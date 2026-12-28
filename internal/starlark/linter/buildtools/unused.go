package buildtools

import (
	"maps"
	"slices"

	"github.com/bazel-contrib/buildtools/v10/build"
	"github.com/bazel-contrib/buildtools/v10/warn"
)

// changesAreUses drops false findings of the unused-variable check, a bug of
// buildtools 10.3.0: in `d = b["k"]` and `d.append(1)`, d is used to change b.
// It looks only at the names in one function, or in all statements outside of
// functions, and takes parameters and list(x) for shared values. So a few true
// findings are lost, for example if a function and one inside it use the same
// name.
func changesAreUses(check func(*build.File) []*warn.LinterFinding) func(*build.File) []*warn.LinterFinding {
	return func(f *build.File) []*warn.LinterFinding {
		found := check(f)
		if len(found) == 0 {
			return found
		}
		outside := &build.File{}
		scopes := []build.Expr{outside}
		for _, stmt := range f.Stmt {
			if _, ok := stmt.(*build.DefStmt); ok {
				scopes = append(scopes, stmt)
			} else {
				outside.Stmt = append(outside.Stmt, stmt)
			}
		}
		for _, scope := range scopes {
			changed, shared, nameAt := names{}, names{}, map[int]string{}
			build.Walk(scope, func(expr build.Expr, _ []build.Expr) {
				switch expr := expr.(type) {
				case *build.DefStmt:
					for _, param := range expr.Params {
						name, _ := build.GetParamName(param)
						shared[name] = true
					}
				case *build.Ident:
					nameAt[expr.NamePos.Byte] = expr.Name
				case *build.AssignExpr:
					switch expr.RHS.(type) {
					case *build.ListExpr, *build.DictExpr, *build.SetExpr, *build.Comprehension:
					default:
						maps.Copy(shared, targets(expr.LHS))
					}
				case *build.DotExpr:
					id, ok := expr.X.(*build.Ident)
					if ok && slices.Contains([]string{"append", "clear", "extend", "insert", "remove", "sort", "update"}, expr.Name) {
						changed[id.Name] = true
					}
				}
			})
			found = slices.DeleteFunc(found, func(finding *warn.LinterFinding) bool {
				name := nameAt[finding.Start.Byte]
				return changed[name] && shared[name]
			})
		}
		return found
	}
}

// firstIterableOutside shows the unused-variable check the scope of the
// first iterable. Buildtools 10.3.0 puts the whole comprehension in the
// scope of its loop variables. For this check alone, present
//
//	[x for x in xs if p(x)] as [xs, [x for x in [] if p(x)]]
//
// so its own scope handling still applies to lambdas, nested comprehensions
// and all later clauses. Restore the private tree before any other check.
func firstIterableOutside(check func(*build.File) []*warn.LinterFinding) func(*build.File) []*warn.LinterFinding {
	return func(f *build.File) []*warn.LinterFinding {
		var slots []*build.Expr
		build.WalkPointers(f, func(slot *build.Expr, _ []build.Expr) {
			if _, ok := (*slot).(*build.Comprehension); ok {
				slots = append(slots, slot)
			}
		})
		// Wrap inner expressions first: an iterable can itself be a comprehension.
		var undo []func()
		defer func() {
			for _, restore := range slices.Backward(undo) {
				restore()
			}
		}()
		for _, slot := range slices.Backward(slots) {
			comp, ok := (*slot).(*build.Comprehension)
			if !ok || len(comp.Clauses) == 0 {
				continue
			}
			first, ok := comp.Clauses[0].(*build.ForClause)
			if !ok {
				continue
			}
			source := first.X
			undo = append(undo, func() { *slot, first.X = comp, source })
			*slot = &build.ListExpr{List: []build.Expr{source, comp}}
			first.X = &build.ListExpr{}
		}
		return check(f)
	}
}
