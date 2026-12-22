package formatter_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

const randomPrograms = 500

// TestBuildtoolsKeepsRandomPrograms formats random programs with comments in
// all places where Starlark allows them. None may be refused.
func TestBuildtoolsKeepsRandomPrograms(t *testing.T) {
	for seed := range uint64(randomPrograms) {
		src := randomProgram(seed)
		kind := propertyKinds[seed%uint64(len(propertyKinds))].kind
		if problem := checkRandomProgram(formatter.Buildtools, src, kind); problem != "" {
			t.Fatalf("seed %d, %s: %s\n%s", seed, kind, problem, src)
		}
	}
}

func checkRandomProgram(engine formatter.Engine, src string, kind filekind.Kind) (problem string) {
	out, err := engine.Format([]byte(src), kindPath(kind), kind)
	if err != nil {
		return err.Error()
	}
	again, err := engine.Format(out, kindPath(kind), kind)
	if err != nil || string(again) != string(out) {
		return fmt.Sprintf("unstable: %v\n%s\n=>\n%s", err, out, again)
	}
	code, words, comments := readProgram(src)
	gotCode, _, gotComments := readProgram(string(out))
	if !slices.Equal(gotCode, code) {
		return "the program changed:\n" + string(out)
	}
	if len(gotComments) != len(comments) {
		return "comments changed:\n" + string(out)
	}
	for text, want := range comments {
		got, ok := gotComments[text]
		switch {
		case !ok:
			return fmt.Sprintf("no comment %s:\n%s", text, out)
		case got.statement != want.statement:
			return fmt.Sprintf("comment %s is in another statement:\n%s", text, out)
		case want.fixed && got.index != want.index:
			return fmt.Sprintf("comment %s of a conditional moved:\n%s", text, out)
		case !want.allows(got, words):
			return fmt.Sprintf("comment %s moved from %d to %d in %q:\n%s", text, want.index, got.index, words, out)
		}
	}
	return ""
}

// allows reports whether a comment can move to another place: above something
// around it, or forward to the end of a line. That line must have its element
// or start with the brackets after it. A conditional that is kept as it is can
// make the line longer.
func (c commentPlace) allows(to commentPlace, words []string) bool {
	if to.index < c.index {
		return slices.Contains(c.above, to.index) || to.index == c.index-1 && (words[to.index] == "." || words[to.index] == ":")
	}
	if slices.Contains(words[c.index:to.index], "else") {
		return true
	}
	start := min(to.lineStart, to.index)
	if start < to.index && (words[start] == "]" || words[start] == "}") {
		return true
	}
	return !slices.ContainsFunc(words[min(c.last, start):start], func(word string) bool {
		return word != "]" && word != "}" && word != ":"
	})
}

// commentPlace says where a comment is. The positions are indexes of words.
type commentPlace struct {
	statement int
	index     int
	lineStart int // the first word on its line
	ownLine   bool
	fixed     bool  // in a multiline conditional
	above     []int // the starts of the elements and the statement around it
	last      int   // the end of the element or statement around it
	depth     int   // the number of brackets around it
	open      bool  // last is not known yet
}

// element is the current part of a pair of brackets, between commas.
type element struct {
	start    int
	previous int   // the start of the element before it
	clauses  []int // the starts of for and if
	operand  int   // the start of what follows the last "=", ":" or for
	line     int   // the line of operand, or -1
	isElse   bool
	isDef    bool // a parameter
}

type programReader struct {
	code     []string // the words and the changes of the indentation
	words    []string // the tokens except commas and parentheses
	comments []commentPlace
	texts    []string
	stack    []element
	lastLine int
	// inHeader has the start of the last element in the last brackets of the
	// current def, if, elif or for.
	inHeader []int
	// conditionalEnd is the end of a multiline conditional if only a comma
	// follows it, or -1. The first comment there belongs to the conditional.
	conditionalEnd int
}

