package formatter_test

import (
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// One run must give the final result, or skyfmt -check fails after skyfmt -w.
func TestBuildtoolsOutputIsStable(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{
			"header comment",
			"def f():\n    if foo(x,\n           y):  # why\n        print(x)\n",
			"def f():\n    if foo(\n        x,\n        y,\n    ):  # why\n        print(x)\n",
		},
		{
			"comments on a key and its value",
			"x = {\n    \"a\":  # why\n    \"b\"  # because\n}\n",
			"x = {\n    # because\n    \"a\": \"b\",  # why\n}\n",
		},
		{
			"comments on a joined line",
			"x = foo[\n    a  # one\n]  # two\ny = 1\n",
			"# two\nx = foo[a]  # one\ny = 1\n",
		},
		{
			"blank line before a comment in the parameters",
			"def f(a\n\n      # why\n):\n    pass\n",
			"def f(a):\n    # why\n    pass\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := checkIdempotent(t, formatter.Buildtools, []byte(tc.src), filekind.KindBzl)
			if err != nil || string(out) != tc.want {
				t.Fatalf("got\n%s(%v)\nwant\n%s", out, err, tc.want)
			}
		})
	}
}
