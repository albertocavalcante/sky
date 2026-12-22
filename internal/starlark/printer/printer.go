// Package printer prints buildtools syntax trees without changing what they
// mean.
//
// The upstream printer escapes every non-ASCII byte and carriage return when
// it requotes a string. Starlark rejects the resulting "\303\251", and a line
// ending turned into "\r" changes the value. This package prepares the tree so
// that upstream prints such strings as they were written.
//
// Upstream also groups "not not a in b" wrongly (see joinNestedNots) and deletes
// comments (see keepComments). Everything else is printed by upstream.
package printer

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bazelbuild/buildtools/build"
)

// Format applies the buildifier rewrites to f and prints it, like
// [build.Format].
func Format(f *build.File) []byte {
	Rewrite(f)
	return FormatWithoutRewriting(f)
}

// Rewrite applies the buildifier rewrites for f's type, like [build.Rewrite].
// After it the tree is only good for printing.
func Rewrite(f *build.File) {
	rewrite(f, func() {
		restore := keepComments(f)
		build.Rewrite(f)
		restore()
	})
}

// layoutRewrites are the upstream rewrites that change neither the order of
// evaluation nor a value, except the indentation of a docstring.
//
// The other rewrites for .bzl files are loadTop, sameOriginLoad and
// sortLoadStatements, which change when a file is loaded, loadsort,
// reorderarguments, and listsort, which sorts lists with a "keep sorted" comment
// and removes repeated strings from them.
var layoutRewrites = build.Rewriter{RewriteSet: []string{"formatdocstrings", "editoctal", "editfloat", "collapseEmpty"}}

// RewriteLayout is like [Rewrite] for a file that is neither Bazel's nor Buck2's.
// Those hosts load all files before they run the first statement. In others, for
// example Tilt, a load runs where it stands.
func RewriteLayout(f *build.File) {
	rewrite(f, func() { layoutRewrites.Rewrite(f) })
}

func rewrite(f *build.File, upstream func()) {
	// Join first: it moves comments, and upstream keeps the parentheses of a
	// commented operand.
	// The tree is not printed again after the rewrites, so it is not restored.
	var undo []func()
	joinNestedNots(f, &undo)
	keepStatementComments(f, &undo)
	alignDocstrings(f)
	upstream()
	repairFloats(f)
	repairNumberAttributes(f)
}

// alignDocstrings makes upstream indent docstrings like the code around them.
//
// Upstream moves a docstring from its column to four times its depth in the
// tree. An elif is an if statement inside the previous one, so its body is
// deeper in the tree than it is printed. The columns are not used otherwise.
func alignDocstrings(f *build.File) {
	build.Walk(f, func(e build.Expr, stack []build.Expr) {
		def, ok := e.(*build.DefStmt)
		if !ok || len(def.Body) == 0 {
			return
		}
		docstring, ok := def.Body[0].(*build.StringExpr)
		if !ok {
			return
		}
		for i := 1; i < len(stack); i++ {
			if isElif(stack[i-1], stack[i]) {
				docstring.Start.LineRune += 4
			}
		}
	})
}

// repairFloats corrects what upstream does to unusual floats: it writes 00.5 as
// an octal number, 0o0.5, and drops the exponent of 1.5e0.
func repairFloats(f *build.File) {
	walk(f, func(e build.Expr) {
		literal, ok := e.(*build.LiteralExpr)
		if !ok {
			return
		}
		if digits, ok := strings.CutPrefix(literal.Token, "0o"); ok && strings.ContainsAny(digits, ".eE") {
			literal.Token = strings.TrimLeft(digits, "0")
			if !isDigit(literal.Token[0]) {
				literal.Token = "0" + literal.Token
			}
		}
		if strings.Contains(literal.Token, ".") && strings.HasSuffix(literal.Token, "e") {
			literal.Token += "0"
		}
	})
}

// repairNumberAttributes puts back the parentheses in (1).x. Upstream removes
// them in build files, and 1.x is not valid.
func repairNumberAttributes(f *build.File) {
	walk(f, func(e build.Expr) {
		dot, ok := e.(*build.DotExpr)
		if !ok {
			return
		}
		if number, ok := dot.X.(*build.LiteralExpr); ok && !strings.Contains(number.Token, ".") {
			start, end := number.Span()
			dot.X = &build.ParenExpr{Start: start, X: number, End: build.End{Pos: end}}
		}
	})
}