// readProgram returns the tokens of src without commas and parentheses, which
// formatting changes, and the places of the comments. words is code without
// indentation. An elif is read as an if in an else, and both count as one
// statement.
func readProgram(src string) (code, words []string, places map[string]commentPlace) {
	r := &programReader{conditionalEnd: -1}
	tokens, _ := lexer.Lex([]byte(src))
	end, statement, statementStart, line, lineStart := 0, 0, 0, 0, 0
	isDef, isHeader := false, false
	ifStart := 0      // the if in an else, or the start of the statement
	elifs := []int{0} // by indentation, those that are open
	closeElifs := func() {
		last := &elifs[len(elifs)-1]
		for ; *last > 0; *last-- {
			r.code = append(r.code, fmt.Sprint(syntax.KindDedent))
		}
	}
	startOfLine, inHeader, endOfHeader, inSuite := true, false, false, false
	for _, token := range tokens {
		if token.Text == "" && token.Kind != syntax.KindEOF {
			switch token.Kind {
			case syntax.KindNewline:
				startOfLine, endOfHeader = true, false
				if inSuite {
					r.code, inSuite = append(r.code, fmt.Sprint(syntax.KindDedent)), false
				}
			case syntax.KindIndent:
				elifs = append(elifs, 0)
			case syntax.KindDedent:
				closeElifs()
				elifs = elifs[:len(elifs)-1]
			}
			if token.Kind != syntax.KindNewline {
				r.code = append(r.code, fmt.Sprint(token.Kind)) // indentation
			}
			continue
		}
		if token.Span.Start < end {
			continue
		}
		gap := src[end:token.Span.Start]
		next := statement
		isElif := token.Text == "if" && len(r.code) > 3 && slices.Equal(r.code[len(r.code)-3:], []string{"else", ":", fmt.Sprint(syntax.KindIndent)})
		if end == 0 || len(r.stack) == 0 && strings.Contains(gap, "\n") && !isElif {
			next++
		}
		codeLine := lineStart
		lines := strings.Split(gap, "\n")
		for i, text := range lines {
			if i > 0 {
				line++
				if !strings.HasSuffix(lines[i-1], "\\") {
					lineStart = len(r.words)
				}
			}
			if _, comment, ok := strings.Cut(text, "#"); ok {
				c := commentPlace{statement: next, index: len(r.words), ownLine: i > 0, lineStart: lineStart, depth: len(r.stack), open: true, above: []int{statementStart, ifStart}}
				if isHeader && len(r.stack) == 0 {
					c.above = append(c.above, r.inHeader...)
				}
				if i > 0 && end > 0 && strings.Contains("([{", src[end-1:end]) {
					c.lineStart = codeLine // upstream moves a comment after a bracket to the next line
				}
				if i == 0 && end > 0 { // after code
					c.statement = statement
				}
				if r.conditionalEnd == len(r.words) {
					c.fixed, r.conditionalEnd = i == 0, -1
				}
				for _, e := range r.stack {
					c.above = append(append(c.above, e.start, e.previous), e.clauses...)
				}
				r.comments, r.texts = append(r.comments, c), append(r.texts, strings.TrimSpace(comment))
			}
		}
		if next != statement {
			r.endElement()
			statementStart, isDef, r.inHeader = len(r.words), token.Text == "def", nil
			isHeader = slices.Contains([]string{"def", "if", "elif", "for"}, token.Text)
		}
		statement, end = next, token.Span.End
		if token.Text == ";" { // formatting puts what follows on its own line
			statement++
			r.endElement()
			statementStart = len(r.words)
			continue
		}
		if startOfLine {
			inHeader = slices.Contains([]string{"if", "elif", "else", "for", "def"}, token.Text)
		} else if endOfHeader { // a suite on the line of its header
			r.code = append(r.code, fmt.Sprint(syntax.KindIndent))
			inSuite, isHeader = true, false
			statement++
			r.endElement()
			statementStart = len(r.words)
		}
		endOfHeader = inHeader && len(r.stack) == 0 && token.Text == ":"
		inHeader = inHeader && !endOfHeader
		isHeader = isHeader || isElif
		if startOfLine && token.Text == "elif" {
			r.read("else", line, isDef)
			r.read(":", line, isDef)
			r.code = append(r.code, fmt.Sprint(syntax.KindIndent))
			token.Text = "if"
			elifs[len(elifs)-1]++
		} else if startOfLine && token.Text != "else" {
			closeElifs()
		}
		startOfLine = false
		if token.Text == "if" && len(r.stack) == 0 && len(r.words) > statementStart && r.words[len(r.words)-1] == ":" {
			ifStart = len(r.words)
		} else if len(r.words) == statementStart {
			ifStart = statementStart
		}
		r.read(plainText(token), line, isDef)
		r.lastLine = line
	}
	r.stack = nil
	r.endElement()
	places = map[string]commentPlace{}
	for i, c := range r.comments {
		places[r.texts[i]] = c
	}
	return r.code, r.words, places
}

