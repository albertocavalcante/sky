package printer

import (
	"bytes"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/bazel-contrib/buildtools/v10/build"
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

// keepHeaderComments attaches the comment at the end of an if, for or def
// header to the header.
//
// Upstream attaches such a comment to the code before it, with two exceptions.
// If the line has only "):", which is also how it prints a header with broken
// lines, it takes the comment for the first line of the block, like comment
// lines after the last parameter of a def. And a def without
// parameters has no node to attach it to, so the comment goes to the statement
// before the def. The line number of the comment tells where it was.
//
// As for joinNestedNots, *undo gets functions that restore the tree.
func keepHeaderComments(f *build.File, undo *[]func()) {
	// take removes the first comments of a block that match.
	take := func(block []build.Expr, match func(build.Comment) bool) []build.Comment {
		if len(block) == 0 || block[0] == nil || !slices.ContainsFunc(block[0].Comment().Before, match) {
			return nil
		}
		first := block[0].Comment()
		before := first.Before
		*undo = append(*undo, func() { first.Before = before })
		var taken []build.Comment
		first.Before = nil
		for _, c := range before {
			if match(c) {
				taken = append(taken, c)
			} else {
				first.Before = append(first.Before, c)
			}
		}
		return taken
	}
	// move moves the comment on the last line of the header to its last node.
	move := func(block []build.Expr, header build.Expr) {
		_, end := header.Span()
		taken := take(block, func(c build.Comment) bool { return c.Start.Line == end.Line && end.Line != 0 })
		if taken == nil {
			return
		}
		last := header.Comment()
		suffix := last.Suffix
		*undo = append(*undo, func() { last.Suffix = suffix })
		last.Suffix = slices.Concat(suffix, taken)
	}
	build.Walk(f, func(e build.Expr, _ []build.Expr) {
		switch e := e.(type) {
		case *build.IfStmt:
			move(e.True, e.Cond)
		case *build.ForStmt:
			move(e.Body, e.X)
		case *build.DefStmt:
			colon := colonPos(e)
			var comments build.Comments
			comments.Before = take(e.Body, func(c build.Comment) bool { return c.Token != "" && c.Start.Byte < colon.Byte })
			comments.Suffix = take(e.Body, func(c build.Comment) bool { return c.Start.Line == colon.Line && colon.Line != 0 })
			if len(comments.Before)+len(comments.Suffix) == 0 {
				return
			}
			if n := len(e.Params); n > 0 && len(comments.Before) == 0 && len(e.Params[n-1].Comment().Suffix) == 0 {
				last := e.Params[n-1].Comment()
				*undo = append(*undo, func() { last.Suffix = nil })
				last.Suffix = comments.Suffix
				return
			}
			addParam(e, comments, undo)
		}
	})
}

// takeDefComments moves the comments after headers of defs without parameters
// from the nodes before the defs to the headers.
func takeDefComments(f *build.File, undo *[]func()) {
	defs := map[int]*build.DefStmt{} // by the line of the colon
	build.Walk(f, func(e build.Expr, _ []build.Expr) {
		if def, ok := e.(*build.DefStmt); ok && len(def.Params) == 0 && colonPos(def).Line != 0 {
			defs[colonPos(def).Line] = def
		}
	})
	if len(defs) == 0 {
		return
	}
	take := func(comments *[]build.Comment, end build.Position) {
		for i := len(*comments) - 1; i >= 0; i-- {
			c := (*comments)[i]
			def := defs[c.Start.Line]
			if def == nil || c.Start.Byte < colonPos(def).Byte || end.Byte > def.StartPos.Byte {
				continue
			}
			old := *comments
			*undo = append(*undo, func() { *comments = old })
			*comments = slices.Delete(slices.Clone(old), i, i+1)
			delete(defs, c.Start.Line)
			addParam(def, build.Comments{Suffix: []build.Comment{c}}, undo)
		}
	}
	take(&f.Before, build.Position{})
	walk(f, func(e build.Expr) {
		_, end := e.Span()
		take(&e.Comment().Suffix, end)
		if block, ok := e.(*build.IfStmt); ok {
			take(&block.ElsePos.Suffix, block.ElsePos.Pos)
		}
	})
}

// colonPos returns the position of the colon of def, or none for a def that no
// parser made.
func colonPos(def *build.DefStmt) build.Position {
	if def.ColonPos == nil {
		return build.Position{}
	}
	start, _ := def.ColonPos.Span()
	return start
}

// addParam gives def one more parameter, a nameless one of which only the
// comments and the comma before it are printed.
func addParam(def *build.DefStmt, comments build.Comments, undo *[]func()) {
	params := def.Params
	*undo = append(*undo, func() { def.Params = params })
	param := &build.Ident{Comments: comments}
	if len(params) > 0 {
		param.NamePos = colonPos(def) // on a line of its own
	}
	def.Params = append(slices.Clone(params), param)
}

// keepStatementComments keeps comments in the statements they are in, where
// upstream gives them to another one.
func keepStatementComments(f *build.File, undo *[]func()) {
	takeDefComments(f, undo)
	keepStartComments(f, undo)
	keepHeaderComments(f, undo)
}

// keepStartComments moves comments that upstream gives to a node on an earlier
// line. It takes the last node that ends before the comment, but in
//
//	y = 1
//	if (not  # why
//	        a):
//
// that is another statement. Such a comment goes above the list element,
// argument or statement that it is in.
//
// As for joinNestedNots, *undo gets functions that restore the tree.
func keepStartComments(f *build.File, undo *[]func()) {
	type candidate struct {
		comments *[]build.Comment // where upstream put it
		comment  build.Comment
		node     int        // start of the node with comments
		inner    int        // start of the innermost node around the comment
		holder   build.Expr // the lineHolder there
	}
	var candidates []candidate
	add := func(comments *[]build.Comment, node int, line int) {
		for _, c := range *comments {
			if c.Start.Line > line {
				candidates = append(candidates, candidate{comments, c, node, -1, nil})
			}
		}
	}
	if len(f.Stmt) > 0 {
		if start, _ := f.Stmt[0].Span(); start.Line != 0 {
			add(&f.Before, -1, start.Line-1)
		}
	}
	walk(f, func(e build.Expr) {
		if comments := &e.Comment().Suffix; len(*comments) > 0 {
			if start, end := e.Span(); end.Line != 0 {
				add(comments, start.Byte, end.Line)
			}
		}
		// With a comment here, upstream prints an elif as an if in an else.
		if block, ok := e.(*build.IfStmt); ok && len(block.False) == 1 {
			if next, ok := block.False[0].(*build.IfStmt); ok && next.If == block.ElsePos.Pos {
				add(&block.ElsePos.Suffix, -1, 0)
			}
		}
	})
	if len(candidates) == 0 {
		return
	}
	build.Walk(f, func(e build.Expr, stack []build.Expr) {
		start, end := e.Span()
		for i := range candidates {
			c := &candidates[i]
			if start.Byte <= c.comment.Start.Byte && c.comment.Start.Byte < end.Byte && len(stack) > 0 {
				if holder := lineHolder(e, stack); holder != nil {
					c.inner, c.holder = start.Byte, holder
				}
			}
		}
	})
	for _, c := range candidates {
		if c.holder == nil || c.node >= c.inner {
			continue
		}
		old, before := *c.comments, &c.holder.Comment().Before
		oldBefore := *before
		*undo = append(*undo, func() { *c.comments, *before = old, oldBefore })
		*c.comments = slices.DeleteFunc(slices.Clone(old), func(other build.Comment) bool { return other == c.comment })
		*before = insertComment(*before, c.comment)
	}
}

// insertComment returns comments with c in it, in the order of the source.
func insertComment(comments []build.Comment, c build.Comment) []build.Comment {
	at := slices.IndexFunc(comments, func(other build.Comment) bool { return other.Start.Byte > c.Start.Byte })
	if at < 0 {
		at = len(comments)
	}
	return slices.Insert(slices.Clone(comments), at, c)
}

// keepIndexComments moves a comment line before the "]" of an index or a slice
// above the list element, argument or statement that has the brackets.
//
// Upstream records such a comment only for brackets with a list of values. Here
// it gives the comment to the node after the brackets, and it does not print the
// comments of an else.
//
// As for joinNestedNots, *undo gets functions that restore the tree.
func keepIndexComments(f *build.File, undo *[]func()) {
	type index struct {
		start, end int
		holder     build.Expr
	}
	var indexes []index
	add := func(e build.Expr, stack []build.Expr, x build.Expr, end build.Position) {
		// Without a line break there is no comment.
		if _, start := x.Span(); start.Line != end.Line {
			if holder := lineHolder(e, stack); holder != nil {
				indexes = append(indexes, index{start.Byte, end.Byte, holder})
			}
		}
	}
	build.Walk(f, func(e build.Expr, stack []build.Expr) {
		switch x := e.(type) {
		case *build.IndexExpr:
			add(e, stack, x.X, x.End)
		case *build.SliceExpr:
			add(e, stack, x.X, x.End)
		}
	})
	if len(indexes) == 0 {
		return
	}
	// take moves comments of a node that starts at the given byte.
	take := func(comments *[]build.Comment, start int) {
		for _, x := range indexes {
			inside := func(c build.Comment) bool {
				return x.start < c.Start.Byte && c.Start.Byte < x.end && x.end <= start
			}
			if !slices.ContainsFunc(*comments, inside) {
				continue
			}
			old, holder := *comments, x.holder.Comment()
			*undo = append(*undo, func() { *comments = old })
			*comments = slices.DeleteFunc(slices.Clone(old), inside)
			before := holder.Before // comments can be the same list
			*undo = append(*undo, func() { holder.Before = before })
			holder.Before = slices.Clone(before)
			for _, c := range old {
				if inside(c) {
					holder.Before = append(holder.Before, c)
				}
			}
		}
	}
	walk(f, func(e build.Expr) {
		start, _ := e.Span()
		take(&e.Comment().Before, start.Byte)
		if block, ok := e.(*build.IfStmt); ok {
			take(&block.ElsePos.Before, block.ElsePos.Pos.Byte)
		}
	})
	take(&f.After, math.MaxInt)
}

// separateComments moves comments that would lose their place at the end of a
// line. Upstream prints a comment after a node at the end of the line on which
// the node is. If the source had more lines, several comments end up there. The
// second goes on a line of its own, where it belongs to whatever follows, and
// one that meets a comment line is joined to it. Such a comment goes above the
// list element, argument or statement that it is in.
//
// As for joinNestedNots, *undo gets functions that restore the tree.
func separateComments(f *build.File, undo *[]func()) {
	// Moving a comment can change the layout, so check the result again. Each
	// time there are fewer comments after nodes, so this ends.
	for {
		moved := false
		for _, s := range misplacedSuffixes(f) {
			if s.holder == nil {
				continue
			}
			moved = true
			node, holder := s.node.Comment(), s.holder.Comment()
			suffix, before := node.Suffix, holder.Before
			*undo = append(*undo, func() { node.Suffix, holder.Before = suffix, before })
			node.Suffix = slices.DeleteFunc(slices.Clone(suffix), func(c build.Comment) bool { return c == s.comment })
			holder.Before = insertComment(before, s.comment)
		}
		if !moved {
			return
		}
	}
}

type suffixComment struct {
	comment      build.Comment
	node, holder build.Expr // holder is the lineHolder of node
}

// misplacedSuffixes returns the comments after nodes that upstream does not
// print at the end of a line of code. Which nodes share a line is only known
// after printing, so this prints f with a marker for every comment.
func misplacedSuffixes(f *build.File) []suffixComment {
	const marker = "#\x00"
	var suffixes []suffixComment
	var restore []func()
	comments := 0
	build.Walk(f, func(e build.Expr, stack []build.Expr) {
		c := e.Comment()
		if len(c.Before)+len(c.Suffix) == 0 {
			return
		}
		comments += len(c.Before) + len(c.Suffix)
		old := *c
		restore = append(restore, func() { *c = old })
		c.Before, c.Suffix = slices.Clone(c.Before), slices.Clone(c.Suffix)
		for i := range c.Before {
			if c.Before[i].Token != "" { // otherwise a blank line
				c.Before[i].Token = marker
			}
		}
		for i := range c.Suffix {
			c.Suffix[i].Token = fmt.Sprintf("%s%d\x00", marker, len(suffixes))
			suffixes = append(suffixes, suffixComment{old.Suffix[i], e, lineHolder(e, stack)})
		}
	})
	var out []byte
	if len(suffixes) > 0 && comments > 1 {
		out = build.FormatWithoutRewriting(f)
	}
	for _, fn := range restore {
		fn()
	}

	var misplaced []suffixComment
	afterBracket := false
	for line := range bytes.Lines(out) {
		line = bytes.TrimSpace(line)
		text, isComment := bytes.CutPrefix(line, []byte(marker))
		if !isComment {
			afterBracket = bytes.HasSuffix(line, []byte("(")) || bytes.HasSuffix(line, []byte("[")) || bytes.HasSuffix(line, []byte("{"))
			continue
		}
		if i := bytes.Index(text, []byte(marker)); i >= 0 {
			text = text[i+len(marker):] // joined to a comment line
		} else if afterBracket {
			continue // upstream puts these above the first element
		}
		if number, _, ok := bytes.Cut(text, []byte("\x00")); ok {
			if i, err := strconv.Atoi(string(number)); err == nil {
				misplaced = append(misplaced, suffixes[i])
			}
		}
	}
	return misplaced
}

// keepAliasComments moves comments between the two names of a = "b" in a load.
// Upstream prints only the comments above the first and after the second.
func keepAliasComments(load *build.LoadStmt, undo *[]func()) {
	for i, to := range load.To {
		from := load.From[i]
		if to == from || len(to.Suffix)+len(from.Before) == 0 {
			continue
		}
		oldTo, oldFrom := to.Comments, from.Comments
		*undo = append(*undo, func() { to.Comments, from.Comments = oldTo, oldFrom })
		to.Before, from.Before = slices.Concat(to.Before, from.Before), nil
		from.Suffix, to.Suffix = slices.Concat(to.Suffix, from.Suffix), nil
	}
}

// lineHolder returns the innermost node around e, or e itself, that can have a
// comment line above it: a statement or something between brackets.
func lineHolder(e build.Expr, stack []build.Expr) build.Expr {
	for i, parent := range slices.Backward(stack) {
		switch p := parent.(type) {
		case *build.DefStmt:
			if e != p.Type && e != p.TypeParams && e != p.ParamsEnd && e != p.ColonPos {
				return e
			}
		case *build.File, *build.ListExpr, *build.SetExpr, *build.DictExpr, *build.ParenExpr, *build.Comprehension:
			return e
		case *build.TupleExpr:
			if !p.NoBrackets {
				return e
			}
		case *build.LoadStmt:
			// The comments above a symbol are printed from its local name.
			for i, from := range p.From {
				if e == build.Expr(from) {
					return p.To[i]
				}
			}
			return e
		case *build.CallExpr:
			if e != p.X {
				return e
			}
		case *build.ForStmt:
			if e != p.Vars && e != p.X {
				return e
			}
		case *build.IfStmt:
			if e != p.Cond {
				return e
			}
			// A comment above an elif would turn it into an else.
			if i > 0 && isElif(stack[i-1], p) {
				if cond, ok := p.Cond.(*build.ParenExpr); ok {
					return cond.X
				}
				return p.True[0]
			}
		}
		e = parent
	}
	return nil
}
