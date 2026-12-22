// Package treewalk traverses buildtools syntax trees that several goroutines
// share.
package treewalk

import "github.com/bazel-contrib/buildtools/v10/build"

// Walk calls f on v and every expression below it, in the order and with the
// stack of build.Walk. Unlike build.Walk, which stores the children of a load
// statement back into it, Walk never writes to the tree, so concurrent walks of
// one tree are safe as long as no f edits it.
//
// Walk does not go into type annotations (an extension, not in the Starlark spec):
// not below "x: T" and "type X = T", nor into the types and type parameters of a
// def. A name there follows other rules than a name in code.
func Walk(v build.Expr, f func(x build.Expr, stk []build.Expr)) {
	var stack []build.Expr
	var walk func(x build.Expr)
	child := func(x *build.Expr) { walk(*x) }
	walk = func(x build.Expr) {
		if x == nil {
			return
		}
		f(x, stack)
		stack = append(stack, x)
		switch x := x.(type) {
		case *build.LoadStmt:
			walk(x.Module)
			for i := range x.From {
				walk(x.From[i])
				walk(x.To[i])
			}
		case *build.DefStmt:
			for _, param := range x.Params {
				walk(param)
			}
			walk(x.ParamsEnd) // for its comments, like the colon
			walk(x.ColonPos)
			for _, stmt := range x.Body {
				walk(stmt)
			}
		case *build.TypedIdent, *build.TypeAliasStmt:
		default:
			build.WalkOnce(x, child)
		}
		stack = stack[:len(stack)-1]
	}
	walk(v)
}
