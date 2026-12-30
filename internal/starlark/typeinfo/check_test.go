package typeinfo

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/annotation"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/checker"
)

func TestCheck(t *testing.T) {
	for _, tt := range []struct{ name, src, at, want string }{
		{"operator", `x = 1 + "a"`, `1 + "a"`, `operator "+" not supported for types "Literal[1]" and "Literal["a"]"`},
		{"unary operator", `x = -"a"`, `-"a"`, `operator "-" is not supported for type "Literal["a"]"`},
		{"member", `x = "a".pour()`, `"a".pour`, `cannot access field "pour" for type "Literal["a"]"`},
		{"member of a list", "def f():\n  tea = [1]\n  tea.pour()", "tea.pour", `cannot access field "pour" for type "list[int]"`},
		{"index", `x = [1]["a"]`, `[1]["a"]`, `cannot index "list[int]" with type "Literal["a"]"`},
		{"index of a tuple", `x = (1, 2)[5]`, `(1, 2)[5]`, `index 5 is out of range for type tuple[Literal[1], Literal[2]]`},
		{"no index", `x = 1[0]`, `1[0]`, `type "Literal[1]" is not indexable`},
		{"call", `x = [1]()`, `[1]()`, `type "list[int]" is not callable`},
		{"loop", "def f():\n  for x in 1:\n    pass", `1`, `type "Literal[1]" is not iterable`},
		{"unpacking", `a, b = (1, 2, 3)`, `(1, 2, 3)`, `tuple size mismatch, 2 on left-hand side and 3 on right-hand side`},
		{"annotation", `x: int = None`, `None`, `expression of type "None" cannot be assigned to variable of type "int"`},

		{"string None", `x = "None" + 1`, `"None" + 1`, `operator "+" not supported for types "Literal["None"]" and "Literal[1]"`},

		{name: "default of get", src: "tools = {'os': 'linux'}\ndeps = tools.get('deps', []) + ['a']"},
		{name: "default of pop", src: "x = {'a': 1}.pop('b', 'x').upper()"},
		{name: "default of setdefault", src: "x = {'a': 1}.setdefault('b', 'x').upper()"},
		{name: "characters", src: "x = 'a'.elems().index('a')"},
		{name: "type of a Buck2 type", src: "x = str.type"},
		{name: "annotation of a host", src: "x: dict[str, typing.Any] = {'a': 'b'}\nx['c'] = []\nx['c'].append(1)"},
		{name: "right operator", src: `x = "a" + "b" * 2`},
		{name: "value of a caller", src: "def f(tea):\n  return tea.pour() + 1"},
		{name: "loaded", src: "load('a', 'tea')\nx = tea[1].pour"},
		{name: "one type of two fits", src: "def f(c):\n  tea = 1\n  if c:\n    tea = 'a'\n  return tea.upper()"},
		{name: "None behind a condition", src: "tea = None\nx = tea.pour() if tea else 1"},
		{name: "broken condition on None", src: "tea = None\ndef f():\n  return tea[0] + tea if tea else -tea"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := open(t, tt.src, builtins.Environment{}).Check(t.Context(), "a.star", []byte(tt.src))
			if err != nil {
				t.Fatal(err)
			}
			if tt.want == "" {
				if len(got) != 0 {
					t.Errorf("problems: %v, want none", got)
				}
				return
			}
			if len(got) != 1 || got[0].Message != tt.want || textOf(tt.src, got[0]) != tt.at {
				t.Errorf("problems: %v, want %q at %q", got, tt.want, tt.at)
			}
		})
	}
}

// textOf returns the text of a problem that is on one line.
func textOf(src string, d checker.Diagnostic) string {
	line := []rune(strings.Split(src, "\n")[d.Pos.Line-1])
	return string(line[d.Pos.Col-1 : d.End.Col-1])
}

