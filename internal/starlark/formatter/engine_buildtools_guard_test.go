package formatter

import (
	"errors"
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

func TestCheckedOutputRejectsReorderedArgs(t *testing.T) {
	noop := func(out []byte) ([]byte, error) { return out, nil }

	for _, tc := range []struct {
		name, src, out string
		kind           filekind.Kind
		wantErr        bool
	}{
		{
			name:    "reordered literal positional arguments rejected",
			src:     "foo(1, 2)\n",
			out:     "foo(2, 1)\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "reordered same callee arguments rejected",
			src:     "foo(f(1), f(2))\n",
			out:     "foo(f(2), f(1))\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "positional and star reorder rejected",
			src:     "f(1, *xs)\n",
			out:     "f(*xs, 1)\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "star arguments reorder rejected",
			src:     "f(*xs, *ys)\n",
			out:     "f(*ys, *xs)\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "keyword and star movement accepted",
			src:     "f(k = 1, *xs)\n",
			out:     "f(*xs, k = 1)\n",
			kind:    filekind.KindBzl,
			wantErr: false,
		},
		{
			name:    "nested calls follow moved star argument",
			src:     "f(k = g(1, 2), *h(3, 4))\n",
			out:     "f(*h(3, 4), k = g(1, 2))\n",
			kind:    filekind.KindBzl,
			wantErr: false,
		},
		{
			name:    "nested star argument normalization accepted",
			src:     "f(g(a = 1, *xs), 2)\n",
			out:     "f(g(*xs, a = 1), 2)\n",
			kind:    filekind.KindBzl,
			wantErr: false,
		},
		{
			name:    "load movement accepted",
			src:     "f(1, 2)\nload(\"a\", \"a\")\n",
			out:     "load(\"a\", \"a\")\nf(1, 2)\n",
			kind:    filekind.KindBzl,
			wantErr: false,
		},
		{
			name:    "marked positional list sorting accepted",
			src:     "f([  # keep sorted\n    \"b\", \"a\"], 1)\n",
			out:     "f([  # keep sorted\n    \"a\", \"b\"], 1)\n",
			kind:    filekind.KindBzl,
			wantErr: false,
		},
		{
			name:    "starred nested string normalization accepted",
			src:     "f(*g(x = '''x\r\n  y\\\r\n\tz'''), **xs)\n",
			out:     "f(*g(x = \"\"\"x\r\n  y\\\n\\tz\"\"\"), **xs)\n",
			kind:    filekind.KindBzl,
			wantErr: false,
		},
		{
			name:    "positional quote normalization accepted",
			src:     "foo('x', 'y')\n",
			out:     "foo(\"x\", \"y\")\n",
			kind:    filekind.KindBzl,
			wantErr: false,
		},
		{
			name:    "reordered keyword args in bzl rejected",
			src:     "foo(b = first(), a = second())\n",
			out:     "foo(a = second(), b = first())\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "reordered positional call args in bzl rejected",
			src:     "foo(first(), second())\n",
			out:     "foo(second(), first())\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "reordered keyword args in buck bzl rejected",
			src:     "foo(b = first(), a = second())\n",
			out:     "foo(a = second(), b = first())\n",
			kind:    filekind.KindBzlBuck,
			wantErr: true,
		},
		{
			name:    "reordered keyword args in BUILD accepted",
			src:     "foo(b = first(), a = second())\n",
			out:     "foo(a = second(), b = first())\n",
			kind:    filekind.KindBUILD,
			wantErr: false,
		},
		{
			name:    "same arg order with quote normalization in bzl accepted",
			src:     "foo(b = 'x', a = 'y')\n",
			out:     "foo(b = \"x\", a = \"y\")\n",
			kind:    filekind.KindBzl,
			wantErr: false,
		},
		{
			name:    "respelled float accepted",
			src:     "f(1, .5)\n",
			out:     "f(1, 0.5)\n",
			kind:    filekind.KindBzl,
			wantErr: false,
		},
		{
			name:    "respelled octal accepted",
			src:     "f(1, 0755)\n",
			out:     "f(1, 0o755)\n",
			kind:    filekind.KindBzl,
			wantErr: false,
		},
		{
			name:    "parentheses around an operand accepted",
			src:     "f(1, --2)\n",
			out:     "f(1, -(-2))\n",
			kind:    filekind.KindBzl,
			wantErr: false,
		},
		{
			name:    "changed float rejected",
			src:     "f(1, .5)\n",
			out:     "f(1, 0.05)\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "changed integer rejected",
			src:     "f(1, 0755)\n",
			out:     "f(1, 755)\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "integer turned into float rejected",
			src:     "f(1, 1)\n",
			out:     "f(1, 1.0)\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "changed large integer rejected",
			src:     "f(1, 18446744073709551616)\n",
			out:     "f(1, 18446744073709551617)\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "changed operator rejected",
			src:     "f(1, --2)\n",
			out:     "f(1, -(+2))\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "dropped operator rejected",
			src:     "f(1, --2)\n",
			out:     "f(1, -2)\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "changed grouping rejected",
			src:     "f(1, (a + b) * c)\n",
			out:     "f(1, a + b * c)\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "parenthesized arguments reorder rejected",
			src:     "f((a), (b))\n",
			out:     "f(b, a)\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "tuple split into arguments rejected",
			src:     "f((1, 2), 3)\n",
			out:     "f(1, 2, 3)\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "changed keyword value rejected",
			src:     "f(a = 1, b = 2)\n",
			out:     "f(a = 1, b = 3)\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "changed single keyword value rejected",
			src:     "f(a = [\"x\"])\n",
			out:     "f(a = [\"y\"])\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "changed single argument rejected",
			src:     "f(\"x\")\n",
			out:     "f(\"y\")\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "changed single star argument rejected",
			src:     "f(*xs)\n",
			out:     "f(**xs)\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "changed nested single argument rejected",
			src:     "f(g(1))\n",
			out:     "f(g(2))\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "reordered list in a keyword value rejected",
			src:     "f(deps = [\"b\", \"a\"])\n",
			out:     "f(deps = [\"a\", \"b\"])\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "sorted visibility accepted",
			src:     "visibility([\"//b\", \"//a\", \"//b\"])\n",
			out:     "visibility([\"//a\", \"//b\"])\n",
			kind:    filekind.KindBzl,
			wantErr: false,
		},
		{
			name:    "changed visibility rejected",
			src:     "visibility([\"//b\", \"//a\"])\n",
			out:     "visibility([\"//a\", \"//c\"])\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "sorted list marked keep sorted accepted",
			src:     "f(a = [\"b\", \"a\"])  # keep sorted\n",
			out:     "f(a = [\"a\", \"b\"])  # keep sorted\n",
			kind:    filekind.KindBzl,
			wantErr: false,
		},
		{
			name:    "changed list marked keep sorted rejected",
			src:     "f(a = [\"b\", \"a\"])  # keep sorted\n",
			out:     "f(a = [\"a\", \"c\"])  # keep sorted\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
		{
			name:    "respelled overflowing float accepted",
			src:     "f(1, .5e999)\n",
			out:     "f(1, 0.5e999)\n",
			kind:    filekind.KindBzl,
			wantErr: false,
		},
		{
			name:    "changed overflowing float rejected",
			src:     "f(1, 1e999)\n",
			out:     "f(1, 2e999)\n",
			kind:    filekind.KindBzl,
			wantErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := checkedOutput([]byte(tc.src), []byte(tc.out), "a.bzl", tc.kind, noop)
			if tc.wantErr {
				if !errors.Is(err, ErrInvalidFormattedOutput) {
					t.Fatalf("checkedOutput err = %v, want ErrInvalidFormattedOutput", err)
				}
			} else if err != nil {
				t.Fatalf("checkedOutput unexpected err: %v", err)
			}
		})
	}
}

func TestStarArgumentParserAcceptance(t *testing.T) {
	for _, src := range []string{
		"f(1, *xs)\n", "f(*xs, 1)\n", "f(*xs, *ys)\n", "f(*ys, *xs)\n",
	} {
		_, err := parse([]byte(src), "a.bzl", filekind.KindBzl)
		if err != nil {
			t.Errorf("buildtools parser rejected %q: %v", src, err)
		}
	}
}
