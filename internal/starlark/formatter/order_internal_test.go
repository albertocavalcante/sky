package formatter

import (
	"errors"
	"testing"

	"github.com/albertocavalcante/starlark-cst-go/parser"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func TestVerifyOrder(t *testing.T) {
	for _, tc := range []struct {
		name, src, out string
		want           bool
	}{
		{"layout", "x=[ 'a',0644 , .5 ];y=1.5E+3 # c\n", "x = [\n    \"a\",\n    0o644,\n    0.5,\n]\n\n# c\ny = 1.5e3\n", true},
		{"docstring", "def f():\n  '''a\n    b'''\n  return 1\n", "def f():\n    \"\"\"a\n      b\"\"\"\n    return 1\n", true},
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
		{"octal", "x = 010\n", "x = 10\n", false},
		{"float", "x = 1.5\n", "x = 1.25\n", false},
		{"lost statement", "a()\nb()\n", "a()\n", false},
	} {
		err := verifyOrder([]byte(tc.src), []byte(tc.out), "test")
		if (err == nil) != tc.want || err != nil && !errors.Is(err, ErrInvalidFormattedOutput) {
			t.Errorf("%s: got %v", tc.name, err)
		}
	}
}

// Both engines check the order, but only in files that are not Bazel's.
func TestEnginesVerifyOrder(t *testing.T) {
	src, sorted := []byte("f(b = c(), a = d())\n"), []byte("f(a = d(), b = c())\n")
	for kind, refused := range map[filekind.Kind]bool{
		filekind.KindStarlark: true,
		filekind.KindBzl:      false,
		filekind.KindBUCK:     false,
	} {
		_, err := checkedOutput(src, sorted, "test", kind, func(out []byte) ([]byte, error) { return out, nil })
		if errors.Is(err, ErrInvalidFormattedOutput) != refused {
			t.Errorf("buildtools, %s: got %v", kind, err)
		}
		_, err = formatVerified(src, "test", kind, func(parser.Tree, []byte, filekind.Kind) ([]byte, error) { return sorted, nil })
		if errors.Is(err, ErrInvalidFormattedOutput) != refused {
			t.Errorf("cst, %s: got %v", kind, err)
		}
	}
}