// Columns count characters, and a byte order mark as one, like those of the checker.
func TestCheckPosition(t *testing.T) {
	src := "\ufeffx = ['é😀', 1 + 'a']"
	got, err := open(t, strings.TrimPrefix(src, "\ufeff"), builtins.Environment{}).Check(t.Context(), "a.star", []byte(src))
	if err != nil || len(got) != 1 || textOf(src, got[0]) != "1 + 'a'" {
		t.Errorf("problems: %v, %v", got, err)
	}
}

func TestAddCheck(t *testing.T) {
	src := "a = 1\nb = 1 + 'a'\nc = 1\n"
	at := func(line int32, code string) checker.Diagnostic {
		return checker.Diagnostic{Pos: syntax.MakePosition(nil, line, 1), Code: code}
	}
	for _, tt := range []struct {
		found []checker.Diagnostic
		want  []string
	}{
		{nil, []string{"type-error"}},
		{[]checker.Diagnostic{at(1, "unused"), at(3, "undefined")}, []string{"unused", "type-error", "undefined"}},
		{[]checker.Diagnostic{at(3, "parse-error")}, []string{"parse-error"}},
	} {
		all, err := open(t, src, builtins.Environment{}).AddCheck(t.Context(), "a.star", []byte(src), tt.found)
		var got []string
		for _, d := range all {
			got = append(got, d.Code)
		}
		if err != nil || !slices.Equal(got, tt.want) {
			t.Errorf("codes: %v, %v, want %v", got, err, tt.want)
		}
	}
}

func TestCheckCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := open(t, "x = 1 + 'a'", builtins.Environment{}).Check(ctx, "a.star", nil); err == nil {
		t.Error("no error after the context ended")
	}
}

func TestSourceLocatorMatchesAnnotationPositionAt(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{"empty", ""},
		{"single line ascii", "x = 1 + 'a'"},
		{"lf", "a = 1\nb = 2\nc = 3\n"},
		{"crlf", "a = 1\r\nb = 2\r\nc = 3\r\n"},
		{"standalone cr", "a = 1\rb = 2\rc = 3\r"},
		{"mixed line endings", "a\nb\r\nc\rd\r\n\n\r"},
		{"bom and utf8 emoji", "\ufeffx = ['é😀', 1 + 'a']\r\ny = '日本語'\rz = 2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.src)
			loc := newSourceLocator("a.star", src)
			// Check both forward and reverse offsets to verify random-access lookup.
			for off := 0; off <= len(src); off++ {
				want := annotation.PositionAt("a.star", src, off)
				got := loc.at(off)
				if got.Line != want.Line || got.Col != want.Col || got.Filename() != want.Filename() {
					t.Fatalf("forward off=%d: got %v, want %v", off, got, want)
				}
			}
			for off := len(src); off >= 0; off-- {
				want := annotation.PositionAt("a.star", src, off)
				got := loc.at(off)
				if got.Line != want.Line || got.Col != want.Col || got.Filename() != want.Filename() {
					t.Fatalf("reverse off=%d: got %v, want %v", off, got, want)
				}
			}
		})
	}
}

func BenchmarkCheckManyDiagnostics(b *testing.B) {
	const count = 600
	var sb strings.Builder
	// Pad lines before and between errors so byte offsets span a realistic file.
	for i := range count {
		fmt.Fprintf(&sb, "# filler comment line %04d for realistic file size and line offsets\n", i)
		fmt.Fprintf(&sb, "x_%d = 1 + \"a\"\n", i)
	}
	src := []byte(sb.String())
	f := Parse(src, builtins.Environment{})
	if f == nil {
		b.Fatal("Parse returned nil")
	}
	ctx := b.Context()
	got, err := f.Check(ctx, "many.star", src)
	if err != nil {
		b.Fatal(err)
	}
	if len(got) < 500 {
		b.Fatalf("got %d diagnostics, want >= 500", len(got))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		diags, err := f.Check(ctx, "many.star", src)
		if err != nil || len(diags) != len(got) {
			b.Fatalf("Check = %d, %v", len(diags), err)
		}
	}
}