// bracketCommentedTuples adds the parentheses to a tuple without them that has a
// comment. Upstream prints it on several lines and with a comma at the end,
// which is only valid in parentheses.
//
// Upstream gives a comment inside an element, as in (a), (not  # why, to the
// element before. It goes above its own element instead.
func bracketCommentedTuples(f *build.File, undo *[]func()) {
	walk(f, func(e build.Expr) {
		tuple, ok := e.(*build.TupleExpr)
		if !ok || !tuple.NoBrackets || !slices.ContainsFunc(tuple.List, hasComments) {
			return
		}
		*undo = append(*undo, func() { tuple.NoBrackets = true })
		tuple.NoBrackets = false
		for i, next := range tuple.List[1:] {
			from, to := tuple.List[i].Comment(), next.Comment()
			start, _ := next.Span()
			for _, c := range from.Suffix {
				if start.Byte <= c.Start.Byte {
					suffix, before := from.Suffix, to.Before
					*undo = append(*undo, func() { from.Suffix, to.Before = suffix, before })
					from.Suffix = slices.DeleteFunc(slices.Clone(suffix), func(other build.Comment) bool { return other == c })
					to.Before = insertComment(before, c)
				}
			}
		}
	})
}

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

// isElif reports whether upstream prints inner as an elif of outer.
func isElif(outer, inner build.Expr) bool {
	block, ok := outer.(*build.IfStmt)
	if !ok || len(block.False) != 1 || block.False[0] != inner || len(block.ElsePos.Suffix) != 0 {
		return false
	}
	next, ok := inner.(*build.IfStmt)
	return ok && len(next.Before) == 0
}

// FormatWithoutRewriting prints f, like [build.FormatWithoutRewriting].
//
// It edits f while printing and restores it before returning, so one tree must
// not be printed concurrently.
func FormatWithoutRewriting(f *build.File) []byte {
	var undo []func()
	defer func() {
		// In reverse, in case a node occurs twice in the tree.
		for i := len(undo) - 1; i >= 0; i-- {
			undo[i]()
		}
	}()
	joinNestedNots(f, &undo)
	keepStatementComments(f, &undo)
	keepIndexComments(f, &undo)
	for _, stmt := range f.Stmt {
		if load, ok := stmt.(*build.LoadStmt); ok {
			keepAliasComments(load, &undo)
		}
	}
	bracketCommentedTuples(f, &undo)
	separateComments(f, &undo)

	var loads []*build.Ident
	walk(f, func(e build.Expr) {
		switch e := e.(type) {
		case *build.StringExpr:
			if token, ok := safeToken(e); ok {
				old := *e
				undo = append(undo, func() { e.Token, e.Value = old.Token, old.Value })
				e.Token = token
				e.Value, _, _ = build.Unquote(token)
			}
		case *build.LoadStmt:
			for _, from := range e.From {
				if !isASCII(from.Name) {
					loads = append(loads, from)
				}
			}
		}
	})
	if len(loads) == 0 {
		return build.FormatWithoutRewriting(f)
	}

	// A load symbol is an Ident, which has no token to set. Print an ASCII
	// name that occurs nowhere else in the file, then replace it.
	plain := build.FormatWithoutRewriting(f)
	prefix := "sky_load_symbol_"
	for bytes.Contains(plain, []byte(prefix)) {
		prefix += "_"
	}
	symbols := map[*build.Ident]int{}
	for i, from := range loads {
		symbols[from] = i
	}
	var replacements []string
	walk(f, func(e build.Expr) {
		load, ok := e.(*build.LoadStmt)
		if !ok {
			return
		}
		for i, from := range load.From {
			n, ok := symbols[from]
			if !ok {
				continue
			}
			to, name := load.To[i], from.Name
			placeholder := fmt.Sprintf("%s%d_", prefix, n)
			quoted := quoteValue(name, false)
			replacements = append(replacements, `"`+placeholder+`"`, quoted)
			undo = append(undo, func() { from.Name = name })
			from.Name = placeholder
			// Upstream prints a = "a" as "a", so equal names must stay equal.
			if to != from && to.Name == name {
				undo = append(undo, func() { to.Name = name })
				to.Name = placeholder
			}
		}
	})
	out := build.FormatWithoutRewriting(f)
	return []byte(strings.NewReplacer(replacements...).Replace(string(out)))
}

