package checker

import (
	"maps"
	"slices"

	"go.starlark.net/resolve"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
)

// maxNamespaceDepth bounds the work for a long chain such as a.b.c.d, of which every
// part is looked at.
const maxNamespaceDepth = 16

// member names a member of a namespace.
type member struct {
	of   *builtins.Namespace
	name string
}

// unknownMembers reports each use of a member, such as os.getcwdd, that a predeclared
// namespace does not have. A file that asks hasattr(os, "getcwdd") knows that the
// member may be missing, so it can use it.
func (c *Checker) unknownMembers(f *syntax.File) []Diagnostic {
	if len(c.opts.Namespaces) == 0 {
		return nil
	}
	asked := c.askedMembers(f)
	var diagnostics []Diagnostic
	var hints hints
	names := map[*builtins.Namespace][]string{} // the sorted members, for hints
	syntax.Walk(f, func(n syntax.Node) bool {
		dot, ok := n.(*syntax.DotExpr)
		if !ok {
			return true
		}
		namespace, full := c.namespace(dot.X, maxNamespaceDepth)
		if namespace == nil || namespace.Open {
			return true
		}
		if _, known := namespace.Members[dot.Name.Name]; known || asked[member{namespace, dot.Name.Name}] {
			return true
		}
		if names[namespace] == nil {
			names[namespace] = slices.Sorted(maps.Keys(namespace.Members))
		}
		_, end := dot.Name.Span()
		message := "undefined: " + full + "." + dot.Name.Name
		if hint := hints.nearest(dot.Name.Name, names[namespace]); hint != "" {
			message += " (did you mean " + full + "." + hint + "?)"
		}
		diagnostics = append(diagnostics, Diagnostic{
			Pos: dot.Name.NamePos, End: end, Severity: SeverityError, Code: "undefined", Message: message,
		})
		return true
	})
	return diagnostics
}

// askedMembers returns the members that the file looks for with hasattr.
func (c *Checker) askedMembers(f *syntax.File) map[member]bool {
	asked := map[member]bool{}
	syntax.Walk(f, func(n syntax.Node) bool {
		call, ok := n.(*syntax.CallExpr)
		if !ok || len(call.Args) != 2 {
			return true
		}
		fn, ok := call.Fn.(*syntax.Ident)
		if !ok || fn.Name != "hasattr" {
			return true
		}
		if b, ok := fn.Binding.(*resolve.Binding); !ok || b.Scope != resolve.Universal && b.Scope != resolve.Predeclared {
			return true
		}
		if text, ok := call.Args[1].(*syntax.Literal); ok {
			if name, ok := text.Value.(string); ok {
				if namespace, _ := c.namespace(call.Args[0], maxNamespaceDepth); namespace != nil {
					asked[member{namespace, name}] = true
				}
			}
		}
		return true
	})
	return asked
}

// namespace returns the namespace that an expression such as os.path stands for, with
// its full name, or nil if it is not known. A file can bind a predeclared name itself,
// and then the name is not the namespace.
func (c *Checker) namespace(e syntax.Expr, depth int) (*builtins.Namespace, string) {
	if depth == 0 {
		return nil, ""
	}
	switch e := e.(type) {
	case *syntax.ParenExpr:
		return c.namespace(e.X, depth-1)
	case *syntax.Ident:
		if b, ok := e.Binding.(*resolve.Binding); ok && b.Scope == resolve.Predeclared {
			return c.opts.Namespaces[e.Name], e.Name
		}
	case *syntax.DotExpr:
		if parent, full := c.namespace(e.X, depth-1); parent != nil {
			return parent.Members[e.Name.Name], full + "." + e.Name.Name
		}
	}
	return nil, ""
}
