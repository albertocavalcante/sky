package formatter

import (
	"errors"
	"testing"

	"github.com/albertocavalcante/starlark-cst-go/parser"
	"github.com/albertocavalcante/starlark-cst-go/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func TestVerifyProgram(t *testing.T) {
	for _, tc := range []struct {
		name, src, out string
		want           bool
	}{
		{"layout", "x=[ 'a',0644 , .5 ];y=1.5E+3 # c\n", "x = [\n    \"a\",\n    0o644,\n    0.5,\n]\n\n# c\ny = 1.5e3\n", true},
		{"docstring", "def f():\n  '''a\n    b'''\n  return 1\n", "def f():\n    \"\"\"a\n      b\"\"\"\n    return 1\n", true},
		{"docstring with a joined line", "def f():\n  '''a \\\n  b'''\n", "def f():\n    \"\"\"a \\\n    b\"\"\"\n", true},
		{"string with a joined line", "x = '''a \\\n  b'''\n", "x = \"\"\"a \\\n    b\"\"\"\n", false},
		{"docstring text", "def f():\n  '''a'''\n  return 1\n", "def f():\n    \"\"\"b\"\"\"\n    return 1\n", false},
		{"string", "x = 'a  b'\n", "x = 'a b'\n", false},
		{"bytes", "x = b'a'\n", "x = 'a'\n", false},
		{"string in a body", "def f():\n  x = 'a  b'\n", "def f():\n  x = 'a b'\n", false},
		{"load moved", "a()\nload('m', 'b')\n", "load('m', 'b')\na()\n", false},
		{"loads sorted", "load('n', 'b')\nload('m', 'a')\n", "load('m', 'a')\nload('n', 'b')\n", false},
		{"arguments sorted", "f(b = c(), a = d())\n", "f(a = d(), b = c())\n", false},
		{"parentheses", "x = not not a\n", "x = not (not a)\n", true},
		{"lost call", "f()\n", "f\n", false},
		{"integer", "x = 10\n", "x = 0x10\n", false},
		{"syntax error in the result", "x = 1\n", "x = (\n", false},
		// go.starlark.net does not read 010, so only the order counts.
		{"unknown syntax", "x = 010\nload('m', 'b')\n", "x = 0o10\n\nload(\"m\", \"b\")\n", true},
		{"unknown syntax, comment", "# c\n\nx = 010\n", "x = 0o10\n\n# c\n", true},
		{"unknown syntax, load moved", "x = 010\nload('m', 'b')\n", "load(\"m\", \"b\")\n\nx = 0o10\n", false},
		{"unknown syntax, loads sorted", "load('n', 'b')\nload('m', 'b')\nx = 010\n", "load('m', 'b')\nload('n', 'b')\nx = 010\n", false},
		{"unknown syntax, statements moved", "a()\nb(010)\n", "b(010)\na()\n", false},
		{"unknown syntax, operand of not", "x = (not a) == 010\n", "x = not a == 010\n", false},
		{"no parser reads it", "x = $\n", "y = $\n", true},
		{"float", "x = 1.5\n", "x = 1.25\n", false},
		{"else and if", "if a:\n  b()\nelse:\n  if c:\n    d()\n  else:\n    if e:\n      f()\n", "if a:\n    b()\nelif c:\n    d()\nelif e:\n    f()\n", true},
		{"else if", "if a:\n  b()\nelse if c:\n  d()\n", "if a:\n    b()\nelif c:\n    d()\n", true},
		{"lost else", "if a:\n  b()\nelif c:\n  d()\n", "if a:\n    b()\nif c:\n    d()\n", false},
		{"docstring after def", "def f(a = [b]): '''a\n  b'''\n", "def f(a = [b]):\n    \"\"\"a\nb\"\"\"\n", true},
		{"string in a lambda", "x = lambda: 'a  b'\n", "x = lambda: 'a b'\n", false},
		{"string in a parameter", "def f(a = {1: 'a  b'}): pass\n", "def f(a = {1: 'a b'}):\n    pass\n", false},
		{"string after a def", "def f(): pass\nx = lambda: 'a  b'\n", "def f():\n    pass\n\nx = lambda: 'a b'\n", false},
		{"star", "f(*a)\n", "f(a)\n", false},
		{"two stars", "f(**a)\n", "f(*a)\n", false},
		{"lost two stars", "f(**a)\n", "f(a)\n", false},
		{"star in def", "def f(*, a): pass\n", "def f(a):\n    pass\n", false},
		{"lost statement", "a()\nb()\n", "a()\n", false},
	} {
		err := verifyProgram([]byte(tc.src), []byte(tc.out), "test", filekind.KindStarlark)
		if (err == nil) != tc.want || err != nil && !errors.Is(err, ErrInvalidFormattedOutput) {
			t.Errorf("%s: got %v", tc.name, err)
		}
	}
}

// Both engines check the order in plain files. In files of Bazel and Buck2, CST
// checks it where nothing sorts arguments; the default engine relies on tests.
func TestEnginesVerifyOrder(t *testing.T) {
	src, sorted := []byte("f(b = c(), a = d())\n"), []byte("f(a = d(), b = c())\n")
	for kind, refused := range map[filekind.Kind]struct{ buildtools, cst bool }{
		filekind.KindStarlark: {true, true},
		filekind.KindBzl:      {false, true},
		filekind.KindBzlBuck:  {false, true},
		filekind.KindBUCK:     {false, true},
		filekind.KindBUILD:    {false, false},
	} {
		_, err := checkedOutput(src, sorted, "test", kind, func(out []byte) ([]byte, error) { return out, nil })
		if errors.Is(err, ErrInvalidFormattedOutput) != refused.buildtools {
			t.Errorf("buildtools, %s: got %v", kind, err)
		}
		_, err = cstEngine{}.formatVerified(src, "test", kind, func(parser.Tree, []byte, filekind.Kind) ([]byte, *syntax.Tree, error) { return sorted, nil, nil })
		if errors.Is(err, ErrInvalidFormattedOutput) != refused.cst {
			t.Errorf("cst, %s: got %v", kind, err)
		}
	}
}