func (r *programReader) read(text string, line int, isDef bool) {
	switch text {
	case ")", "]", "}":
		r.endOperand(text, line)
		r.endElement()
		if len(r.stack) > 0 {
			if e := r.stack[len(r.stack)-1]; len(r.stack) == 1 {
				r.inHeader = []int{e.start, e.previous}
			}
			r.stack = r.stack[:len(r.stack)-1]
		}
	case ",", "=", ":", "for":
		r.endOperand(text, line)
		if text == "," {
			r.endElement()
		}
	}
	if text != "," {
		r.conditionalEnd = -1
	}
	if len(r.stack) > 0 {
		e, here := &r.stack[len(r.stack)-1], len(r.words)
		switch text {
		case ",":
			*e = element{start: here, previous: e.start, operand: here, line: -1, isDef: e.isDef}
		case "=", ":", "for":
			e.operand, e.line = here+1, -1
			if text == "for" {
				e.clauses = append(e.clauses, here)
			}
		case "if":
			e.clauses = append(e.clauses, here)
		case "else":
			e.isElse = true
		default:
			if e.line < 0 {
				e.line = line
			}
		}
	}
	if text != "," && text != "(" && text != ")" {
		r.code, r.words = append(r.code, text), append(r.words, text)
	}
	if text == "(" || text == "[" || text == "{" {
		here := len(r.words)
		r.stack = append(r.stack, element{start: here, previous: here, operand: here, line: -1, isDef: isDef && len(r.stack) == 0})
	}
}

// endOperand marks the comments of a conditional that ends here.
func (r *programReader) endOperand(delimiter string, line int) {
	if len(r.stack) == 0 {
		return
	}
	e, here := &r.stack[len(r.stack)-1], len(r.words)
	if e.isElse {
		closing := strings.Contains(")]}", delimiter)
		atEnd := e.line != r.lastLine && !(closing && e.isDef) // upstream moves it to the end of the def
		if atEnd && !closing && !e.isDef && line == r.lastLine {
			r.conditionalEnd = here
		}
		for i := range r.comments {
			c := &r.comments[i]
			if e.operand < c.index && c.index < here {
				c.fixed = true
			} else if c.index == here && atEnd {
				// Only the first. A line before a comma belongs to what follows.
				c.fixed, atEnd, r.conditionalEnd = !c.ownLine || delimiter != ",", false, -1
			}
		}
	}
	e.isElse = false
}

func (r *programReader) endElement() {
	for i := range r.comments {
		if c := &r.comments[i]; c.open && c.depth >= len(r.stack) {
			c.last, c.open = len(r.words), false
		}
	}
}

// plainText returns the text of token. A string has one spelling, and without the
// indentation of its lines, because that of a docstring changes.
func plainText(token lexer.Token) string {
	if token.Kind != syntax.KindString {
		return token.Text
	}
	value, _, err := build.Unquote(strings.ReplaceAll(token.Text, "\r\n", "\n"))
	if err != nil {
		return token.Text
	}
	lines := strings.Split(value, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSpace(line)
	}
	return strconv.Quote(strings.Join(lines, "\n"))
}

type randomSource struct {
	*rand.Rand
	strings.Builder
	density  int // one in density gaps gets a comment
	comments int
	// arguments is a call with named arguments.
	arguments string
	// plain means that loads run where they stand and nothing is sorted.
	plain bool
	// escapes adds string escapes that only Buck2 accepts.
	escapes bool
}

func randomProgram(seed uint64) string {
	r := &randomSource{Rand: rand.New(rand.NewPCG(seed, 1))}
	r.arguments = "f ( x = % , a = % , name = % )"
	switch propertyKinds[seed%uint64(len(propertyKinds))].kind {
	case filekind.KindBUILD, filekind.KindWORKSPACE, filekind.KindMODULE:
		r.arguments = "f ( name = % , a = % , x = % )" // others are sorted
	case filekind.KindBUCK, filekind.KindBzlBuck:
		r.escapes = true
	case filekind.KindStarlark:
		r.plain = true
	}
	r.density = []int{1, 2, 5, 12}[r.IntN(4)]
	if r.IntN(2) == 0 {
		r.WriteString("load( ")
		r.tokens(0, `":a.bzl" , "b" , c = "d"`)
		r.WriteString(")\n")
	}
	r.block("", 2)
	if r.IntN(4) == 0 {
		return strings.ReplaceAll(r.String(), "\n", "\r\n")
	}
	return r.String()
}

// comment writes a comment that is unique in the program.
func (r *randomSource) comment() {
	r.comments++
	_, _ = fmt.Fprintf(r, "# c%d\n", r.comments)
}

// gap writes the space between two tokens inside brackets.
func (r *randomSource) gap() {
	r.WriteString(" ")
	if r.IntN(r.density) == 0 {
		r.comment()
	}
	if r.IntN(r.density) == 0 {
		r.WriteString([]string{"\n", "\n\n"}[r.IntN(2)] + "  ")
		if r.IntN(2) == 0 {
			r.comment()
		}
	}
}

// tokens writes tokens with a gap after each. A "$" is an expression. For a
// "%" it can have no parentheses, because it is between other delimiters.
func (r *randomSource) tokens(depth int, text string) {
	for token := range strings.FieldsSeq(text) {
		if token == "$" {
			r.expr(depth - 1)
		} else if token == "%" {
			r.operand(depth - 1)
		} else {
			r.WriteString(token)
		}
		r.gap()
	}
}

