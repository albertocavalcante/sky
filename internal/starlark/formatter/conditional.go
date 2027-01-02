package formatter

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/printer"
)

// Upstream prints a conditional on one line, so a comment between its operands
// moves to another operand or out of the conditional. keepConditionalComments
// formats src, with the tree f, without that.
//
// It formats the file as usual and compares the places of the comments. Where
// a comment of a conditional moved, it prints the text of the source instead
// of that conditional, or if that is not enough, of the expression around it.
func keepConditionalComments(src []byte, f *build.File, path string, kind filekind.Kind) ([]byte, error) {
	places := conditionalPlaces(src, f)
	// levels has for each misplaced comment how far to go out from the
	// innermost conditional that has it.
	levels := map[int]int{}
	for {
		conditionals := commentedConditionals(src, f, places)
		keep := map[build.Expr]span{}
		for offset, level := range levels {
			chain := conditionals[offset]
			if level >= len(chain) {
				i := slices.IndexFunc(places, func(p commentPlace) bool { return p.offset == offset })
				line := 1 + bytes.Count(src[:offset], []byte("\n"))
				return nil, fmt.Errorf("%w: %s:%d: a comment in a multiline conditional would move, so move it above the statement: %s", ErrInvalidFormattedOutput, path, line, places[i].text)
			}
			start, end := chain[level].Span()
			keep[chain[level]] = span{start, end}
		}
		out := formatKeeping(f, src, kind, keep)
		var moved []int
		if formatted, err := parse(out, path, kind); err == nil {
			moved = movedComments(places, conditionalPlaces(out, formatted), conditionals)
			if len(moved) == 0 {
				return out, nil
			}
		} else {
			// The rewrites can remove parentheses that a kept expression with
			// line breaks needs, so keep more.
			moved = slices.Collect(maps.Keys(levels))
			last := func(offset int) bool { return levels[offset]+1 >= len(conditionals[offset]) }
			if len(moved) == 0 || slices.ContainsFunc(moved, last) {
				return nil, fmt.Errorf("%w: %s: %w", ErrInvalidFormattedOutput, path, err)
			}
		}
		for _, offset := range moved {
			if _, ok := levels[offset]; ok {
				levels[offset]++
			} else {
				levels[offset] = 0
			}
		}
		// Formatting changed the tree, so start again from a new one.
		var err error
		if f, err = parse(src, path, kind); err != nil {
			return nil, fmt.Errorf("parsing %s: %w", path, err)
		}
	}
}

// formatConservatively formats src with the CST engine, which leaves commented
// conditionals as they are. It is for files that keepConditionalComments cannot
// format. first is the default way, with its checks.
func formatConservatively(src []byte, path string, kind filekind.Kind, first func([]byte) ([]byte, error)) ([]byte, error) {
	engine := cstEngine{light: true}
	out, err := engine.Format(src, path, kind)
	if err != nil {
		return nil, err
	}
	// The next run must give the same, also if it can use the default way.
	out, err = checkedOutput(src, out, path, kind, func(out []byte) ([]byte, error) {
		if next, err := first(out); err == nil {
			return next, nil
		}
		return engine.Format(out, path, kind)
	})
	if err != nil {
		return nil, err
	}
	before, err := parse(src, path, kind)
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	after, err := parse(out, path, kind)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrInvalidFormattedOutput, path, err)
	}
	places := conditionalPlaces(src, before)
	moved := movedComments(places, conditionalPlaces(out, after), commentedConditionals(src, before, places))
	// The usual output is the same if only the layout differs. It changes the
	// trees.
	if len(moved) > 0 || !bytes.Equal(formatKeeping(before, src, kind, nil), formatKeeping(after, out, kind, nil)) {
		return nil, fmt.Errorf("%w: %s: cannot preserve conditional comments", ErrInvalidFormattedOutput, path)
	}
	return out, nil
}

// commentGap is what can be between a conditional and the comment after it.
const commentGap = " \t\r\n,"

// hasCommentedConditional reports whether f, the tree of src, has a multiline
// conditional with a comment.
func hasCommentedConditional(src []byte, f *build.File) bool {
	if !bytes.ContainsRune(src, '#') || !bytes.Contains(src, []byte("else")) {
		return false
	}
	found := false
	build.Walk(f, func(e build.Expr, _ []build.Expr) {
		if conditional, ok := e.(*build.ConditionalExpr); ok && !found {
			start, end := conditional.Span()
			after := bytes.TrimLeft(src[end.Byte:], commentGap)
			found = start.Line != end.Line && (bytes.ContainsRune(src[start.Byte:end.Byte], '#') || bytes.HasPrefix(after, []byte("#")))
		}
	})
	return found
}

