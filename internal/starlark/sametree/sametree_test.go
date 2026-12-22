package sametree_test

import (
	"slices"
	"testing"

	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/sametree"
)

func parse(t *testing.T, src string) *syntax.File {
	t.Helper()
	f, err := (&syntax.FileOptions{}).Parse("x.star", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestDump(t *testing.T) {
	for _, tc := range []struct {
		before, after string
		same          bool
	}{
		{"x = ((1) + 0x10)  # c", "\n\nx = 1 + 16", true},
		{"x = 'a'", "x = \"\\x61\"", true},
		{"x = '''a\r\nb'''\r\n", "x = 'a\\nb'\n", true},
		{"x = '''a \\\r\n b'''\r\n", "x = 'a  b'\n", true},
		{"x = .5E+3", "x = 500.0", true},
		{"if a: b(); c()\nelse:\n  if d: e()\n", "if a:\n  b()\n  c()\nelif d:\n  e()\n", true},
		{"def f(): 'a'; return 1", "def f():\n  'a'\n  return 1", true},
		{"d[1, 2]", "d[2, 1]", false},
		{"x = 1 - 2", "x = 1 + 2", false},
		{"x = (a + b) * c", "x = a + b * c", false},
		{"x = not (not a in b)", "x = (not not a) in b", false},
		{"x = 1", "x = 1.0", false},
		{"x = 100000000000000000000", "x = 100000000000000000001", false},
		{"x = 'a'", "x = b'a'", false},
		{"x = 'a  b'", "x = 'a b'", false},
		{"x = (1,)", "x = 1", false},
		{"x = [i for i in a if b if c]", "x = [i for i in a if c if b]", false},
		{"x = lambda a: a", "x = lambda b: a", false},
		{"f(a = 1)", "f(b = 1)", false},
		{"f(b = g(), a = h())", "f(a = h(), b = g())", false},
		{"f(*a)", "f(**a)", false},
		{"f(*a)", "f(a)", false},
		{"def f(*, a): pass", "def f(a): pass", false},
		{"x = {1: 0, 2: 0}", "x = {2: 0, 1: 0}", false},
		{"x = 1", "x = 1\npass", false},
		{"x = 1", "", false},
		{"if a:\n  b()\n  c()", "if a:\n  b()\nc()", false},
		{"load('a', 'b')", "load('a', 'c')", false},
		{"load('a', 'b')\nx = 1", "x = 1\nload('a', 'b')", false},
		{"load('a', 'b')\nload('a', 'c')", "load('a', 'b', 'c')", false},
	} {
		before, after := sametree.Dump(parse(t, tc.before).Stmts), sametree.Dump(parse(t, tc.after).Stmts)
		if (before == after) != tc.same {
			t.Errorf("%q and %q: want same %v\n%s\n%s", tc.before, tc.after, tc.same, before, after)
		}
	}
}

func TestDocstrings(t *testing.T) {
	const src = "'file'\nx = 'no'\ndef f():\n  'f'\n  'no'\n  def g(): 'g'\ndef h():\n  ('no')\ndef i():\n  b'no'\n"
	var got []string
	for _, doc := range sametree.Docstrings(parse(t, src)) {
		got = append(got, doc.Value.(string))
	}
	if want := []string{"file", "f", "g"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := sametree.Docstrings(parse(t, "")); got != nil {
		t.Errorf("empty file: got %v", got)
	}
}
