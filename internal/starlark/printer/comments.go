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

// keepStatementComments keeps comments in the statements they are in, where
// upstream gives them to another one.
func keepStatementComments(f *build.File, undo *[]func()) {
	keepStartComments(f, undo)
	keepComprehensionComments(f, undo)
}

// keepComprehensionComments keeps a comment written after "in" in a
// comprehension clause (for i in  # why\n z) inside the comprehension instead
// of letting upstream flush it after the closing bracket.
func keepComprehensionComments(f *build.File, undo *[]func()) {
	walk(f, func(e build.Expr) {
		comp, ok := e.(*build.Comprehension)
		if !ok {
			return
		}
		for _, clause := range comp.Clauses {
			fc, ok := clause.(*build.ForClause)
			if !ok || fc.Vars == nil || fc.X == nil {
				continue
			}
			xStart, _ := fc.X.Span()
			_, varsEnd := fc.Vars.Span()
			if xStart.Line == 0 || varsEnd.Byte == 0 {
				continue
			}
			var targets []*build.Comments
			walk(fc.Vars, func(sub build.Expr) {
				if len(sub.Comment().Suffix) > 0 {
					targets = append(targets, sub.Comment())
				}
			})
			for _, tc := range targets {
				var moved []build.Comment
				for _, c := range tc.Suffix {
					if c.Start.Line > 0 && c.Start.Line < xStart.Line && c.Start.Byte >= varsEnd.Byte {
						moved = append(moved, c)
					}
				}
				if len(moved) == 0 {
					continue
				}
				oldSuffix := tc.Suffix
				xComments := fc.X.Comment()
				oldBefore := xComments.Before
				oldMulti := comp.ForceMultiLine
				*undo = append(*undo, func() {
					tc.Suffix = oldSuffix
					xComments.Before = oldBefore
					comp.ForceMultiLine = oldMulti
				})
				tc.Suffix = slices.DeleteFunc(slices.Clone(oldSuffix), func(c build.Comment) bool {
					return slices.Contains(moved, c)
				})
				for _, c := range moved {
					xComments.Before = insertComment(xComments.Before, c)
				}
				comp.ForceMultiLine = true
			}
		}
	})
}

// attachBefore inserts c into holder's Before comments. If holder is an
// unparenthesized elif condition, it wraps the condition in parentheses first
// so the comment stays in the condition instead of turning the elif into else
// or moving into the body block.
func attachBefore(holder commentHolder, c build.Comment, undo *[]func()) {
	if holder.elif != nil {
		orig := holder.elif.Cond
		if paren, ok := orig.(*build.ParenExpr); ok {
			target := paren.X.Comment()
			oldBefore := target.Before
			*undo = append(*undo, func() { target.Before = oldBefore })
			target.Before = insertComment(oldBefore, c)
			return
		}
		target := orig.Comment()
		oldBefore := target.Before
		*undo = append(*undo, func() {
			holder.elif.Cond = orig
			target.Before = oldBefore
		})
		holder.elif.Cond = &build.ParenExpr{X: orig, ForceMultiLine: true}
		target.Before = insertComment(oldBefore, c)
		return
	}
	target := holder.node.Comment()
	oldBefore := target.Before
	*undo = append(*undo, func() { target.Before = oldBefore })
	target.Before = insertComment(oldBefore, c)
}

type commentHolder struct {
	node build.Expr
	elif *build.IfStmt // set when the holder is an unparenthesized elif condition
}

func (h commentHolder) empty() bool { return h.node == nil && h.elif == nil }