// walk visits every expression, including type annotations, which
// [build.Walk] skips.
func walk(e build.Expr, visit func(build.Expr)) {
	build.Walk(e, func(x build.Expr, _ []build.Expr) {
		visit(x)
		switch x := x.(type) {
		case *build.DefStmt:
			if x.Type != nil {
				walk(x.Type, visit)
			}
		case *build.TypedIdent:
			if x.Type != nil {
				walk(x.Type, visit)
			}
		}
	})
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// safeToken returns a double-quoted token for s that upstream prints verbatim.
// It reports false when upstream prints s correctly by itself.
func safeToken(s *build.StringExpr) (string, bool) {
	if isASCII(s.Value) && !strings.Contains(s.Value, "\r") {
		return "", false
	}
	value, triple, err := build.Unquote(s.Token)
	if err != nil || value != s.Value || triple != s.TripleQuote {
		// A rewrite or a linter fix changed the value; the token is stale.
		return quoteValue(s.Value, s.TripleQuote), true
	}
	if strings.HasPrefix(s.Token, "r") {
		return "", false
	}
	body := s.Token[1 : len(s.Token)-1]
	if triple {
		body = s.Token[3 : len(s.Token)-3]
	}
	// The conditions under which upstream reuses a token.
	if (s.Token[0] == '"' || strings.Contains(s.Value, `"`)) && correctlyEscaped(body) {
		return "", false
	}
	return requote(body, triple), true
}

// correctlyEscaped is [build.IsCorrectEscaping] without its panic on a
// backslash before a rune above U+00FF.
func correctlyEscaped(body string) bool {
	for i := 0; i < len(body); i++ {
		if body[i] != '\\' {
			continue
		}
		i++
		if i < len(body) && (body[i] >= utf8.RuneSelf || !build.IsCorrectEscaping(body[i-1:i+1])) {
			return false
		}
	}
	return true
}

// quoteValue quotes a value that has no source spelling.
func quoteValue(value string, triple bool) string {
	var q quoter
	for value != "" {
		n := 1
		if r, size := utf8.DecodeRuneInString(value); r == utf8.RuneError && size == 1 {
			// A byte from an escape such as "\351" is not text on its own.
			q.keep(fmt.Sprintf(`\%03o`, value[0]))
		} else if n = q.nonASCII(value); n == 0 {
			q.value.WriteByte(value[0])
			n = 1
		}
		value = value[n:]
	}
	return q.quote(triple)
}

// requote quotes the text between the quotes of a non-raw literal, keeping the
// spelling of non-ASCII characters and line endings.
func requote(body string, triple bool) string {
	var q quoter
	for body != "" {
		n := q.nonASCII(body)
		switch {
		case n > 0:
		case strings.HasPrefix(body, "\r\n"):
			n = len("\r\n")
			q.keep("\r\n")
		case body[0] == '\r':
			n = 1
			q.keep("\r")
		case body[0] != '\\':
			n = 1
			q.ascii(body[:1])
		case strings.HasPrefix(body, "\\\r"):
			// Starlark reads CRLF and CR as a line ending, so this is a line
			// continuation. Upstream only recognizes one before LF.
			n = len("\\\r")
			if strings.HasPrefix(body[n:], "\n") {
				n++
			}
			q.keep("\\\n")
		default:
			n = escapeLen(body)
			if n == 1 {
				q.value.WriteByte('\\')
				break
			}
			decoded, _, _ := build.Unquote(`"` + body[:n] + `"`)
			switch {
			case isASCII(decoded):
				q.ascii(decoded)
			case body[1] == 'u' || body[1] == 'U':
				q.keep(body[:n])
			default:
				q.keep(fmt.Sprintf(`\%03o`, decoded[0]))
			}
		}
		body = body[n:]
	}
	return q.quote(triple)
}

// escapeLen returns the length of the escape sequence that starts body. For an
// unknown escape it is the backslash alone, which stands for itself.
func escapeLen(body string) int {
	switch c := body[1]; {
	case c == 'u':
		return 6
	case c == 'U':
		return 10
	case c == 'x':
		return 4
	case '0' <= c && c <= '7':
		n := 2
		for n < 4 && n < len(body) && '0' <= body[n] && body[n] <= '7' {
			n++
		}
		return n
	case c < utf8.RuneSelf && build.IsCorrectEscaping(body[:2]):
		return 2
	}
	return 1
}

// marker stands in a quoter's value for text with a fixed spelling. Upstream
// prints it as markerEscape.
const (
	marker       = 0xff
	markerEscape = `\377`
)

// quoter quotes a string the way upstream does, except for parts that have a
// fixed spelling.
type quoter struct {
	value bytes.Buffer
	kept  []string // spelling of each marker in value
}

func (q *quoter) keep(spelling string) {
	q.value.WriteByte(marker)
	q.kept = append(q.kept, spelling)
}

// ascii adds an ASCII character, or nothing if s is empty. A line feed after a
// kept carriage return is escaped, because together they would read as one
// line ending.
func (q *quoter) ascii(s string) {
	afterCR := bytes.HasSuffix(q.value.Bytes(), []byte{marker}) && q.kept[len(q.kept)-1] == "\r"
	if s == "\n" && afterCR {
		q.keep(`\n`)
		return
	}
	q.value.WriteString(s)
}

// nonASCII keeps the non-ASCII character that starts s and returns its length,
// or 0 if s starts with ASCII.
func (q *quoter) nonASCII(s string) int {
	if s[0] < utf8.RuneSelf {
		return 0
	}
	_, n := utf8.DecodeRuneInString(s)
	q.keep(s[:n])
	return n
}

func (q *quoter) quote(triple bool) string {
	// Without a token, upstream quotes the value.
	quoted := build.FormatString(&build.StringExpr{Value: q.value.String(), TripleQuote: triple})
	var out strings.Builder
	kept := q.kept
	for i := 0; i < len(quoted); {
		switch {
		case strings.HasPrefix(quoted[i:], markerEscape):
			out.WriteString(kept[0])
			kept = kept[1:]
			i += len(markerEscape)
		case quoted[i] == '\\':
			out.WriteString(quoted[i : i+2])
			i += 2
		default:
			out.WriteByte(quoted[i])
			i++
		}
	}
	return out.String()
}
