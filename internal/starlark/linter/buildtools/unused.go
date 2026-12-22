package buildtools

import (
	"maps"
	"slices"

	"github.com/bazel-contrib/buildtools/v10/build"
	"github.com/bazel-contrib/buildtools/v10/warn"
)

// changesAreUses drops false findings of the unused-variable check, a bug of
// buildtools 10.3.0: in `d = b["k"]` and `d.append(1)`, d is used to change b.
// It looks only at the names in one top-level statement and takes list(x) for a
// shared value, so a few true findings are lost, for example if a function and
// one inside it use the same name.
func changesAreUses(check func(*build.File) []*warn.LinterFinding) func(*build.File) []*warn.LinterFinding {
	return func(f *build.File) []*warn.LinterFinding {
		found := check(f)
		if len(found) == 0 {
			return found
		}
		for _, stmt := range f.Stmt {
			changed, shared, nameAt := names{}, names{}, map[int]string{}
			build.Walk(stmt, func(expr build.Expr, _ []build.Expr) {
				switch expr := expr.(type) {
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
