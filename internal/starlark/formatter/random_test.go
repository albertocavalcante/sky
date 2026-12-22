package formatter_test

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
	"github.com/bazelbuild/buildtools/build"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

const randomPrograms = 500

// TestBuildtoolsKeepsRandomPrograms formats random programs with comments in
// all places where Starlark allows them.
func TestBuildtoolsKeepsRandomPrograms(t *testing.T) {
	for seed := range uint64(randomPrograms) {
		src := randomProgram(seed)
		kind := propertyKinds[seed%uint64(len(propertyKinds))].kind
		if problem := checkRandomProgram(src, kind); problem != "" {
			t.Fatalf("seed %d, %s: %s\n%s", seed, kind, problem, src)
		}
	}
}

func checkRandomProgram(src string, kind filekind.Kind) (problem string) {
	out, err := formatter.Buildtools.Format([]byte(src), kindPath(kind), kind)
	if err != nil {
		if strings.Contains(err.Error(), "conditional") {
			return ""
		}
		return err.Error()
	}
	again, err := formatter.Buildtools.Format(out, kindPath(kind), kind)
	if err != nil || string(again) != string(out) {
		return fmt.Sprintf("unstable: %v\n%s\n=>\n%s", err, out, again)
	}
	code, comments := readProgram(src)
	gotCode, gotComments := readProgram(string(out))
	if !slices.Equal(gotCode, code) {
		return "the program changed:\n" + string(out)
	}
	if !maps.Equal(gotComments, comments) {
		return fmt.Sprintf("comments changed, %v, %v:\n%s", comments, gotComments, out)
	}
	return ""
}

// readProgram returns the tokens of src without commas and parentheses, which
// formatting changes, and the number of the statement of each comment. An elif is
// read as an if in an else, and both count as one statement.
func readProgram(src string) (code []string, comments map[string]int) {
	tokens, _ := lexer.Lex([]byte(src))
	comments = map[string]int{}
	end, depth, statement := 0, 0, 0
	elifs := []int{0} // by indentation, those that are open
	closeElifs := func() {
		last := &elifs[len(elifs)-1]
		for ; *last > 0; *last-- {
			code = append(code, fmt.Sprint(syntax.KindDedent))
		}
	}
	lineStart, inHeader, endOfHeader, inSuite := true, false, false, false
	for _, token := range tokens {
		if token.Text == "" && token.Kind != syntax.KindEOF {
			switch token.Kind {
			case syntax.KindNewline:
				lineStart, endOfHeader = true, false
				if inSuite {
					code, inSuite = append(code, fmt.Sprint(syntax.KindDedent)), false
				}
			case syntax.KindIndent:
				elifs = append(elifs, 0)
			case syntax.KindDedent:
				closeElifs()
				elifs = elifs[:len(elifs)-1]
			}
			if token.Kind != syntax.KindNewline {
				code = append(code, fmt.Sprint(token.Kind)) // indentation
			}
			continue
		}
		if token.Span.Start < end {
			continue
		}
		gap := src[end:token.Span.Start]
		next := statement
		isElif := token.Text == "if" && len(code) > 3 && slices.Equal(code[len(code)-3:], []string{"else", ":", fmt.Sprint(syntax.KindIndent)})
		if end == 0 || depth == 0 && strings.Contains(gap, "\n") && !isElif {
			next++
		}
		for i, line := range strings.Split(gap, "\n") {
			if _, comment, ok := strings.Cut(line, "#"); ok {
				comment = strings.TrimSpace(comment)
				comments[comment] = next
				if i == 0 && end > 0 { // after code
					comments[comment] = statement
				}
			}
		}
		statement, end = next, token.Span.End
		if token.Text == ";" { // formatting puts what follows on its own line
			statement++
			continue
		}
		if lineStart {
			inHeader = slices.Contains([]string{"if", "elif", "else", "for", "def"}, token.Text)
		} else if endOfHeader { // a suite on the line of its header
			code = append(code, fmt.Sprint(syntax.KindIndent))
			inSuite = true
			statement++
		}
		endOfHeader = inHeader && depth == 0 && token.Text == ":"
		inHeader = inHeader && !endOfHeader
		if lineStart && token.Text == "elif" {
			code = append(code, "else", ":", fmt.Sprint(syntax.KindIndent))
			token.Text = "if"
			elifs[len(elifs)-1]++
		} else if lineStart && token.Text != "else" {
			closeElifs()
		}
		lineStart = false
		switch token.Text {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			depth--
		}
		if token.Text != "," && token.Text != "(" && token.Text != ")" {
			code = append(code, plainText(token))
		}
	}
	return code, comments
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
	return strings.Join(lines, "\n")
}

type randomSource struct {
	*rand.Rand
	strings.Builder
	density  int // one in density gaps gets a comment
	comments int
	// plain means that loads run where they stand and nothing is sorted.
	plain bool
}

func randomProgram(seed uint64) string {
	r := &randomSource{Rand: rand.New(rand.NewPCG(seed, 1))}
	r.plain = propertyKinds[seed%uint64(len(propertyKinds))].kind == filekind.KindStarlark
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

// tokens writes tokens with a gap after each. A "$" is an expression.
func (r *randomSource) tokens(depth int, text string) {
	for token := range strings.FieldsSeq(text) {
		if token == "$" {
			r.expr(depth - 1)
		} else {
			r.WriteString(token)
		}
		r.gap()
	}
}

// expr writes an expression that can have line breaks inside.
func (r *randomSource) expr(depth int) {
	atoms := []string{"a", "b", "1", `"s"`, "None", "'''x\n  y\\\n\tz'''"}
	if depth <= 0 {
		r.WriteString(atoms[r.IntN(len(atoms))])
		return
	}
	forms := []string{
		"[ $ , $ ]", "[ $ , ]", "[ ]", "{ $ : $ , $ : $ }", "( $ , $ )", "( $ )",
		"f ( $ , x = $ )", "f ( x = $ , y = $ , )", "f ( )", "f ( * $ , ** $ )",
		"[ $ for x in a if $ ]", "a [ $ ]", "a [ $ : $ ]", "a . b", "$ + b", "$ == b",
		"not $", "not not $", "- a", "lambda x : $", "( $ if $ else ( $ ) )",
	}
	r.WriteString("( ")
	r.tokens(depth, forms[r.IntN(len(forms))])
	r.WriteString(")")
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
			end("")
		case 1:
			r.WriteString("g(")
			r.tokens(3, []string{"$ , name = $", "$", ""}[r.IntN(3)])
			end(")")
		case 2:
			end("pass")
		case 3:
			r.WriteString("x += a[")
			r.tokens(2, "$")
			end("]")
		case 4:
			r.WriteString("def f(")
			r.tokens(2, []string{"", "p", "p ,", "p , q = $", "p , * args", "** kwargs"}[r.IntN(6)])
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