// commentedConditionals returns the comments of multiline conditionals by
// offset. The value has the innermost conditional with the comment and the
// expressions around it that formatKeeping can keep, from the inside out.
func commentedConditionals(src []byte, f *build.File, places []commentPlace) map[int][]build.Expr {
	result := map[int][]build.Expr{}
	walkConditionals(src, f, places, func(e build.Expr, stack []build.Expr, inside []int) {
		if start, end := e.Span(); start.Line == end.Line {
			return
		}
		chain := []build.Expr{e}
		child := e
		for _, parent := range slices.Backward(stack) {
			if canKeep(parent) {
				chain = append(chain, parent)
			}
			if isStatementOwner(parent, child) {
				break
			}
			child = parent
		}
		_, end := e.Span()
		first := true
		for _, i := range inside {
			// Later comments after the last operand belong to what follows.
			if offset := places[i].offset; offset < end.Byte || first {
				result[offset] = chain // the innermost comes last
				first = offset < end.Byte
			}
		}
	})
	return result
}

// walkConditionals calls visit for every conditional in f, from the outside
// in, with the indexes of the comments in it and of those right after the last
// operand. A comment line next to a comma belongs to what follows, so it is
// not among them. Nor are those after the last parameter of a def: upstream
// moves them to the end of the header.
func walkConditionals(src []byte, f *build.File, places []commentPlace, visit func(e build.Expr, stack []build.Expr, inside []int)) {
	build.Walk(f, func(e build.Expr, stack []build.Expr) {
		if _, ok := e.(*build.ConditionalExpr); !ok {
			return
		}
		start, end := e.Span()
		isParam := false
		child := e
		for _, parent := range slices.Backward(stack) {
			if isStatementOwner(parent, child) {
				break
			}
			if _, ok := parent.(*build.DefStmt); ok {
				_, paramEnd := child.Span()
				isParam = paramEnd.Byte == end.Byte
			}
			child = parent
		}
		var inside []int
		for i, p := range places {
			if p.offset >= start.Byte && (p.offset < end.Byte || !isParam && isAfter(src, end.Byte, p.offset)) {
				inside = append(inside, i)
			}
		}
		visit(e, stack, inside)
	})
}

// isAfter reports whether the comment at offset belongs to the expression that
// ends at end.
func isAfter(src []byte, end, offset int) bool {
	gap := src[end:offset]
	if len(bytes.Trim(gap, " \t,")) == 0 {
		return true
	}
	comma := false
	for line := range bytes.Lines(gap) {
		line, _, _ = bytes.Cut(line, []byte("#"))
		if len(bytes.Trim(line, commentGap)) > 0 {
			return false
		}
		comma = comma || bytes.ContainsRune(line, ',')
	}
	for line := range bytes.Lines(src[offset:]) {
		line, _, _ = bytes.Cut(line, []byte("#"))
		if line = bytes.TrimSpace(line); len(line) > 0 {
			return !comma && line[0] != ','
		}
	}
	return !comma
}

// canKeep reports whether formatKeeping can keep e, an expression around a
// conditional.
func canKeep(e build.Expr) bool {
	switch e.(type) {
	case *build.File, *build.DefStmt, *build.ForStmt, *build.IfStmt, *build.KeyValueExpr:
		return false
	}
	return true
}

// isStatementOwner reports whether child is a statement in parent.
func isStatementOwner(parent, child build.Expr) bool {
	switch p := parent.(type) {
	case *build.File:
		return true
	case *build.DefStmt:
		return slices.Contains(p.Body, child)
	case *build.ForStmt:
		return slices.Contains(p.Body, child)
	case *build.IfStmt:
		return slices.Contains(p.True, child) || slices.Contains(p.False, child)
	}
	return false
}

type span struct{ start, end build.Position }

