package buildtools

import (
	"maps"
	"slices"

	"github.com/bazel-contrib/buildtools/v10/build"
	"github.com/bazel-contrib/buildtools/v10/warn"
)

// lambdasRunLater drops the findings of the uninitialized check for a name in
// the body of a lambda that the function can still set once the lambda exists.
// Upstream reads the body as if it ran where it is written. The default values
// of the parameters do run there, so their findings stay.
func lambdasRunLater(check func(*build.File) []*warn.LinterFinding) func(*build.File) []*warn.LinterFinding {
	return func(f *build.File) []*warn.LinterFinding {
		found := check(f)
		if len(found) == 0 {
			return found
		}
		s := laterSets{
			unset: make(map[int]bool, len(found)),
			fine:  make(map[int]bool),
			loops: make(map[*build.ForStmt]names),
		}
		for _, finding := range found {
			s.unset[finding.Start.Byte] = true
		}
		build.Walk(f, func(expr build.Expr, _ []build.Expr) {
			if def, ok := expr.(*build.DefStmt); ok {
				s.block(def.Body, nil, nil, nil)
			}
		})
		return slices.DeleteFunc(found, func(finding *warn.LinterFinding) bool {
			return s.fine[finding.Start.Byte]
		})
	}
}

// names is a set of names. It is never changed once made.
type names map[string]bool

func (n names) or(more names) names {
	if len(more) == 0 {
		return n
	}
	all := make(names, len(n)+len(more))
	maps.Copy(all, n)
	maps.Copy(all, more)
	return all
}

// laterSets goes through a function from its end to its start and keeps the
// names that the code after each statement can set.
type laterSets struct {
	unset map[int]bool             // Start offsets of the findings.
	fine  map[int]bool             // Those that a lambda reads and that can be set later.
	loops map[*build.ForStmt]names // What a round of a loop can set, once known.
}

// block returns the names that can be set from the start of stmts on. The code
// after stmts can set after, and the code that break and continue lead to can
// set onBreak and onContinue.
func (s *laterSets) block(stmts []build.Expr, after, onBreak, onContinue names) names {
	for _, stmt := range slices.Backward(stmts) {
		switch stmt := stmt.(type) {
		case *build.ReturnStmt:
			after = nil
			s.lambdas(stmt, after)
		case *build.BranchStmt:
			switch stmt.Token {
			case "break":
				after = onBreak
			case "continue":
				after = onContinue
			}
		case *build.CallExpr:
			if id, ok := stmt.X.(*build.Ident); ok && id.Name == "fail" {
				after = nil
			}
			s.lambdas(stmt, after)
		case *build.AssignExpr:
			// "h += 1" needs h to be set already.
			if stmt.Op == "=" {
				after = after.or(targets(stmt.LHS))
			}
			s.lambdas(stmt, after)
		case *build.DefStmt:
			after = after.or(names{stmt.Name: true})
			for _, param := range stmt.Params {
				s.lambdas(param, after)
			}
		case *build.IfStmt:
			onTrue := s.block(stmt.True, after, onBreak, onContinue)
			after = onTrue.or(s.block(stmt.False, after, onBreak, onContinue))
			s.lambdas(stmt.Cond, after)
		case *build.ForStmt:
			next := after.or(targets(stmt.Vars))
			round, ok := s.loops[stmt]
			if !ok {
				round = s.block(stmt.Body, next, after, next)
				s.loops[stmt] = round
			}
			// The end of the body leads to its start again.
			next = next.or(round)
			s.block(stmt.Body, next, after, next)
			after = next
			s.lambdas(stmt.X, after)
		default:
			s.lambdas(stmt, after)
		}
	}
	return after
}

// lambdas marks the findings in the lambda bodies of expr that need no report.
func (s *laterSets) lambdas(expr build.Expr, later names) {
	build.Walk(expr, func(x build.Expr, stack []build.Expr) {
		id, ok := x.(*build.Ident)
		if !ok {
			return
		}
		start, _ := id.Span()
		if s.unset[start.Byte] && (isLambdaParam(id, stack) || later[id.Name] && inLambdaBody(id, stack)) {
			s.fine[start.Byte] = true
		}
	})
}

// inLambdaBody reports whether id, with the given ancestors, is in the body of
// a lambda, and not only in the default value of a parameter.
func inLambdaBody(id *build.Ident, stack []build.Expr) bool {
	path := append(slices.Clip(stack), id)
	for i, expr := range path {
		if lambda, ok := expr.(*build.LambdaExpr); ok && slices.Contains(lambda.Body, path[i+1]) {
			return true
		}
	}
	return false
}

// targets returns the names that an assignment to expr sets.
func targets(expr build.Expr) names {
	set := make(names)
	var add func(build.Expr)
	add = func(expr build.Expr) {
		switch expr := expr.(type) {
		case *build.Ident:
			set[expr.Name] = true
		case *build.TypedIdent:
			add(expr.Ident)
		case *build.ParenExpr:
			add(expr.X)
		case *build.TupleExpr:
			for _, item := range expr.List {
				add(item)
			}
		case *build.ListExpr:
			for _, item := range expr.List {
				add(item)
			}
		}
	}
	add(expr)
	return set
}
