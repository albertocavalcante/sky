// Package treewalk traverses buildtools syntax trees that several goroutines
// share.
package treewalk

import "github.com/bazelbuild/buildtools/build"

// Walk calls f on v and every expression below it, in the order and with the
// stack of build.Walk. Unlike build.Walk, which stores the children of a load
// statement back into it, Walk never writes to the tree, so concurrent walks of
// one tree are safe as long as no f edits it.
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
		if load, ok := x.(*build.LoadStmt); ok {
			walk(load.Module)
			for i := range load.From {
				walk(load.From[i])
				walk(load.To[i])
			}
		} else {
			build.WalkOnce(x, child)
		}
		stack = stack[:len(stack)-1]
	}
	walk(v)
}
