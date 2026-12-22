package types

import "github.com/bazel-contrib/buildtools/v10/build"

// Scope records the names bound by one Starlark block and its enclosing
// blocks, so that inference does not mistake a user binding for a builtin.
//
// A name bound anywhere in a block is bound throughout it, as in Starlark, so
// a use before the binding statement does not see the builtin either.
// A nil *Scope binds nothing.
type Scope struct {
	parent *Scope
	names  map[string]bool
}

// NewModuleScope returns the scope of a file's top-level statements,
// including names bound by load statements.
func NewModuleScope(stmts []build.Expr) *Scope {
	s := (*Scope)(nil).child()
	s.bindStmts(stmts)
	return s
}

// NewFunctionScope returns the scope of a function's parameters and body.
// The receiver is the scope that contains the def statement.
func (s *Scope) NewFunctionScope(def *build.DefStmt) *Scope {
	inner := s.child()
	for _, param := range def.Params {
		inner.bindParam(param)
	}
	inner.bindStmts(def.Body)
	return inner
}

// newComprehensionScope returns the scope of a comprehension's loop variables.
func (s *Scope) newComprehensionScope(e *build.Comprehension) *Scope {
	inner := s.child()
	for _, clause := range e.Clauses {
		if loop, ok := clause.(*build.ForClause); ok {
			inner.bindTarget(loop.Vars)
		}
	}
	return inner
}

func (s *Scope) child() *Scope {
	return &Scope{parent: s, names: make(map[string]bool)}
}

// binds reports whether name is bound in this block or an enclosing one.
func (s *Scope) binds(name string) bool {
	for ; s != nil; s = s.parent {
		if s.names[name] {
			return true
		}
	}
	return false
}

func (s *Scope) bindStmts(stmts []build.Expr) {
	for _, stmt := range stmts {
		switch stmt := stmt.(type) {
		case *build.AssignExpr:
			s.bindTarget(stmt.LHS)
		case *build.TypedIdent: // a declaration without a value: x: int
			s.bindTarget(stmt)
		case *build.DefStmt:
			// The body is a separate block.
			s.names[stmt.Name] = true
		case *build.LoadStmt:
			for _, local := range stmt.To {
				s.names[local.Name] = true
			}
		case *build.ForStmt:
			s.bindTarget(stmt.Vars)
			s.bindStmts(stmt.Body)
		case *build.IfStmt:
			s.bindStmts(stmt.True)
			s.bindStmts(stmt.False)
		}
	}
}

func (s *Scope) bindParam(param build.Expr) {
	switch param := param.(type) {
	case *build.AssignExpr: // name = default
		s.bindTarget(param.LHS)
	case *build.UnaryExpr: // *args, **kwargs, or a bare *
		s.bindTarget(param.X)
	default:
		s.bindTarget(param)
	}
}

// bindTarget binds the names in an assignment target. Index and attribute
// targets such as x[0] and x.y bind nothing.
func (s *Scope) bindTarget(target build.Expr) {
	switch target := target.(type) {
	case *build.Ident:
		s.names[target.Name] = true
	case *build.TypedIdent:
		s.bindTarget(target.Ident)
	case *build.ParenExpr:
		s.bindTarget(target.X)
	case *build.TupleExpr:
		for _, item := range target.List {
			s.bindTarget(item)
		}
	case *build.ListExpr:
		for _, item := range target.List {
			s.bindTarget(item)
		}
	}
}
