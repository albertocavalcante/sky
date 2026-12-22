package buildtools

import (
	"slices"

	"github.com/bazel-contrib/buildtools/v10/build"
	"github.com/bazel-contrib/buildtools/v10/warn"
)

// annotated makes a check see type annotations as other code. Upstream does not
// find every name in a type, for example none in "a | None", so it calls a load that
// is only used there unused and offers to remove it. It also does not see that
// "x: int = 1" binds x.
func annotated(name string, check func(*build.File) []*warn.LinterFinding) func(*build.File) []*warn.LinterFinding {
	switch name {
	case "load", "unused-variable", "uninitialized", "redefined-variable", "ctx-args":
	default:
		return check
	}
	usesMatter := name == "load" || name == "unused-variable"
	return func(f *build.File) []*warn.LinterFinding {
		uses, targets := annotations(f)
		// The tree is private to the check, and restored for the next one.
		for _, assign := range targets {
			typed := assign.LHS
			assign.LHS = typed.(*build.TypedIdent).Ident
			defer func() { assign.LHS = typed }()
		}
		if !usesMatter || len(uses) == 0 {
			return check(f)
		}
		seen := *f
		seen.Stmt = append(slices.Clone(f.Stmt), &build.ListExpr{List: uses})
		found := check(&seen)
		for _, finding := range found {
			for i, r := range finding.Replacement {
				// Upstream replaces a statement through its slot in the list.
				if at := slices.IndexFunc(f.Stmt, func(stmt build.Expr) bool { return stmt == *r.Old }); at >= 0 {
					finding.Replacement[i].Old = &f.Stmt[at]
				}
			}
		}
		return found
	}
}

// annotations returns the names in the types of f and its annotated assignments.
func annotations(f *build.File) (names []build.Expr, targets []*build.AssignExpr) {
	collect := func(typ build.Expr) {
		if typ == nil {
			return
		}
		build.Walk(typ, func(expr build.Expr, _ []build.Expr) {
			if id, ok := expr.(*build.Ident); ok {
				names = append(names, id)
			}
		})
	}
	build.Walk(f, func(expr build.Expr, _ []build.Expr) {
		switch x := expr.(type) {
		case *build.DefStmt:
			collect(x.Type)
		case *build.TypedIdent:
			collect(x.Type)
		case *build.AssignExpr:
			if _, ok := x.LHS.(*build.TypedIdent); ok {
				targets = append(targets, x)
			}
		}
	})
	return names, targets
}
