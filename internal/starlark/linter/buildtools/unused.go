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
