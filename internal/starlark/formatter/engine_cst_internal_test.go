package formatter

import (
	"errors"
	"testing"

	"github.com/albertocavalcante/starlark-cst-go/parser"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func TestVerifyCSTOutput(t *testing.T) {
	for _, tc := range []struct {
		name, before, after string
		want                bool
	}{
		{"sorted attribute list", "f(deps = ['b', 'a'])\n", "f(deps = [\"a\", \"b\"])\n", true},
		{"sorted arguments", "f(1, b = 2, a = 1)\n", "f(1, a = 1, b = 2)\n", true},
		{"layout", "x = [1,2]\n\n\ny=3\n", "x = [\n    1,\n    2,\n]\ny = 3\n", true},
		{"moved comment", "x = 1  # a\ny = 2\n", "x = 1\n\n# a\ny = 2\n", true},

		{"syntax error", "x = [1]\n", "x = [1\n", false},
		{"lost comment", "x = 1  # a\n", "x = 1\n", false},
		{"repeated comment", "x = 1  # a\n", "x = 1  # a\n# a\n", false},
		{"lost element", "f(deps = [\"a\", \"b\"])\n", "f(deps = [\"a\"])\n", false},
		{"lost duplicate", "f(deps = [\"a\", \"a\"])\n", "f(deps = [\"a\"])\n", false},
		{"changed string", "x = \"a\"\n", "x = \"b\"\n", false},
		{"string became a name", "x = \"a\"\n", "x = a\n", false},
		{"reordered plain list", "x = [\"b\", \"a\"]\n", "x = [\"a\", \"b\"]\n", false},
		{"reordered mixed list", "f(deps = [\"b\", a])\n", "f(deps = [a, \"b\"])\n", false},
		{"reordered positional arguments", "f(\"b\", \"a\")\n", "f(\"a\", \"b\")\n", false},
		{"replaced use_repo extension", "use_repo(e, \"a\")\n", "use_repo(\"a\", e)\n", false},
		{"reordered statements", "x = 1\ny = 2\n", "y = 2\nx = 1\n", false},
		{"load moved past a statement", "load(\"a\", \"a\")\nx = 1\n", "x = 1\nload(\"a\", \"a\")\n", false},
		{"changed block", "if a:\n    b()\n    c()\n", "if a:\n    b()\nc()\n", false},
		{"tuple became a value", "x = (1,)\n", "x = (1)\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := parser.ParseFile([]byte(tc.before))
			err := verifyCSTOutput(before.Root().Green(), []byte(tc.before), []byte(tc.after), "test.bzl")
			if (err == nil) != tc.want || err != nil && !errors.Is(err, ErrInvalidFormattedOutput) {
				t.Fatalf("verifyCSTOutput = %v, want accepted = %v", err, tc.want)
			}
		})
	}
}

// The engine must refuse the output of a faulty pipeline instead of returning
// a damaged file. Both outputs join code to a line comment.
func TestCSTRefusesDamagedOutput(t *testing.T) {
	for _, tc := range []struct{ name, src, faulty string }{
		{
			"element inside comment",
			"cc_library(name = \"a\", deps = [\"//z:z\", \":b\"  # why\n])\n",
			"cc_library(name = \"a\", deps = [\":b\",  # why \"//z:z\"\n])\n",
		},
		{
			"bracket inside comment",
			"x(srcs = [\n    \"b\",  # why\n    \"a\"])\n",
			"x(srcs = [\n    \"a\",\n    \"b\"  # why])\n",
		},
	} {
		for _, kind := range []filekind.Kind{filekind.KindBUILD, filekind.KindBUCK, filekind.KindStarlark} {
			t.Run(tc.name+"/"+string(kind), func(t *testing.T) {
				faulty := func(parser.Tree, []byte, filekind.Kind) ([]byte, error) {
					return []byte(tc.faulty), nil
				}
				out, err := formatVerified([]byte(tc.src), "test", kind, faulty)
				if out != nil || !errors.Is(err, ErrInvalidFormattedOutput) {
					t.Fatalf("expected a refusal, got %q (%v)", out, err)
				}
			})
		}
	}
}
