package sametree

import (
	"math/big"
	"strings"

	"go.starlark.net/syntax"
)

// Equal reports whether two lists of statements have equal trees. It gives the answer
// of comparing the texts of [Dump], and does not write them. A node of a type that it
// does not know is equal to none.
func Equal(a, b []syntax.Stmt, opts Options) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !opts.equalStmt(a[i], b[i]) {
			return false
		}
	}
	return true
}

func (opts Options) equalStmt(a, b syntax.Stmt) bool {
	switch a := a.(type) {
	case *syntax.AssignStmt:
		b, ok := b.(*syntax.AssignStmt)
		return ok && a.Op == b.Op && equalExpr(a.LHS, b.LHS) && equalExpr(a.RHS, b.RHS)
	case *syntax.BranchStmt:
		b, ok := b.(*syntax.BranchStmt)
		return ok && a.Token == b.Token
	case *syntax.DefStmt:
		b, ok := b.(*syntax.DefStmt)
		return ok &&
			equalIdent(a.Name, b.Name) &&
			equalExprs(a.Params, b.Params) &&
			equalType(a.ReturnType, b.ReturnType) &&
			Equal(a.Body, b.Body, opts)
	case *syntax.ExprStmt:
		b, ok := b.(*syntax.ExprStmt)
		return ok && (equalExpr(a.X, b.X) || opts.IgnoreStringStatementSpace && equalWithoutSpace(a.X, b.X))
	case *syntax.ForStmt:
		b, ok := b.(*syntax.ForStmt)
		return ok && equalExpr(a.Vars, b.Vars) && equalExpr(a.X, b.X) && Equal(a.Body, b.Body, opts)
	case *syntax.IfStmt:
		b, ok := b.(*syntax.IfStmt)
		return ok && equalExpr(a.Cond, b.Cond) && Equal(a.True, b.True, opts) && Equal(a.False, b.False, opts)
	case *syntax.LoadStmt:
		b, ok := b.(*syntax.LoadStmt)
		return ok && equalLiteral(a.Module, b.Module) && equalIdents(a.From, b.From) && equalIdents(a.To, b.To)
	case *syntax.ReturnStmt:
		b, ok := b.(*syntax.ReturnStmt)
		return ok && equalExpr(a.Result, b.Result)
	case *syntax.WhileStmt:
		b, ok := b.(*syntax.WhileStmt)
		return ok && equalExpr(a.Cond, b.Cond) && Equal(a.Body, b.Body, opts)
	}
	return false
}

// equalWithoutSpace reports whether a and b are strings that differ only in whitespace.
func equalWithoutSpace(a, b syntax.Expr) bool {
	before, ok := stringOf(a)
	if !ok {
		return false
	}
	after, ok := stringOf(b)
	return ok && withoutSpace(before) == withoutSpace(after)
}

func withoutSpace(text string) string { return strings.Join(strings.Fields(text), "") }

func equalExprs(a, b []syntax.Expr) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !equalExpr(a[i], b[i]) {
			return false
		}
	}
	return true
}

func equalExpr(a, b syntax.Expr) bool {
	a, b = unparen(a), unparen(b)
	switch a := a.(type) {
	case nil:
		return b == nil
	case *syntax.BinaryExpr:
		b, ok := b.(*syntax.BinaryExpr)
		return ok && a.Op == b.Op && equalExpr(a.X, b.X) && equalExpr(a.Y, b.Y)
	case *syntax.CallExpr:
		b, ok := b.(*syntax.CallExpr)
		return ok && equalExpr(a.Fn, b.Fn) && equalExprs(a.Args, b.Args)
	case *syntax.Comprehension:
		b, ok := b.(*syntax.Comprehension)
		return ok && a.Curly == b.Curly && equalExpr(a.Body, b.Body) && equalClauses(a.Clauses, b.Clauses)
	case *syntax.CondExpr:
		b, ok := b.(*syntax.CondExpr)
		return ok && equalExpr(a.Cond, b.Cond) && equalExpr(a.True, b.True) && equalExpr(a.False, b.False)
	case *syntax.DictEntry:
		b, ok := b.(*syntax.DictEntry)
		return ok && equalExpr(a.Key, b.Key) && equalExpr(a.Value, b.Value)
	case *syntax.DictExpr:
		b, ok := b.(*syntax.DictExpr)
		return ok && equalExprs(a.List, b.List)
	case *syntax.DotExpr:
		b, ok := b.(*syntax.DotExpr)
		return ok && equalExpr(a.X, b.X) && equalIdent(a.Name, b.Name)
	case *syntax.Ident:
		b, ok := b.(*syntax.Ident)
		return ok && equalIdent(a, b)
	case *syntax.IndexExpr:
		b, ok := b.(*syntax.IndexExpr)
		return ok && equalExpr(a.X, b.X) && equalExpr(a.Y, b.Y)
	case *syntax.LambdaExpr:
		b, ok := b.(*syntax.LambdaExpr)
		return ok && equalExprs(a.Params, b.Params) && equalExpr(a.Body, b.Body)
	case *syntax.ListExpr:
		b, ok := b.(*syntax.ListExpr)
		return ok && equalExprs(a.List, b.List)
	case *syntax.Literal:
		b, ok := b.(*syntax.Literal)
		return ok && equalLiteral(a, b)
	case *syntax.SliceExpr:
		b, ok := b.(*syntax.SliceExpr)
		return ok &&
			equalExpr(a.X, b.X) &&
			equalExpr(a.Lo, b.Lo) &&
			equalExpr(a.Hi, b.Hi) &&
			equalExpr(a.Step, b.Step)
	case *syntax.TupleExpr:
		b, ok := b.(*syntax.TupleExpr)
		return ok && equalExprs(a.List, b.List)
	case *syntax.TypedParam:
		b, ok := b.(*syntax.TypedParam)
		return ok && equalIdent(a.Name, b.Name) && equalType(a.Type, b.Type) && equalExpr(a.Default, b.Default)
	case *syntax.UnaryExpr:
		b, ok := b.(*syntax.UnaryExpr)
		return ok && a.Op == b.Op && equalExpr(a.X, b.X)
	}
	return false
}

func unparen(e syntax.Expr) syntax.Expr {
	for {
		paren, ok := e.(*syntax.ParenExpr)
		if !ok {
			return e
		}
		e = paren.X
	}
}

func equalClauses(a, b []syntax.Node) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !equalClause(a[i], b[i]) {
			return false
		}
	}
	return true
}

func equalClause(a, b syntax.Node) bool {
	switch a := a.(type) {
	case *syntax.ForClause:
		b, ok := b.(*syntax.ForClause)
		return ok && equalExpr(a.Vars, b.Vars) && equalExpr(a.X, b.X)
	case *syntax.IfClause:
		b, ok := b.(*syntax.IfClause)
		return ok && equalExpr(a.Cond, b.Cond)
	}
	return false
}

func equalIdents(a, b []*syntax.Ident) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !equalIdent(a[i], b[i]) {
			return false
		}
	}
	return true
}

func equalIdent(a, b *syntax.Ident) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Name == b.Name
}

func equalType(a, b *syntax.TypeExpr) bool {
	if a == nil || b == nil {
		return a == b
	}
	return equalExpr(a.Expr, b.Expr)
}

func equalLiteral(a, b *syntax.Literal) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Token != b.Token {
		return false
	}
	if x, ok := a.Value.(*big.Int); ok {
		y, ok := b.Value.(*big.Int)
		return ok && x.Cmp(y) == 0
	}
	return a.Value == b.Value
}
