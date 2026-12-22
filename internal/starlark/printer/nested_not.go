package printer

import (
	"slices"

	"github.com/bazel-contrib/buildtools/v10/build"
)

// joinNestedNots makes the upstream printer write "not not a in b" as it is in
// the source.
//
// The buildtools grammar gives "not" the precedence of unary minus, so it reads
// "not a in b" as "(not a) in b". Printing that tree gives the source back. In
// "not not a in b", however, the printer puts parentheses around the inner
// "not", and "not (not a) in b" means something else. The operand of a binary
// operator other than "and" and "or" cannot start with "not" in Starlark, so in
// a parsed tree one found there without parentheses comes from this misreading.
// A tree built by a fix can contain the same shape, and it prints the same way.
//
// Such a chain becomes one operator, which the printer writes without
// parentheses. The tree must be printed after this, not analyzed. Each change
// adds a function to *undo before it is made; running them in reverse order
// restores the tree, also after a panic.
func joinNestedNots(f *build.File, undo *[]func()) {
	walk(f, func(e build.Expr) {
		binary, ok := e.(*build.BinaryExpr)
		if !ok || binary.Op == "and" || binary.Op == "or" {
			return
		}
		outer, ok := binary.X.(*build.UnaryExpr)
		if !ok || outer.Op != "not" {
			return
		}
		for {
			inner, ok := outer.X.(*build.UnaryExpr)
			if !ok || inner.Op != "not" {
				return
			}
			operand := inner.X.Comment()
			op, before, suffix := outer.Op, operand.Before, outer.Suffix
			*undo = append(*undo, func() {
				outer.Op, outer.X, outer.Suffix = op, inner, suffix
				operand.Before = before
			})
			// The printer adds a space only after an operator that is
			// exactly "not".
			if outer.Op == "not" {
				outer.Op = "not not "
			} else {
				outer.Op += "not "
			}
			outer.X = inner.X
			// A comment line before the inner "not" goes below the joined
			// operator. Above it, a second run would move it again.
			operand.Before = slices.Concat(inner.Before, operand.Before)
			outer.Suffix = slices.Concat(outer.Suffix, inner.Suffix)
		}
	})
}
