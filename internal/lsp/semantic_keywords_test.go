package lsp

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
)

// tokenText returns the source text a token covers, in UTF-16 units.
func tokenText(lines []string, tok SemanticToken) string {
	if int(tok.Line) >= len(lines) {
		return "<line out of range>"
	}
	u := utf16.Encode([]rune(strings.TrimSuffix(lines[tok.Line], "\r")))
	end := int(tok.StartChar + tok.Length)
	if end > len(u) {
		return "<overrun>"
	}
	return string(utf16.Decode(u[tok.StartChar:end]))
}

// describe lists "line:col:text" for every token of the given type.
func describe(content string, typ uint32) []string {
	lines := strings.Split(content, "\n")
	var out []string
	for _, tok := range filterByType(tokenizeContent(content), typ) {
		out = append(out, fmt.Sprintf("%d:%d:%s", tok.Line, tok.StartChar, tokenText(lines, tok)))
	}
	return out
}

func TestSemanticTokens_Keywords372And417(t *testing.T) {
	tests := []struct {
		name, src string
		want      []string
	}{
		{"and or not", "x = a and b or not c\n", []string{"0:6:and", "0:12:or", "0:15:not"}},
		{"not in", "x = a not in b\n", []string{"0:6:not", "0:10:in"}},
		{"in operator", "x = a in b\n", []string{"0:6:in"}},
		{"lambda", "f = lambda x: x\n", []string{"0:4:lambda"}},
		{"conditional", "x = 1 if a else 2\n", []string{"0:6:if", "0:11:else"}},
		{"comprehension", "x = [y for y in z if y]\n", []string{"0:7:for", "0:13:in", "0:18:if"}},
		{"dict comprehension", "d = {k: v for k, v in x}\n", []string{"0:10:for", "0:19:in"}},
		{"nested comprehension", "x = [a for b in c for a in b]\n", []string{"0:7:for", "0:13:in", "0:18:for", "0:24:in"}},
		{"branch", "for x in y:\n    if x:\n        continue\n    elif y:\n        break\n    else:\n        pass\n",
			[]string{"0:0:for", "0:6:in", "1:4:if", "2:8:continue", "3:4:elif", "4:8:break", "5:4:else", "6:8:pass"}},
		{"load", "load(\":a.bzl\", \"x\")\n", []string{"0:0:load"}},
		{"not inside strings and comments", "x = \"a and b\"  # or not in\ny = '''\nlambda\n'''\n", nil},
		{"identifiers containing keywords", "android = notify + origin + info\n", nil},
		{"utf16 valid", "s = \"😀\" and a\n", []string{"0:9:and"}},
		{"crlf", "x = a and b\r\ny = not c\r\n", []string{"0:6:and", "1:4:not"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := describe(tc.src, TokenKeyword)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("keywords in %q\n got %v\nwant %v", tc.src, got, tc.want)
			}
		})
	}
}

func TestSemanticTokens_KeywordsInSyntaxError(t *testing.T) {
	src := "x = a and b or not c\nf = lambda y: y in z\nz = ((\n"
	got := describe(src, TokenKeyword)
	want := []string{"0:6:and", "0:12:or", "0:15:not", "1:4:lambda", "1:16:in"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
}

func TestSemanticTokens_DictCompSetAndAnnotated372(t *testing.T) {
	cases := []struct {
		name, src string
		typ       uint32
		want      []string
	}{
		{"dict comprehension body", "d = {k: v for k, v in x}\n", TokenVariable,
			[]string{"0:0:d", "0:5:k", "0:8:v", "0:14:k", "0:17:v", "0:22:x"}},
		{"set numbers", "s = {1, \"a\"}\n", TokenNumber, []string{"0:5:1"}},
		{"set strings", "s = {1, \"a\"}\n", TokenString, []string{"0:8:\"a\""}},
		{"annotated def params", "def f(a: int): return a\n", TokenParameter, []string{"0:6:a", "0:22:a"}},
		{"annotated type is a reference", "def f(a: int): return a\n", TokenFunction, []string{"0:4:f", "0:9:int"}},
		{"annotated default", "def f(a: int = 1): return a\n", TokenParameter, []string{"0:6:a", "0:26:a"}},
		{"annotated star", "def f(*args: int, **kw: int): return args\n", TokenParameter, []string{"0:7:args", "0:20:kw", "0:37:args"}},
		{"annotated assignment name", "x: int = 5\n", TokenVariable, []string{"0:0:x"}},
		{"annotated assignment type", "x: int = 5\n", TokenFunction, []string{"0:3:int"}},
		{"annotated assignment value", "x: int = 5\n", TokenNumber, []string{"0:9:5"}},
		// The annotation a is the global a, not the parameter of that name.
		{"annotation resolves outside the function", "def f(a: a, b: a): pass\n", TokenParameter, []string{"0:6:a", "0:12:b"}},
		{"crlf comment", "# hi\r\nx = 1  # yo\r\n", TokenComment, []string{"0:0:# hi", "1:7:# yo"}},
		{"crlf comment in brackets", "x = [\r\n    1,  # a\r\n    # b\r\n]\r\n", TokenComment, []string{"1:8:# a", "2:4:# b"}},
		{"comment after blank line in brackets", "x = [\n    1,\n\n    # hi\n    2,\n]\n", TokenComment, []string{"3:4:# hi"}},
		{"comment after blank, issue form", "X = [\n    1,\n\n    # after blank\n    2,\n    # no blank\n    3,\n]\n", TokenComment,
			[]string{"3:4:# after blank", "5:4:# no blank"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := describe(tc.src, tc.typ)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got  %v\nwant %v", got, tc.want)
			}
		})
	}
}

