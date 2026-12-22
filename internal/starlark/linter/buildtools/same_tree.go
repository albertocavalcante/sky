package buildtools

import (
	"slices"

	"github.com/bazel-contrib/buildtools/v10/build"
)

// sameFile reports whether two parses of one source are still equal in every
// field of every node. It costs about one walk of the tree, much less than
// formatting it. A node of an unknown type counts as different.
// TestSameFileSeesEveryField checks that no field is left out.
func sameFile(a, b *build.File) bool {
	return a.Path == b.Path && a.Pkg == b.Pkg && a.Label == b.Label && a.WorkspaceRoot == b.WorkspaceRoot &&
		a.Type == b.Type && sameComments(&a.Comments, &b.Comments) && sameExprs(a.Stmt, b.Stmt)
}

func sameExprs(a, b []build.Expr) bool {
	return slices.EqualFunc(a, b, sameExpr)
}

func sameComments(a, b *build.Comments) bool {
	return slices.Equal(a.Before, b.Before) && slices.Equal(a.Suffix, b.Suffix) && slices.Equal(a.After, b.After)
}

func sameEnd(a, b *build.End) bool {
	return a.Pos == b.Pos && sameComments(&a.Comments, &b.Comments)
}

func sameFunction(a, b *build.Function) bool {
	return a.StartPos == b.StartPos && sameComments(&a.Comments, &b.Comments) &&
		sameExprs(a.Params, b.Params) && sameExprs(a.Body, b.Body)
}

func sameIdent(a, b *build.Ident) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Name == b.Name && a.NamePos == b.NamePos && sameComments(&a.Comments, &b.Comments)
}

func sameString(a, b *build.StringExpr) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Value == b.Value && a.Token == b.Token && a.TripleQuote == b.TripleQuote &&
		a.Start == b.Start && a.End == b.End && sameComments(&a.Comments, &b.Comments)
}

func sameKeyValue(a, b *build.KeyValueExpr) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Colon == b.Colon && sameComments(&a.Comments, &b.Comments) && sameExpr(a.Key, b.Key) && sameExpr(a.Value, b.Value)
}