// expr writes an expression that can have line breaks inside.
func (r *randomSource) expr(depth int) {
	if depth <= 0 {
		r.operand(depth)
		return
	}
	r.WriteString("( ")
	r.operand(depth)
	r.gap()
	r.WriteString(")")
}

func (r *randomSource) operand(depth int) {
	atoms := []string{"a", "b", "1", `"s"`, "None", "'''x\n  y\\\n\tz'''"}
	if r.escapes {
		atoms = append(atoms, `'\d\x85\377'`)
	}
	if depth <= 0 {
		r.WriteString(atoms[r.IntN(len(atoms))])
		return
	}
	forms := []string{
		"[ % , % ]", "[ % , ]", "[ ]", "{ % : % , % : % }", "( % , % )", "( % )",
		"f ( % , x = % )", "f ( x = % , y = % , )", "f ( )", "f ( * $ , ** $ )",
		"[ % for x in a if $ ]", "a [ % ]", "a [ $ : % ]", "a . b", "$ + b", "$ == b",
		"not $", "not not $", "- a", "lambda x : %", "$ if $ else %", "$ if $ else c [ % ]",
		"{ % : % for x in a }", "a if b else c", "( 1 ) . b", r.arguments,
		"[ % for x in a for y in b ]", "f ( % ) [ : % ]",
		"$ if not $ else %", "not $ if $ else not $", "( $ if $ else c , not $ )",
	}
	form := strings.Fields(forms[r.IntN(len(forms))])
	r.tokens(depth, strings.Join(form[:len(form)-1], " "))
	if last := form[len(form)-1]; last == "%" {
		r.operand(depth - 1)
	} else if last == "$" {
		r.expr(depth - 1)
	} else {
		r.WriteString(last)
	}
}

func (r *randomSource) block(indent string, depth int) {
	for range 1 + r.IntN(3) {
		r.WriteString(indent)
		if r.IntN(r.density) == 0 {
			r.comment()
			r.WriteString(indent)
		}
		end := func(text string) {
			r.WriteString(text)
			if r.IntN(r.density) == 0 {
				r.WriteString("  ")
				r.comment()
			} else {
				r.WriteString("\n")
			}
		}
		if r.plain && indent == "" && r.IntN(3) == 0 {
			r.WriteString([]string{"load(", "f("}[r.IntN(2)])
			r.tokens(1, []string{`":b.bzl" , "z" , "y"`, `":a.bzl" , "x" , y = "x"`}[r.IntN(2)])
			end(")")
			continue
		}
		if r.IntN(8) == 0 { // a suite on the line of its header
			r.WriteString([]string{"if a: ", "for x in a: ", "def f(): "}[r.IntN(3)])
			end([]string{"pass", "'%s  s' % a", "x = 1; g()", "'''x\n\ty'''", "'a  b'; pass"}[r.IntN(5)])
			continue
		}
		form := r.IntN(7)
		if depth == 0 {
			form %= 4
		}
		switch form {
		case 0:
			r.WriteString("x = ")
			r.expr(3)
			if r.IntN(4) == 0 {
				r.WriteString(", ")
				r.expr(2)
			}
			end("")
		case 1:
			r.WriteString("g(")
			r.tokens(3, []string{"% , name = %", "%", ""}[r.IntN(3)])
			end(")")
		case 2:
			end("pass")
		case 3:
			r.WriteString("x += a[")
			r.tokens(3, "%")
			end("]")
		case 4:
			r.WriteString("def f(")
			r.tokens(2, []string{"", "p", "p ,", "p , q = %", "p = % , q = %", "p = { % : % }", "p , * args", "** kwargs"}[r.IntN(8)])
			end("):")
			if r.IntN(3) == 0 {
				r.WriteString(indent + "    \"\"\"Doc.\"\"\"\n")
			}
			r.block(indent+"    ", depth-1)
		case 5:
			r.WriteString("for x in ")
			r.expr(2)
			end(":")
			r.block(indent+"    ", depth-1)
		case 6:
			for _, keyword := range []string{"if ", "elif "}[:1+r.IntN(2)] {
				if keyword == "elif " {
					r.WriteString(indent)
				}
				r.WriteString(keyword)
				r.expr(2)
				end(":")
				r.block(indent+"    ", depth-1)
			}
			if r.IntN(2) == 0 {
				r.WriteString(indent)
				end("else:")
				if r.IntN(2) == 0 { // prints as elif
					r.WriteString(indent + "    if ")
					r.expr(1)
					end(":")
					r.block(indent+"        ", depth-1)
				} else {
					r.WriteString(indent + "    pass\n")
					r.block(indent+"    ", depth-1)
				}
			}
		}
	}
}