// keepStartComments moves comments that upstream gives to a node on an earlier
// line (or an earlier sibling on the same line). It takes the last node that
// ends before the comment, but in
//
//	y = 1
//	if (not  # why
//	        a):
//
// that is another statement. Such a comment goes above the list element,
// argument or statement that it is in.
//
// Each change adds a function to *undo before it is made. Running them in reverse
// order restores the tree, also after a panic.
func keepStartComments(f *build.File, undo *[]func()) {
	type candidate struct {
		comments *[]build.Comment // where upstream put it
		comment  build.Comment
		node     int           // start of the node with comments
		inner    int           // start of the innermost node around the comment
		holder   commentHolder // the lineHolder there
	}
	var candidates []candidate
	addAfterLine := func(comments *[]build.Comment, node int, line int) {
		for _, c := range *comments {
			if c.Start.Line > line {
				candidates = append(candidates, candidate{comments, c, node, -1, commentHolder{}})
			}
		}
	}
	addAfterByte := func(comments *[]build.Comment, node int, endByte int) {
		for _, c := range *comments {
			if c.Start.Byte >= endByte {
				candidates = append(candidates, candidate{comments, c, node, -1, commentHolder{}})
			}
		}
	}
	if len(f.Stmt) > 0 {
		if start, _ := f.Stmt[0].Span(); start.Line != 0 {
			addAfterLine(&f.Before, -1, start.Line-1)
		}
	}
	noBracketTupleElems := map[build.Expr]bool{}
	walk(f, func(e build.Expr) {
		if t, ok := e.(*build.TupleExpr); ok && t.NoBrackets {
			for _, elem := range t.List {
				noBracketTupleElems[elem] = true
			}
		}
	})
	walk(f, func(e build.Expr) {
		if comments := &e.Comment().Suffix; len(*comments) > 0 {
			if start, end := e.Span(); end.Line != 0 {
				if noBracketTupleElems[e] {
					addAfterLine(comments, start.Byte, end.Line)
				} else {
					addAfterByte(comments, start.Byte, end.Byte)
				}
			}
		}
		if block, ok := e.(*build.IfStmt); ok && len(block.ElsePos.Suffix) > 0 {
			// With a comment here, upstream prints an elif as an if in an else.
			isElifBlock := false
			if len(block.False) == 1 {
				if next, ok := block.False[0].(*build.IfStmt); ok && next.If == block.ElsePos.Pos {
					isElifBlock = true
					addAfterLine(&block.ElsePos.Suffix, -1, 0)
				}
			}
			// Upstream also attaches a comment from the first statement of an
			// else body (e.g. "if (not # why" or "(not # why") to ElsePos.Suffix.
			if !isElifBlock && block.ElsePos.Pos.Line != 0 {
				addAfterLine(&block.ElsePos.Suffix, block.ElsePos.Pos.Byte, block.ElsePos.Pos.Line)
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
				if holder := lineHolder(e, stack); !holder.empty() {
					c.inner, c.holder = start.Byte, holder
				}
			}
		}
	})
	for _, c := range candidates {
		if c.holder.empty() || c.node >= c.inner {
			continue
		}
		old := *c.comments
		*undo = append(*undo, func() { *c.comments = old })
		*c.comments = slices.DeleteFunc(slices.Clone(old), func(other build.Comment) bool { return other == c.comment })
		attachBefore(c.holder, c.comment, undo)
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
// As for keepStartComments, *undo gets functions that restore the tree.
func keepIndexComments(f *build.File, undo *[]func()) {
	type index struct {
		start, end int
		holder     commentHolder
	}
	var indexes []index
	add := func(e build.Expr, stack []build.Expr, x build.Expr, end build.Position) {
		// Without a line break there is no comment.
		if _, start := x.Span(); start.Line != end.Line {
			if holder := lineHolder(e, stack); !holder.empty() {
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
			old := *comments
			*undo = append(*undo, func() { *comments = old })
			*comments = slices.DeleteFunc(slices.Clone(old), inside)
			for _, c := range old {
				if inside(c) {
					attachBefore(x.holder, c, undo)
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
// As for keepStartComments, *undo gets functions that restore the tree.
func separateComments(f *build.File, undo *[]func()) {
	// Moving a comment can change the layout, so check the result again. Each
	// time there are fewer comments after nodes, so this ends.
	for {
		moved := false
		for _, s := range misplacedSuffixes(f) {
			if s.holder.empty() {
				continue
			}
			moved = true
			node := s.node.Comment()
			suffix := node.Suffix
			*undo = append(*undo, func() { node.Suffix = suffix })
			node.Suffix = slices.DeleteFunc(slices.Clone(suffix), func(c build.Comment) bool { return c == s.comment })
			attachBefore(s.holder, s.comment, undo)
		}
		if !moved {
			return
		}
	}
}

type suffixComment struct {
	comment   build.Comment
	node      build.Expr
	holder    commentHolder // the lineHolder of node
	container bool          // node owns an opening bracket whose suffix belongs above its first element
}

func ownsOpeningBracket(e build.Expr, stack []build.Expr) bool {
	if isBracketOwner(e) {
		return true
	}
	if len(stack) > 0 {
		switch p := stack[len(stack)-1].(type) {
		case *build.IndexExpr:
			return p.X == e
		case *build.SliceExpr:
			return p.X == e
		case *build.CallExpr:
			return p.X == e
		}
	}
	return false
}

func isBracketOwner(e build.Expr) bool {
	switch e.(type) {
	case *build.CallExpr, *build.ListExpr, *build.DictExpr, *build.TupleExpr,
		*build.ParenExpr, *build.SetExpr, *build.LoadStmt, *build.Comprehension,
		*build.DefStmt, *build.IndexExpr, *build.SliceExpr:
		return true
	}
	return false
}

// misplacedSuffixes returns the comments after nodes that upstream does not
// print at the end of a line of code. Which nodes share a line is only known
// after printing, so this prints f with a marker for every comment.
func misplacedSuffixes(f *build.File) []suffixComment {
	const marker = "#\x00"
	var suffixes []suffixComment
	var restore []func()
	build.Walk(f, func(e build.Expr, stack []build.Expr) {
		c := e.Comment()
		if len(c.Before)+len(c.Suffix) == 0 {
			return
		}
		old := *c
		restore = append(restore, func() { *c = old })
		c.Before, c.Suffix = slices.Clone(c.Before), slices.Clone(c.Suffix)
		for i := range c.Before {
			if c.Before[i].Token != "" { // otherwise a blank line
				c.Before[i].Token = marker
			}
		}
		owner := ownsOpeningBracket(e, stack)
		for i := range c.Suffix {
			c.Suffix[i].Token = fmt.Sprintf("%s%d\x00", marker, len(suffixes))
			suffixes = append(suffixes, suffixComment{old.Suffix[i], e, lineHolder(e, stack), owner})
		}
	})
	var out []byte
	if len(suffixes) > 0 {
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
		joined := false
		if i := bytes.Index(text, []byte(marker)); i >= 0 {
			text = text[i+len(marker):] // joined to a comment line
			joined = true
		}
		if number, _, ok := bytes.Cut(text, []byte("\x00")); ok {
			if i, err := strconv.Atoi(string(number)); err == nil {
				if !joined && afterBracket && suffixes[i].container {
					continue // upstream puts a container's own bracket suffix above its first element
				}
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
func lineHolder(e build.Expr, stack []build.Expr) commentHolder {
	for i, parent := range slices.Backward(stack) {
		switch p := parent.(type) {
		case *build.DefStmt:
			if e != p.Type && e != p.TypeParams && e != p.ParamsEnd && e != p.ColonPos {
				return commentHolder{node: e}
			}
		case *build.File, *build.ListExpr, *build.SetExpr, *build.DictExpr, *build.ParenExpr, *build.Comprehension:
			return commentHolder{node: e}
		case *build.TupleExpr:
			if !p.NoBrackets {
				return commentHolder{node: e}
			}
		case *build.LoadStmt:
			// The comments above a symbol are printed from its local name.
			for i, from := range p.From {
				if e == build.Expr(from) {
					return commentHolder{node: p.To[i]}
				}
			}
			return commentHolder{node: e}
		case *build.CallExpr:
			if e != p.X {
				return commentHolder{node: e}
			}
		case *build.ForStmt:
			if e != p.Vars && e != p.X {
				return commentHolder{node: e}
			}
		case *build.IfStmt:
			if e != p.Cond {
				return commentHolder{node: e}
			}
			// A comment above an elif would turn it into an else.
			if i > 0 && isElif(stack[i-1], p) {
				if cond, ok := p.Cond.(*build.ParenExpr); ok {
					return commentHolder{node: cond.X}
				}
				return commentHolder{elif: p}
			}
		}
		e = parent
	}
	return commentHolder{}
}
