package printer

import (
	"slices"
	"strings"

	"github.com/bazelbuild/buildtools/build"
)

// keepComments prepares f for [build.Rewrite], which merges loads of one file
// and drops repeated strings and load symbols together with their comments. The
// returned function must run after the rewrites. It moves the lost comments to
// the node that remains.
//
// A comment on a whole load describes or suppresses exactly that statement, and
// nothing in a merged load has the same extent. Such a load is not merged.
func keepComments(f *build.File) (restore func()) {
	restoreLoads := keepLoadComments(f)
	restoreStrings := keepStringComments(f)
	return func() {
		restoreLoads()
		restoreStrings()
	}
}

func keepLoadComments(f *build.File) (restore func()) {
	type loadArgs struct {
		load, first *build.LoadStmt // first is the first load of the same file
		from, to    []*build.Ident
	}
	var loads []loadArgs
	var undo []func()
	firsts := map[string]*build.LoadStmt{}
	for _, stmt := range f.Stmt {
		load, ok := stmt.(*build.LoadStmt)
		if !ok {
			continue
		}
		first := firsts[load.Module.Value]
		if first == nil {
			first = load
			firsts[load.Module.Value] = load
		} else if hasComments(load) || hasDirective(first) {
			// The comment that tells upstream not to merge.
			after := load.After
			undo = append(undo, func() { load.After = after })
			load.After = slices.Concat(after, []build.Comment{{Token: "# buildifier: disable=same-origin-load"}})
		}
		loads = append(loads, loadArgs{load, first, slices.Clone(load.From), slices.Clone(load.To)})
	}
	return func() {
		for _, fn := range undo {
			fn()
		}
		for _, args := range loads {
			target := args.load
			if !slices.Contains(f.Stmt, build.Expr(args.load)) {
				target = args.first
				adopt(&target.Module.Before, &target.Module.Suffix, args.load.Module.Comments)
				target.Rparen.Before = slices.Concat(target.Rparen.Before, args.load.Rparen.Before)
			}
			for i, to := range args.to {
				from := args.from[i]
				if !hasComments(to) && !hasComments(from) || slices.Contains(target.To, to) {
					continue
				}
				// Upstream keeps one symbol per local name.
				j := slices.IndexFunc(target.To, func(kept *build.Ident) bool { return kept.Name == to.Name })
				if j < 0 {
					continue
				}
				// The printer takes these comments from different nodes.
				before, suffix := &target.To[j].Before, &target.From[j].Suffix
				adopt(before, suffix, to.Comments)
				if from != to {
					adopt(before, suffix, from.Comments)
				}
			}
		}
	}
}

func keepStringComments(f *build.File) (restore func()) {
	type stringList struct {
		list    *[]build.Expr
		strings []*build.StringExpr
	}
	var lists []stringList
	record := func(list *[]build.Expr) {
		var commented []*build.StringExpr
		for _, e := range *list {
			// Upstream joins "//a" + ":b" into its left operand.
			sum, isSum := e.(*build.BinaryExpr)
			if isSum {
				e = sum.X
			}
			if s, ok := e.(*build.StringExpr); ok && (isSum || hasComments(s)) {
				commented = append(commented, s)
			}
		}
		if commented != nil {
			lists = append(lists, stringList{list, commented})
		}
	}
	build.Walk(f, func(e build.Expr, _ []build.Expr) {
		switch e := e.(type) {
		case *build.ListExpr:
			record(&e.List)
		case *build.CallExpr:
			if name, ok := e.X.(*build.Ident); ok && name.Name == "use_repo" {
				record(&e.List)
			}
		}
	})
	return func() {
		for _, l := range lists {
			kept := map[*build.StringExpr]bool{}
			byValue := map[string]*build.StringExpr{}
			var before []build.Comment
			for _, e := range *l.list {
				before = append(before, e.Comment().Before...)
				if sum, ok := e.(*build.BinaryExpr); ok {
					e = sum.X
					if s, ok := e.(*build.StringExpr); ok {
						kept[s] = true
					}
				} else if s, ok := e.(*build.StringExpr); ok {
					kept[s] = true
					if byValue[s.Value] == nil {
						byValue[s.Value] = s
					}
				}
			}
			for _, s := range l.strings {
				target := byValue[s.Value]
				if kept[s] || target == nil {
					continue
				}
				// Upstream moves a line comment to the next element, if any.
				lost := s.Comments
				lost.Before = slices.DeleteFunc(slices.Clone(lost.Before), func(c build.Comment) bool {
					return slices.Contains(before, c)
				})
				adopt(&target.Before, &target.Suffix, lost)
			}
		}
	}
}

// adopt adds lost comments to a node that prints the given ones. A second
// comment at the end of a line would be printed on the next line, where it
// belongs to the next node, so it goes above the node.
func adopt(before, suffix *[]build.Comment, lost build.Comments) {
	*before = slices.Concat(*before, lost.Before, lost.After)
	if len(*suffix) == 0 {
		*suffix = lost.Suffix
	} else {
		*before = slices.Concat(*before, lost.Suffix)
	}
}

func hasComments(e build.Expr) bool {
	c := e.Comment()
	return len(c.Before)+len(c.Suffix)+len(c.After) > 0
}

// hasDirective reports whether a comment on e changes what linters report.
func hasDirective(e build.Expr) bool {
	c := e.Comment()
	return slices.ContainsFunc(slices.Concat(c.Before, c.Suffix, c.After), func(c build.Comment) bool {
		text := strings.ToLower(c.Token)
		return strings.Contains(text, "disable") || strings.Contains(text, "@unused")
	})
}
