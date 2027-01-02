package lexical

import (
	"slices"
	"testing"

	"github.com/albertocavalcante/starlark-cst-go/syntax"
)

func TestScan(t *testing.T) {
	for _, tc := range []struct {
		name, src         string
		comments, strings []string
	}{
		{name: "empty"},
		{"comment at the end", "x = 1 # a", []string{"# a"}, nil},
		{"comments before a token", "# a\n\n  # b\nx = 1\n", []string{"# a", "# b"}, nil},
		{"no line break in a comment", "# a\r\n# b\n", []string{"# a", "# b"}, nil},
		{"hash in a string", `x = "#a" # b`, []string{"# b"}, []string{`"#a"`}},
		{"hash in a long string", "x = '''\n# a\n'''# b", []string{"# b"}, []string{"'''\n# a\n'''"}},
		{"hash in a continued string", "x = 'a\\\n# b' # c", []string{"# c"}, []string{"'a\\\n# b'"}},
		{"quote in a comment", "# it's\nx = 'a'", []string{"# it's"}, []string{"'a'"}},
		{"lone carriage returns", "x = 'a\r# b' # c\r# d\ny = 'e'\r", []string{"# c\r# d"}, []string{"'a\r# b'", "'e'"}},
		{"prefixes", `r"a" b"b" rb"c"`, nil, []string{`r"a"`, `b"b"`, `rb"c"`}},
		{"same quotes in an f-string", `f"{"#"}" # a`, []string{"# a"}, []string{`f"{"#"}"`}},
		{"unclosed string", "x = 'a\ny = 1 # b\n", []string{"# b"}, []string{"'a"}},
		{"byte-order mark", "\xef\xbb\xbf# a\nx = 'b'", []string{"# a"}, []string{"'b'"}},
		{"not ASCII", "x = 'é' # ü", []string{"# ü"}, []string{"'é'"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			texts := func(spans []syntax.Span) []string {
				var out []string
				for _, span := range spans {
					out = append(out, tc.src[span.Start:span.End])
				}
				return out
			}
			comments, literals := Scan([]byte(tc.src))
			if got := texts(comments); !slices.Equal(got, tc.comments) {
				t.Errorf("comments = %q, want %q", got, tc.comments)
			}
			if got := texts(literals); !slices.Equal(got, tc.strings) {
				t.Errorf("strings = %q, want %q", got, tc.strings)
			}
		})
	}
}
