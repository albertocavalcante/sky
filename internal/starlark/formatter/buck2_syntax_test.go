package formatter_test

import (
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// Extensions of Buck2 that are not in the Starlark spec. Quotes in annotations
// are normalized like others. An f-string stays as it is.
func TestCSTFormatsBuck2Syntax(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"type A=int\n", "type A = int\n"},
		{"def f(x: 'T', /):\n    return not x\n", "def f(x: \"T\", /):\n    return not x\n"},
		{"x: 'T' = 'a'\n", "x: \"T\" = \"a\"\n"},
		{"def f(a: list['T'], b: tuple[str, ...]) -> 'T':\n    pass\n", "def f(a: list[\"T\"], b: tuple[str, ...]) -> \"T\":\n    pass\n"},
		{"def f(a, /, b):\n    pass\n", "def f(a, /, b):\n    pass\n"},
		{"x = ['b', f'{a}', 'a']\n", "x = [\"b\", f'{a}', \"a\"]\n"},
		{"def f(a: 'T', /):\n    return not f'{a}'\n", "def f(a: \"T\", /):\n    return not f'{a}'\n"},
	} {
		for _, src := range []string{tc.src, tc.want} {
			got, err := formatter.CST.Format([]byte(src), "x.bzl", filekind.KindBzlBuck)
			if err != nil || string(got) != tc.want {
				t.Errorf("%q: got %q (%v), want %q", src, got, err, tc.want)
			}
		}
	}
}