// formatKeeping formats f, the tree of src, but prints the nodes in keep as
// they are in src.
func formatKeeping(f *build.File, src []byte, kind filekind.Kind, keep map[build.Expr]span) []byte {
	// The rewrites can remove parentheses. So the spans in keep are from before
	// them, and kept parentheses are marked.
	for e := range keep {
		if e, ok := e.(*build.ParenExpr); ok {
			e.ForceMultiLine = true
		}
	}
	rewriteBuildtoolsTree(f, kind)
	if len(keep) == 0 {
		return printer.FormatWithoutRewriting(f)
	}

	// Print a string with a unique value, then replace it.
	prefix := "sky_conditional_"
	for bytes.Contains(src, []byte(prefix)) {
		prefix += "_"
	}
	type keptNode struct {
		expr build.Expr
		span span
	}
	var kept []keptNode
	build.Edit(f, func(e build.Expr, _ []build.Expr) build.Expr {
		s, ok := keep[e]
		if !ok {
			return nil
		}
		name := fmt.Sprintf("%s%d_", prefix, len(kept))
		kept = append(kept, keptNode{e, s})
		// The positions make upstream break the lines around it as before.
		placeholder := &build.StringExpr{Value: name, Token: `"` + name + `"`, Start: s.start, End: s.end}
		placeholder.Comments = *e.Comment()
		placeholder.Suffix = nil
		build.Walk(e, func(x build.Expr, _ []build.Expr) {
			placeholder.Suffix = append(placeholder.Suffix, x.Comment().Suffix...)
		})
		return placeholder
	})
	dropComments(f, slices.Collect(maps.Values(keep)))

	out := printer.FormatWithoutRewriting(f)
	for i, node := range kept {
		before, after, _ := bytes.Cut(out, fmt.Appendf(nil, `"%s%d_"`, prefix, i))
		out = slices.Concat(before, moveText(src, node.expr, node.span, before), after)
	}
	return out
}

// dropComments removes the comments in spans from f. Upstream gives some of
// them to a node outside, which would print them again.
func dropComments(f *build.File, spans []span) {
	drop := func(e build.Expr) {
		c := e.Comment()
		for _, list := range []*[]build.Comment{&c.Before, &c.Suffix, &c.After} {
			*list = slices.DeleteFunc(slices.Clone(*list), func(c build.Comment) bool {
				return slices.ContainsFunc(spans, func(s span) bool {
					return s.start.Byte <= c.Start.Byte && c.Start.Byte < s.end.Byte
				})
			})
		}
	}
	build.Walk(f, func(e build.Expr, _ []build.Expr) {
		drop(e)
		switch e := e.(type) {
		case *build.ListExpr:
			drop(&e.End)
		case *build.SetExpr:
			drop(&e.End)
		case *build.DictExpr:
			drop(&e.End)
		case *build.TupleExpr:
			drop(&e.End)
		case *build.ParenExpr:
			drop(&e.End)
		case *build.CallExpr:
			drop(&e.End)
		case *build.IfStmt:
			drop(&e.ElsePos)
		}
	})
}

// moveText returns the source text of e with its lines after the first
// indented for the place after before.
func moveText(src []byte, e build.Expr, s span, before []byte) []byte {
	start, end := s.start, s.end
	lines := strings.Split(string(src[start.Byte:end.Byte]), "\n")

	// The lines of a multiline string must stay as they are.
	fixed := map[int]bool{}
	endsInString := map[int]bool{}
	build.Walk(e, func(x build.Expr, _ []build.Expr) {
		if x, ok := x.(*build.StringExpr); ok {
			for line := x.Start.Line; line < x.End.Line; line++ {
				endsInString[line-start.Line] = true
				fixed[line-start.Line+1] = true
			}
		}
	})
	least := -1
	for i, line := range lines {
		if !endsInString[i] {
			lines[i] = strings.TrimRight(line, " \t\r")
		}
		if indent := indentOf(line); i > 0 && !fixed[i] && lines[i] != "" && (least < 0 || indent < least) {
			least = indent
		}
	}

	from := string(src[bytes.LastIndexByte(src[:start.Byte], '\n')+1 : start.Byte])
	to := string(before[bytes.LastIndexByte(before, '\n')+1:])
	first := func(line string) bool { return strings.TrimSpace(line) == "" }
	var shift int
	switch {
	case first(to) && !first(from):
		shift = len(to) - least // now on a line of its own
	case least >= len(from):
		shift = len(to) - len(from) // aligned with the start
	default:
		shift = indentOf(to) - indentOf(from)
	}
	for i, line := range lines {
		if i > 0 && !fixed[i] && line != "" {
			indent := indentOf(line)
			lines[i] = strings.Repeat(" ", max(0, indent+shift)) + line[indent:]
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

func indentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " \t"))
}

