package formatter

import (
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func TestPreservesConditionalTrivia(t *testing.T) {
	const conditional = "x = (\n    1  # one\n    if a else\n    2  # tail\n)\n"
	for _, tc := range []struct {
		name, before, after string
		want                bool
	}{
		{"outside quote", conditional + "y = 's'\n", conditional + "y = \"s\"\n", true},
		{"lost comment", conditional, "x = (\n    1\n    if a else\n    2  # tail\n)\n", false},
		{"moved branch comment", conditional, "x = (\n    1\n    if a  # one\n    else\n    2  # tail\n)\n", false},
		{"moved trailing comment", conditional, "x = (\n    1  # one\n    if a else\n    2\n)  # tail\n", false},
		{"changed branch", conditional, "x = (\n    3  # one\n    if a else\n    2  # tail\n)\n", false},
		{"lost outside comment", conditional + "# outside\ny = 1\n", conditional + "y = 1\n", false},
		{"changed outside expression", conditional + "y = 1\n", conditional + "y = 2\n", false},
		{"changed outside scope", conditional + "if b:\n    y = 1\n    z = 2\n", conditional + "if b:\n    y = 1\nz = 2\n", false},
		{"adjacent swapped", conditional + "y = (\n    3  # other\n    if b else\n    4\n)\n", "y = (\n    3  # other\n    if b else\n    4\n)\n" + conditional, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, err := parse([]byte(tc.before), "test.bzl", filekind.KindBzl)
			if err != nil {
				t.Fatal(err)
			}
			after, err := parse([]byte(tc.after), "test.bzl", filekind.KindBzl)
			if err != nil {
				t.Fatal(err)
			}
			if got := preservesConditionalTrivia([]byte(tc.before), []byte(tc.after), before, after, filekind.KindBzl); got != tc.want {
				t.Fatalf("preservesConditionalTrivia = %v, want %v", got, tc.want)
			}
		})
	}
}
