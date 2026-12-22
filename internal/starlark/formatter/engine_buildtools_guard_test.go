package formatter

import (
	"slices"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func TestMovedComments(t *testing.T) {
	const conditional = "x = (\n    1  # one\n    if a else\n    2  # tail\n)\n"
	for _, tc := range []struct {
		name, before, after string
		want                []string
	}{
		{"unchanged", conditional, conditional, nil},
		{"outside quote", conditional + "y = 's'\n", conditional + "y = \"s\"\n", nil},
		{"outside comment", conditional + "# outside\ny = 1\n", conditional + "y = 1  # outside\n", nil},
		{"lost comment", conditional, "x = (\n    1\n    if a else\n    2  # tail\n)\n", []string{"# one"}},
		{"to another operand", conditional, "x = (\n    1\n    if a  # one\n    else\n    2  # tail\n)\n", []string{"# one"}},
		{"to its own line", conditional, "x = (\n    1\n    # one\n    if a else\n    2  # tail\n)\n", []string{"# one"}},
		{"out of the brackets", conditional, "x = (\n    1  # one\n    if a else\n    2\n)  # tail\n", []string{"# tail"}},
		{"changed operand", conditional, "x = (\n    3  # one\n    if a else\n    2  # tail\n)\n", []string{"# one", "# tail"}},
		{"quotes", "x = ('s'  # one\n     if a else 2)\n", "x = (\"s\"  # one\n     if a else 2)\n", nil},
		{"changed string", "x = ('s'  # one\n     if a else 2)\n", "x = (\"t\"  # one\n     if a else 2)\n", []string{"# one"}},
		{"next statement", "x = (f(a)  # why\n      if b else g(c))\nif d: pass\n", "x = (f(a) if b else g(c))  # why\nif d:\n    pass\n", []string{"# why"}},
		{"same tokens", "x = (a  # why\n     if b else a if b else c)\n", "x = (a if b else a  # why\n     if b else c)\n", []string{"# why"}},
		{"nested", "x = ((a  # why\n      if b else c) if d else (a if b else c))\n", "x = ((a if b else c) if d else (a  # why\n      if b else c))\n", []string{"# why"}},
		{"another conditional", "x = [(a  # why\n      if b else c), (a if b else c)]\n", "x = [(a if b else c), (a  # why\n      if b else c)]\n", []string{"# why"}},
		{"joined", conditional, "x = (\n    1 if a else\n    2  # one  # tail\n)\n", []string{"# one", "# tail"}},
		{
			"swapped",
			"x = (\n    1\n    # a\n    # b\n    if a else\n    2\n)\n",
			"x = (\n    1\n    # b\n    # a\n    if a else\n    2\n)\n",
			[]string{"# a", "# b"},
		},
		{
			"in brackets",
			"x = 1 if a else [  # why\n    'b',\n    'c'  # c\n]\n",
			"x = 1 if a else [\n    # why\n    \"b\",\n    \"c\",  # c\n]\n",
			nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := parse([]byte(tc.before), "test.bzl", filekind.KindBzl)
			if err != nil {
				t.Fatal(err)
			}
			formatted, err := parse([]byte(tc.after), "test.bzl", filekind.KindBzl)
			if err != nil {
				t.Fatal(err)
			}
			places := conditionalPlaces([]byte(tc.before), f)
			var got []string
			for _, offset := range movedComments(places, conditionalPlaces([]byte(tc.after), formatted), commentedConditionals([]byte(tc.before), f, places)) {
				i := slices.IndexFunc(places, func(p commentPlace) bool { return p.offset == offset })
				got = append(got, places[i].text)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("movedComments = %q, want %q", got, tc.want)
			}
		})
	}
}