// commentPlace says where a comment of a conditional is, in a way that
// formatting keeps.
type commentPlace struct {
	offset int
	text   string
	// conditional has the names of the arguments around the outermost
	// conditional with the comment, and its tokens. index is the number of
	// these tokens before the comment. Commas and parentheses do not count.
	conditional string
	index       int
	// copy is the number of the conditional among equal ones. The names above
	// are needed because upstream sorts arguments.
	copy int
	// before is the token before the comment, except commas. It tells whether
	// the comment is before or after a parenthesis.
	before string
	// ownLine is also set after an opening bracket: upstream moves such a
	// comment to the next line.
	ownLine bool
	// previous is the comment before it, if there is no token between them.
	previous string
}

// conditionalPlaces returns the comments of src, which has the tree f. Those
// outside conditionals have no conditional and index.
func conditionalPlaces(src []byte, f *build.File) []commentPlace {
	places, code := commentPlaces(src)
	tokenAt := func(offset int) int {
		i, _ := slices.BinarySearchFunc(code, offset, func(t codeToken, offset int) int { return t.offset - offset })
		return i
	}
	outermostEnd := 0
	seen := map[string]int{}
	walkConditionals(src, f, places, func(e build.Expr, stack []build.Expr, inside []int) {
		start, end := e.Span()
		if start.Byte < outermostEnd {
			return
		}
		outermostEnd = end.Byte
		first := tokenAt(start.Byte)
		var text strings.Builder
		for _, parent := range stack {
			if assign, ok := parent.(*build.AssignExpr); ok {
				if name, ok := assign.LHS.(*build.Ident); ok {
					text.WriteString(name.Name + "=\n")
				}
			}
		}
		for _, token := range code[first:tokenAt(end.Byte)] {
			text.WriteString(token.text + "\n")
		}
		seen[text.String()]++
		for _, i := range inside {
			places[i].conditional = text.String()
			places[i].copy = seen[text.String()]
			places[i].index -= first
			if places[i].offset >= end.Byte {
				places[i].previous = "" // the comments after it can change their order
			}
		}
	})
	return places
}

type codeToken struct {
	offset int
	text   string
}

// commentPlaces returns the comments of src and its tokens without commas and
// parentheses. The index of a comment is the number of those before it.
func commentPlaces(src []byte) ([]commentPlace, []codeToken) {
	all := string(src) // the texts are parts of it
	var places []commentPlace
	var code []codeToken
	before, end := "", 0
	for kind, span := range lexer.Spans(src) {
		if span.Start == span.End && kind != syntax.KindEOF || span.Start < end {
			continue // layout
		}
		text := all[span.Start:span.End]
		if kind == syntax.KindString {
			if value, _, err := build.Unquote(text); err == nil {
				text = `"` + value
			}
		}
		gap := all[end:span.Start]
		previous, ownLine := "", before == "(" || before == "[" || before == "{"
		for line := range strings.Lines(gap) {
			if i := strings.IndexByte(line, '#'); i >= 0 {
				comment := strings.TrimRight(line[i:], " \t\r\n")
				places = append(places, commentPlace{offset: end + i, text: comment, index: len(code), before: before, ownLine: ownLine, previous: previous})
				previous = comment
			}
			end += len(line)
			ownLine = true
		}
		end = span.End
		if text == "," {
			continue
		}
		before = text
		if text != "(" && text != ")" {
			code = append(code, codeToken{span.Start, text})
		}
	}
	return places, code
}

// commentCounts returns how often src has each comment.
func commentCounts(src []byte) map[string]int {
	all := string(src)
	counts := map[string]int{}
	end := 0
	for kind, span := range lexer.Spans(src) {
		if span.Start == span.End && kind != syntax.KindEOF || span.Start < end {
			continue // layout
		}
		for line := range strings.Lines(all[end:span.Start]) {
			if i := strings.IndexByte(line, '#'); i >= 0 {
				counts[strings.TrimRight(line[i:], " \t\r\n")]++
			}
		}
		end = span.End
	}
	return counts
}

// movedComments returns the offsets of the comments of conditionals that have
// another place in after.
func movedComments(before, after []commentPlace, conditionals map[int][]build.Expr) []int {
	counts := map[commentPlace]int{}
	add := func(places []commentPlace, n int) {
		for _, p := range places {
			p.offset = 0
			counts[p] += n
		}
	}
	add(before, 1)
	add(after, -1)
	var moved []int
	for _, p := range before {
		offset := p.offset
		p.offset = 0
		if _, ok := conditionals[offset]; ok && counts[p] != 0 {
			moved = append(moved, offset)
		}
	}
	return moved
}
