package lsp

import (
	"slices"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/treewalk"
)

// fileNames is what the names in one tree refer to, and the nodes that requests
// look up by name. It is made once for a tree and only read after that.
type fileNames struct {
	file *build.File
	all  *lexicalScan     // every occurrence, in source order
	at   map[string][]int // for each name, its places in all.occs

	declarations map[*build.Ident]bool // identifiers that introduce a name
	selectors    map[string][]*build.DotExpr
	calls        []*build.CallExpr
	callees      map[build.Expr]bool        // what calls call, without parentheses
	lambdaValues map[*build.LambdaExpr]bool // lambdas used as a value, not called in place
	textBindings map[build.Expr]bool        // left sides of = with a string literal on the right
}

func indexNames(file *build.File) *fileNames {
	declarations, skip := classifyIdents(file)
	n := &fileNames{
		file:         file,
		all:          scanIdents(file, skip, func(string) bool { return true }),
		at:           map[string][]int{},
		declarations: declarations,
		selectors:    map[string][]*build.DotExpr{},
		callees:      map[build.Expr]bool{},
		lambdaValues: map[*build.LambdaExpr]bool{},
		textBindings: map[build.Expr]bool{},
	}
	for i, o := range n.all.occs {
		n.at[o.name] = append(n.at[o.name], i)
	}
	treewalk.Walk(file, func(expr build.Expr, stack []build.Expr) {
		switch e := expr.(type) {
		case *build.DotExpr:
			n.selectors[e.Name] = append(n.selectors[e.Name], e)
		case *build.CallExpr:
			n.calls = append(n.calls, e)
			n.callees[unwrapParens(e.X)] = true
		case *build.LambdaExpr:
			if !isCallee(e, stack) {
				n.lambdaValues[e] = true
			}
		case *build.AssignExpr:
			if _, text := e.RHS.(*build.StringExpr); text && e.Op == "=" {
				n.textBindings[e.LHS] = true
			}
		}
	})
	return n
}

// scan returns every binding, and the occurrences of names in source order.
func (n *fileNames) scan(names ...string) *lexicalScan {
	slices.Sort(names)
	var places []int
	for _, name := range slices.Compact(names) {
		places = append(places, n.at[name]...)
	}
	slices.Sort(places)
	occs := make([]lexicalOccurrence, len(places))
	for i, place := range places {
		occs[i] = n.all.occs[place]
	}
	return &lexicalScan{binds: n.all.binds, counts: n.all.counts, occs: occs}
}