func sameExpr(a, b build.Expr) bool {
	if a == nil || b == nil {
		return a == b
	}
	if !sameComments(a.Comment(), b.Comment()) {
		return false
	}
	switch a := a.(type) {
	case *build.Ident:
		b, ok := b.(*build.Ident)
		return ok && a.Name == b.Name && a.NamePos == b.NamePos
	case *build.StringExpr:
		b, ok := b.(*build.StringExpr)
		return ok && sameString(a, b)
	case *build.CallExpr:
		b, ok := b.(*build.CallExpr)
		return ok && a.ListStart == b.ListStart && sameEnd(&a.End, &b.End) &&
			a.ForceCompact == b.ForceCompact && a.ForceMultiLine == b.ForceMultiLine && a.CallExprKind == b.CallExprKind &&
			sameExpr(a.X, b.X) && sameExprs(a.List, b.List)
	case *build.AssignExpr:
		b, ok := b.(*build.AssignExpr)
		return ok && a.Op == b.Op && a.OpPos == b.OpPos && a.LineBreak == b.LineBreak &&
			sameExpr(a.LHS, b.LHS) && sameExpr(a.RHS, b.RHS)
	case *build.ListExpr:
		b, ok := b.(*build.ListExpr)
		return ok && a.Start == b.Start && sameEnd(&a.End, &b.End) && a.ForceMultiLine == b.ForceMultiLine &&
			sameExprs(a.List, b.List)
	case *build.DotExpr:
		b, ok := b.(*build.DotExpr)
		return ok && a.Name == b.Name && a.Dot == b.Dot && a.NamePos == b.NamePos && sameExpr(a.X, b.X)
	case *build.DictExpr:
		b, ok := b.(*build.DictExpr)
		return ok && a.Start == b.Start && sameEnd(&a.End, &b.End) && a.ForceMultiLine == b.ForceMultiLine &&
			slices.EqualFunc(a.List, b.List, sameKeyValue)
	case *build.KeyValueExpr:
		b, ok := b.(*build.KeyValueExpr)
		return ok && sameKeyValue(a, b)
	case *build.LiteralExpr:
		b, ok := b.(*build.LiteralExpr)
		return ok && a.Token == b.Token && a.Start == b.Start
	case *build.CommentBlock:
		b, ok := b.(*build.CommentBlock)
		return ok && a.Start == b.Start
	case *build.TypedIdent:
		b, ok := b.(*build.TypedIdent)
		return ok && sameExpr(a.Ident, b.Ident) && sameExpr(a.Type, b.Type)
	case *build.TypeAppExpr:
		b, ok := b.(*build.TypeAppExpr)
		return ok && a.ArgsStart == b.ArgsStart && sameEnd(&a.End, &b.End) &&
			a.ForceCompact == b.ForceCompact && a.ForceMultiLine == b.ForceMultiLine &&
			sameExpr(a.Type, b.Type) && sameExprs(a.Args, b.Args)
	case *build.EllipsisExpr:
		b, ok := b.(*build.EllipsisExpr)
		return ok && a.Pos == b.Pos
	case *build.TypeAliasStmt:
		b, ok := b.(*build.TypeAliasStmt)
		return ok && a.TypePos == b.TypePos && a.EqualPos == b.EqualPos && a.LineBreak == b.LineBreak &&
			sameExpr(a.Name, b.Name) && sameExpr(a.TypeParams, b.TypeParams) && sameExpr(a.Type, b.Type)
	case *build.End:
		b, ok := b.(*build.End)
		return ok && sameEnd(a, b)
	case *build.BranchStmt:
		b, ok := b.(*build.BranchStmt)
		return ok && a.Token == b.Token && a.TokenPos == b.TokenPos
	case *build.Comprehension:
		b, ok := b.(*build.Comprehension)
		return ok && a.Curly == b.Curly && a.Lbrack == b.Lbrack && sameEnd(&a.End, &b.End) &&
			a.ForceMultiLine == b.ForceMultiLine && sameExpr(a.Body, b.Body) && sameExprs(a.Clauses, b.Clauses)
	case *build.ForClause:
		b, ok := b.(*build.ForClause)
		return ok && a.For == b.For && a.In == b.In && sameExpr(a.Vars, b.Vars) && sameExpr(a.X, b.X)
	case *build.IfClause:
		b, ok := b.(*build.IfClause)
		return ok && a.If == b.If && sameExpr(a.Cond, b.Cond)
	case *build.SetExpr:
		b, ok := b.(*build.SetExpr)
		return ok && a.Start == b.Start && sameEnd(&a.End, &b.End) && a.ForceMultiLine == b.ForceMultiLine &&
			sameExprs(a.List, b.List)
	case *build.TupleExpr:
		b, ok := b.(*build.TupleExpr)
		return ok && a.NoBrackets == b.NoBrackets && a.Start == b.Start && sameEnd(&a.End, &b.End) &&
			a.ForceCompact == b.ForceCompact && a.ForceMultiLine == b.ForceMultiLine && sameExprs(a.List, b.List)
	case *build.UnaryExpr:
		b, ok := b.(*build.UnaryExpr)
		return ok && a.Op == b.Op && a.OpStart == b.OpStart && sameExpr(a.X, b.X)
	case *build.BinaryExpr:
		b, ok := b.(*build.BinaryExpr)
		return ok && a.Op == b.Op && a.OpStart == b.OpStart && a.LineBreak == b.LineBreak &&
			sameExpr(a.X, b.X) && sameExpr(a.Y, b.Y)
	case *build.ParenExpr:
		b, ok := b.(*build.ParenExpr)
		return ok && a.Start == b.Start && sameEnd(&a.End, &b.End) && a.ForceMultiLine == b.ForceMultiLine && sameExpr(a.X, b.X)
	case *build.SliceExpr:
		b, ok := b.(*build.SliceExpr)
		return ok && a.SliceStart == b.SliceStart && a.FirstColon == b.FirstColon && a.SecondColon == b.SecondColon &&
			a.End == b.End && sameExpr(a.X, b.X) && sameExpr(a.From, b.From) && sameExpr(a.To, b.To) && sameExpr(a.Step, b.Step)
	case *build.IndexExpr:
		b, ok := b.(*build.IndexExpr)
		return ok && a.IndexStart == b.IndexStart && a.End == b.End && sameExpr(a.X, b.X) && sameExpr(a.Y, b.Y)
	case *build.LambdaExpr:
		b, ok := b.(*build.LambdaExpr)
		return ok && sameFunction(&a.Function, &b.Function)
	case *build.ConditionalExpr:
		b, ok := b.(*build.ConditionalExpr)
		return ok && a.IfStart == b.IfStart && a.ElseStart == b.ElseStart &&
			sameExpr(a.Then, b.Then) && sameExpr(a.Test, b.Test) && sameExpr(a.Else, b.Else)
	case *build.LoadStmt:
		b, ok := b.(*build.LoadStmt)
		return ok && a.Load == b.Load && a.ForceCompact == b.ForceCompact && sameEnd(&a.Rparen, &b.Rparen) &&
			sameString(a.Module, b.Module) &&
			slices.EqualFunc(a.From, b.From, sameIdent) && slices.EqualFunc(a.To, b.To, sameIdent)
	case *build.DefStmt:
		b, ok := b.(*build.DefStmt)
		return ok && a.Name == b.Name &&
			a.ForceCompact == b.ForceCompact && a.ForceMultiLine == b.ForceMultiLine &&
			sameExpr(a.ParamsEnd, b.ParamsEnd) && sameExpr(a.ColonPos, b.ColonPos) &&
			sameExpr(a.TypeParams, b.TypeParams) && sameExpr(a.Type, b.Type) && sameFunction(&a.Function, &b.Function)
	case *build.ReturnStmt:
		b, ok := b.(*build.ReturnStmt)
		return ok && a.Return == b.Return && sameExpr(a.Result, b.Result)
	case *build.ForStmt:
		b, ok := b.(*build.ForStmt)
		return ok && a.For == b.For && sameFunction(&a.Function, &b.Function) &&
			sameExpr(a.Vars, b.Vars) && sameExpr(a.X, b.X) && sameExprs(a.Body, b.Body)
	case *build.IfStmt:
		b, ok := b.(*build.IfStmt)
		return ok && a.If == b.If && sameEnd(&a.ElsePos, &b.ElsePos) &&
			sameExpr(a.Cond, b.Cond) && sameExprs(a.True, b.True) && sameExprs(a.False, b.False)
	}
	return false
}