// Tokens must be sorted, non-overlapping and non-empty, must stay on the
// line and inside the text, and must not start inside a string or comment
// unless they are the string or comment themselves.
func TestSemanticTokens_Invariants(t *testing.T) {
	inputs := []string{
		"",
		"x = 1\n",
		"x = a and b or not c\n",
		"d = {k: v for k, v in x if k not in y}\n",
		"s = {1, 2, \"a\"}\n",
		"def f(a: int, b: str = \"x\", *c: int, **d: int):\n    return a if b else c\n",
		"f = lambda x, y = 1: x in y\n",
		"x = [\r\n    1,\r\n\r\n    # c\r\n    2,  # d\r\n]\r\n",
		"x = [\n    1,\n\n    # after blank\n    2,\n]\n",
		"load(\":a.bzl\", \"a\", b = \"c\")\n",
		"s = \"😀 and 😀\" + 'é' and \"in\"  # not 😀 in\n",
		"π = 😀 if 1 else 2\n",
		"'''\nand\nor\n'''\nx = 1 or 2\n",
		"for x in y:\n    if x:\n        pass\n    elif not x:\n        continue\n    else:\n        break\n",
		"x = (a and\n     b)\n",
		"x = a and (\n",
		"def f(:\n    pass\n",
		"x = \"unterminated and\n",
		"x = [1, 2\n# trailing\n",
		"\t\t# only comment",
		"x = 1 # c\r",
		// buildtools reads these names more widely than the keyword scan.
		"\ufeffload(\":a.bzl\", \"b\")\n",
		"😀if = 1\n",
		"e\u0301in = 1\n",
		"ine\u0301 = 1\n",
		"x = 1if y else 2\n",
		"# foo\rand bar\n",
		"x = \"a\rb and c\"\n",
		"x = \"a\\",
		"in\u0301 = 1\n",
	}
	for _, overlap := range []bool{false, true} {
		for _, src := range inputs {
			lines := strings.Split(src, "\n")
			tokens := tokenizeContentWith(src, overlap, builtins.SemanticRules{})
			var prev *SemanticToken
			for i := range tokens {
				tok := tokens[i]
				if tok.Length == 0 {
					t.Errorf("overlap=%v %q: empty token %+v", overlap, src, tok)
				}
				text := tokenText(lines, tok)
				if strings.HasPrefix(text, "<") && strings.HasSuffix(text, ">") && tok.Type != TokenString {
					t.Errorf("overlap=%v %q: token %+v outside text: %s", overlap, src, tok, text)
				}
				if tok.Type == TokenKeyword && !isKeyword(text) {
					t.Errorf("overlap=%v %q: keyword token covers %q", overlap, src, text)
				}
				if prev != nil {
					if tok.Line < prev.Line || (tok.Line == prev.Line && tok.StartChar < prev.StartChar) {
						t.Errorf("overlap=%v %q: unsorted %+v after %+v", overlap, src, tok, *prev)
					}
					if !overlap && tok.Line == prev.Line && tok.StartChar < prev.StartChar+prev.Length {
						t.Errorf("overlap=%v %q: overlap %+v with %+v", overlap, src, tok, *prev)
					}
				}
				prev = &tokens[i]
			}
			// Keyword and identifier-ish tokens never start inside a comment or string.
			for _, tok := range tokens {
				if tok.Type == TokenComment || tok.Type == TokenString || tok.Type == TokenLabel {
					continue
				}
				for _, other := range tokens {
					if (other.Type == TokenComment || other.Type == TokenString) && other.Line == tok.Line &&
						tok.StartChar > other.StartChar && tok.StartChar < other.StartChar+other.Length {
						t.Errorf("overlap=%v %q: %+v starts inside %+v", overlap, src, tok, other)
					}
				}
			}
		}
	}
}

// A bare carriage return is an ordinary character for buildtools, also inside
// comments and strings.
func TestSemanticTokens_BareCarriageReturn(t *testing.T) {
	tests := []struct {
		src  string
		want []SemanticToken
	}{
		{"x = \"a\r'''b\"\ndef f():\n    return 1\n", []SemanticToken{
			{Line: 1, StartChar: 0, Length: 3, Type: TokenKeyword},
			{Line: 2, StartChar: 4, Length: 6, Type: TokenKeyword},
		}},
		{"x = \"a\rb\" and c\n", []SemanticToken{{Line: 0, StartChar: 10, Length: 3, Type: TokenKeyword}}},
		{"x = \"a\rb and c\"\n", nil},
		{"x = a\r and b\n", []SemanticToken{{Line: 0, StartChar: 7, Length: 3, Type: TokenKeyword}}},
	}
	for _, tt := range tests {
		for _, overlap := range []bool{false, true} {
			got := filterByType(tokenizeContentWith(tt.src, overlap, builtins.SemanticRules{}), TokenKeyword)
			if !slices.Equal(got, tt.want) {
				t.Errorf("overlap=%v %q: keywords %+v, want %+v", overlap, tt.src, got, tt.want)
			}
		}
	}
}

func TestSemanticTokens_LargeFileKeywords(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 20000; i++ {
		fmt.Fprintf(&b, "x%d = [a for a in y if a and not a]  # c %d\n", i, i)
	}
	tokens := tokenizeContent(b.String())
	if n := len(filterByType(tokens, TokenKeyword)); n != 20000*5 {
		t.Errorf("keyword tokens = %d, want %d", n, 20000*5)
	}
}
