package formatter

import (
	"errors"
	"testing"

	"github.com/albertocavalcante/starlark-cst-go/parser"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func TestVerifyNotBindings(t *testing.T) {
	for _, op := range []string{
		"in", "not in", "==", "!=", "<", ">", "<=", ">=",
		"|", "^", "&", "<<", ">>", "+", "-", "*", "/", "//", "%",
	} {
		src := []byte("x = not not a " + op + " b\n")
		for _, same := range []string{"x = not (not a " + op + " b)\n", "x = not (not (a " + op + " b))\n"} {
			if err := verifyNotBindings(src, []byte(same), "x.star"); err != nil {
				t.Errorf("%q -> %q: %v", src, same, err)
			}
		}
		changed := []byte("x = not (not a) " + op + " b\n")
		if err := verifyNotBindings(src, changed, "x.star"); !errors.Is(err, ErrInvalidFormattedOutput) {
			t.Errorf("%q -> %q: got error %v, want ErrInvalidFormattedOutput", src, changed, err)
		}
	}
}

// The check does not need the values of strings, so it reads files with escapes
// that only Buck2 accepts.
func TestVerifyNotBindingsBuck2Escapes(t *testing.T) {
	for _, value := range []string{`'\d'`, `'\x85'`, `'\377'`, `b'\d'`} {
		src := []byte("x = (not a) == " + value + "\n")
		if err := verifyNotBindings(src, []byte("x = ((not a) == "+value+")\n"), "BUCK"); err != nil {
			t.Errorf("%s: %v", value, err)
		}
		if err := verifyNotBindings(src, []byte("x = not a == "+value+"\n"), "BUCK"); !errors.Is(err, ErrInvalidFormattedOutput) {
			t.Errorf("%s: a changed operand gives %v", value, err)
		}
	}
}

// The check reads files with extensions of Buck2 that go.starlark.net rejects.
func TestVerifyNotBindingsExtensions(t *testing.T) {
	for _, extension := range []string{
		"y = f'{a}'\n",
		"y = [f'{a}', fr'\\d', f'\\d']\n",
		"y = f\"{a[\"k\"]}\"\n",
		"y = f'''{a}\n  not a == b'''\n",
		"f'{a}'\n",
		"def f(a: 'T', /):\n    pass\n",
		"def f(a, /, b = f'x', *c):\n    pass\n",
		"def f(\n    a,  # comment\n    /,\n    b):\n    pass\n",
		"y = lambda a, /: a\n",
		"T = tuple[str, ...]\n",
		"y = [...for y in ...]\n",
	} {
		src := []byte(extension + "x = (not a) == b\n")
		if err := verifyNotBindings(src, []byte(extension+"x = ((not a) == b)\n"), "BUCK"); err != nil {
			t.Errorf("%q: %v", extension, err)
		}
		if err := verifyNotBindings(src, []byte(extension+"x = not a == b\n"), "BUCK"); !errors.Is(err, ErrInvalidFormattedOutput) {
			t.Errorf("%q: a changed operand gives %v", extension, err)
		}
	}
}

// The check for not does not see f-strings and the "/" in parameters, so another
// one has to.
func TestCSTOutputKeepsExtensions(t *testing.T) {
	src := "def f(a, /, b):\n    return not f\"{a[\"k\"]}\"\n"
	parsed := parser.ParseFile([]byte(src))
	before := parsed.Root().Green()
	for _, out := range []string{
		"def f(a, b):\n    return not f\"{a[\"k\"]}\"\n",
		"def f(a, b, /):\n    return not f\"{a[\"k\"]}\"\n",
		"def f(a, /, b):\n    return not f\"{a[\"j\"]}\"\n",
		"def f(a, /, b):\n    return not \"{a}\"\n",
	} {
		if err := verifyCSTOutput(before, []byte(src), []byte(out), "BUCK", filekind.KindBUCK); !errors.Is(err, ErrInvalidFormattedOutput) {
			t.Errorf("%q: got error %v, want ErrInvalidFormattedOutput", out, err)
		}
	}
}

// The parser of the buildtools engine rejects the extensions, so they never
// reach its checks, which do not compare them.
func TestBuildtoolsRejectsExtensions(t *testing.T) {
	for _, src := range []string{"x = f'a'\n", "x = [f'a']\n", "def f(a, /):\n    pass\n", "def f(a, /, b):\n    pass\n", "x = lambda a, /: a\n"} {
		for _, kind := range []filekind.Kind{filekind.KindBUILD, filekind.KindBUCK, filekind.KindBzl, filekind.KindStarlark} {
			if out, err := Buildtools.Format([]byte(src), "x", kind); err == nil {
				t.Errorf("%v: %q gives %q", kind, src, out)
			}
		}
	}
}

func TestPlainSourceKeepsPlaces(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"f'{a}' + 1.5", "'   '  + 0  "},
		{"r'''a\n  b'''\n", "''' \n   ''' \n"},
		{"'a\\\nb'", "' \\\n '"},
		{"'a\\\r\nb'", "' \\\r\n '"},
		{"'\u00e9\\'' ''", "'    ' ''"},
		{"def f(a, /, async): pass", "def f(a   , name ): pass"},
		{"a / b", "a / b"},
	} {
		plain, _ := plainSource([]byte(tc.src))
		if got := string(plain); got != tc.want || len(got) != len(tc.src) {
			t.Errorf("%q: got %q, want %q", tc.src, got, tc.want)
		}
	}
}
