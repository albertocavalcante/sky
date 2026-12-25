package formatter_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// The upstream printer moves comments across conditional branches and
// produces output that it changes again on the next formatting pass.
func TestBuildtoolsPreservesMultilineConditionalComments(t *testing.T) {
	src := []byte("x = (\n    1  # one\n    if a  # two\n    else 2  # three\n)\n")
	for _, tc := range propertyKinds {
		t.Run(string(tc.kind), func(t *testing.T) {
			out, err := formatter.Buildtools.Format(src, tc.path, tc.kind)
			if err != nil {
				t.Fatal(err)
			}
			if string(out) != string(src) {
				t.Fatalf("conditional comments changed:\n%s", out)
			}
			again, err := formatter.Buildtools.Format(out, tc.path, tc.kind)
			if err != nil || string(again) != string(out) {
				t.Fatalf("formatting is unstable: %q (%v)", again, err)
			}
		})
	}
}

func TestBuildtoolsPreservesNestedConditionalComments(t *testing.T) {
	const src = "x = (\n    1  # one\n    if a  # two\n    else (\n        2  # inner then\n        if b  # inner condition\n        else 3  # inner else\n    )\n)\n"
	out, err := formatter.Buildtools.Format([]byte(strings.TrimSuffix(src, "\n")), "test.bzl", filekind.KindBzl)
	if err != nil || string(out) != src {
		t.Fatalf("nested conditional: %q (%v)", out, err)
	}
	again, err := formatter.Buildtools.Format(out, "test.bzl", filekind.KindBzl)
	if err != nil || string(again) != string(out) {
		t.Fatalf("formatting is unstable: %q (%v)", again, err)
	}
}

func TestBuildtoolsFormatsUncommentedConditionalNormally(t *testing.T) {
	src := []byte("x=1 if a else 2  # followed by a comment\n")
	out, err := formatter.Buildtools.Format(src, "test.bzl", filekind.KindBzl)
	if err != nil || string(out) != "x = 1 if a else 2  # followed by a comment\n" {
		t.Fatalf("ordinary conditional: %q (%v)", out, err)
	}
}

func TestCommentedConditionalAllowsOtherRewrites(t *testing.T) {
	conditional := "x = (\n    1  # one\n    if a else\n    2\n)\n"
	for _, tc := range []struct{ name, before, want string }{
		{"quote", conditional + "y = 's'\n", conditional + "y = \"s\"\n"},
		{"load", "load(\":b.bzl\", \"z\", \"a\")\n\n" + conditional, "load(\":b.bzl\", \"a\", \"z\")\n\n" + conditional},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := formatter.Buildtools.Format([]byte(tc.before), "test.bzl", filekind.KindBzl)
			if err != nil || string(out) != tc.want {
				t.Fatalf("format = %q, %v; want %q", out, err, tc.want)
			}
			again, err := formatter.Buildtools.Format(out, "test.bzl", filekind.KindBzl)
			if err != nil || string(again) != string(out) {
				t.Fatalf("second format = %q, %v", again, err)
			}
		})
	}
}

// A later conditional without comments must not undo the protection of an
// earlier commented one.
func TestBuildtoolsKeepsCommentedConditionalBeforePlainOne(t *testing.T) {
	const src = "x = (\n    1  # one\n    if a  # two\n    else 2  # three\n)\ny = 1 if b else 2\n"
	out, err := formatter.Buildtools.Format([]byte(src), "test.bzl", filekind.KindBzl)
	if err != nil || string(out) != src {
		t.Fatalf("got %q, %v", out, err)
	}
}

// Upstream keeps comments inside brackets in place, so such a conditional gets
// the ordinary formatting. One with comments between its operands is kept.
func TestCommentedConditionalIsFormatted(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{
			"missing comma",
			"def f(ctx):\n    x = ctx.a if ctx.a else [\n        # why\n        \"-Wall\"\n    ]\n",
			"def f(ctx):\n    x = ctx.a if ctx.a else [\n        # why\n        \"-Wall\",\n    ]\n",
		},
		{
			"single quotes",
			"x = a if a else [\n    # why\n    'b',\n]\n",
			"x = a if a else [\n    # why\n    \"b\",\n]\n",
		},
		{
			"comment after the bracket",
			"x = [  # why\n    1, 2] if a else foo()\n",
			"x = [\n    # why\n    1,\n    2,\n] if a else foo()\n",
		},
		{
			"comments between and in operands",
			"x = foo(a=1, b=(\n    1  # one\n    if a else ['b',\n      2]  # two\n))\n",
			"x = foo(a = 1, b = (\n    1  # one\n    if a else ['b',\n      2]  # two\n))\n",
		},
		{
			"indentation",
			"def f():\n  if a:\n    x = (1  # one\n      if a\n      else \"\"\"\n  s\"\"\"\n    )\n",
			"def f():\n    if a:\n        x = (\n            1  # one\n            if a\n            else \"\"\"\n  s\"\"\"\n        )\n",
		},
		{
			"aligned with the start",
			"def f():\n  return foo(a if b  # why\n             else c)\n",
			"def f():\n    return foo(a if b  # why\n               else c)\n",
		},
		{
			"aligned with a start that moves",
			"x=foo(a if b  # why\n      else c)\n",
			"x = foo(a if b  # why\n        else c)\n",
		},
		{
			"comment after an argument",
			"x = foo(1  # one\n        if a else 2  # two\n        , b)\n",
			"x = foo(\n    1  # one\n    if a else 2,  # two\n    b,\n)\n",
		},
		{
			"rest of the file",
			"x = a if a else [\n    # why\n    1,\n]\n\ndef   g( a,b ):\n  x=foo( a=1,b = [ 1,2 ] )\n",
			"x = a if a else [\n    # why\n    1,\n]\n\ndef g(a, b):\n    x = foo(a = 1, b = [1, 2])\n",
		},
		{
			"windows line endings",
			"x = (\r\n  1  # one\r\n  if a else 2\r\n)\r\ny=1\r\n",
			"x = (\n    1  # one\n    if a else 2\n)\ny = 1\n",
		},
		{
			"before the bracket of an index",
			"x = (a if b\n     else c[\n         d\n         # why\n     ])\n",
			"x = (a if b\n     else c[\n         d\n         # why\n     ])\n",
		},
		{
			"index at the end of a block",
			"def f():\n    if a:\n        x = (a if b\n             else c[\n                 d\n                 # why\n             ])\n    else:\n        pass\n",
			"def f():\n    if a:\n        x = (a if b\n             else c[\n                 d\n                 # why\n             ])\n    else:\n        pass\n",
		},
		{
			"after not",
			"x = (\n    a\n    if not not  # why\n    b else c  # c\n)\ny=1\n",
			"x = (\n    a\n    if not not  # why\n    b else c  # c\n)\ny = 1\n",
		},
		{
			"spaces in a multiline string",
			"x = (\n    \"\"\"a  \n  b  \n\"\"\"  # one\n    if a\n    else 2\n)\n",
			"x = (\n    \"\"\"a  \n  b  \n\"\"\"  # one\n    if a\n    else 2\n)\n",
		},
		{
			"spaces at the end of a line",
			"x = (\n    1  # one\n    if a  \n    else 2\n)\n",
			"x = (\n    1  # one\n    if a\n    else 2\n)\n",
		},
		{
			"name of the placeholder",
			"y = \"sky_conditional_0_\"\nx = (\n    1  # one\n    if a\n    else 2\n)\n",
			"y = \"sky_conditional_0_\"\nx = (\n    1  # one\n    if a\n    else 2\n)\n",
		},
		{
			"next statement with if",
			"x = (f(a)  # why\n      if b else g(c))\nif d: pass\n",
			"x = (f(a)  # why\n      if b else g(c))\nif d:\n    pass\n",
		},
		{
			"next statement with else",
			"if a:\n    x = (b if f(c)  # why\n         else g(d))\nelse:\n    pass\n",
			"if a:\n    x = (b if f(c)  # why\n         else g(d))\nelse:\n    pass\n",
		},
		{
			"above the conditional",
			"x = [\n    # why\n    a  # one\n    if b\n    else c,\n]\n",
			"x = [\n    # why\n    a  # one\n    if b\n    else c,\n]\n",
		},
		{
			"after a parenthesis",
			"x = f(  a if b else (  # why\n    c))\n",
			"x = f(a if b else (\n    # why\n    c\n))\n",
		},
		{
			"two conditionals",
			"x = (\n    1  # one\n    if a\n    else 2\n)\ny = (\n    3  # three\n    if a\n    else 4\n)\n",
			"x = (\n    1  # one\n    if a\n    else 2\n)\ny = (\n    3  # three\n    if a\n    else 4\n)\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := checkIdempotent(t, formatter.Buildtools, []byte(tc.src), filekind.KindBzl)
			if err != nil {
				t.Fatal(err)
			}
			if string(out) != tc.want {
				t.Fatalf("got\n%s\nwant\n%s", out, tc.want)
			}
		})
	}
}

// The parser gives a comment line before the "]" of an index to the node after
// the brackets, here the end of what is around the conditional.
func TestCommentedConditionalBeforeAnEnd(t *testing.T) {
	const conditional = "1  # one\n    if a\n    else c[\n        d\n        # why\n    ]"
	for _, tc := range []struct{ name, before, after string }{
		{"list", "x = [\n    ", ",\n]\n"},
		{"set", "x = {\n    ", ",\n}\n"},
		{"dict", "x = {\n    \"k\": ", ",\n}\n"},
		{"tuple", "x = (\n    a,\n    ", ",\n)\n"},
		{"parentheses", "x = (\n    ", "\n)\n"},
		{"call", "x = f(\n    ", ",\n)\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := tc.before + conditional + tc.after
			out, err := checkIdempotent(t, formatter.Buildtools, []byte("y=1\n"+src), filekind.KindBzl)
			if want := "y = 1\n" + src; err != nil || string(out) != want {
				t.Fatalf("got\n%s(%v)\nwant\n%s", out, err, want)
			}
		})
	}
}

// Upstream has no place for a comment after the last operand here.
func TestCommentedConditionalAtAnEnd(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"index", "x = a[\n    b\n    if c\n    else d  # d\n]\n", ""},
		{"slice", "x = a[:b\n      if c\n      else d  # d\n]\n", ""},
		{"dict", "x = {a: b, c\n     if d\n     else e  # e\n     : f}\n", ""},
		{"lambda", "x = (\n    lambda a:  # a\n    b\n    if c\n    else d  # d\n)\n", ""},
		{"after a comma", "x = f(\n    lambda a:  # a\n    b\n    if c\n    else d,  # d\n)\n", ""},
		{"one line", "x = f(\n    a if b  else c  # one\n    ,  # two\n    1  # three\n    if d\n    else 2,\n)\n", "x = f(\n    # two\n    a if b else c,  # one\n    1  # three\n    if d\n    else 2,\n)\n"},
		{"before else", "if a:\n    x = a[()\n    if b\n    else c.\n      # why\n      d]\nelse:\n    pass\n", ""},
		{"in another conditional", "x = (a if b else (c if d\n     else e)  # why\n     if f else g)\n", ""},
		{"dict comprehension", "x = {a if b else\n     c if d else e  # why\n     : f for f in g}\nfoo(b = first(), a = second())\n", ""},
		{"innermost", "x = (f(1,2) if a else (b  # why\n     if c else d))\n", "x = (f(1, 2) if a else (b  # why\n     if c else d))\n"},
		{"block", "def f():\n  if a:\n    x=a[\n    b\n    if c\n    else d  # d\n    ]\n", "\ndef f():\n    if a:\n        x = a[\n        b\n        if c\n        else d  # d\n        ]\n"},
		{"parameter", "def f(a = b  # b\n      if c\n      else d  # d\n      ):\n    x=1\n", "\ndef f(\n        a = b  # b\n              if c\n              else d,  # d\n):\n    x = 1\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.want == "" {
				tc.want = tc.src
			}
			out, err := checkIdempotent(t, formatter.Buildtools, []byte("y=1\n"+tc.src), filekind.KindBzl)
			if want := "y = 1\n" + tc.want; err != nil || string(out) != want {
				t.Fatalf("got\n%s(%v)\nwant\n%s", out, err, want)
			}
		})
	}
}

// Rewrites of build files remove parentheses that a call on several lines
// needs, and change the number of tokens before the conditional.
func TestCommentedConditionalInRewrittenFile(t *testing.T) {
	const call = "f\n(x = a  # one\n if b\n else c[d]\n # why\n)"
	for _, tc := range []struct{ name, src, want string }{
		{"parentheses", "y=1\nx = (" + call + ")\n", "y = 1\n\nx = (" + call + ")\n"},
		{"parentheses of a statement", "if (" + call + "):\n  pass\n", "if (" + call + "):\n    pass\n"},
		{
			"merged loads",
			"load(\":a.bzl\", \"b\")\nload(\":a.bzl\", \"a\")\n\nx = (a  # one\n     if b else (c if d  # two\n     else e))\n",
			"load(\":a.bzl\", \"a\", \"b\")\n\nx = (a  # one\n     if b else (c if d  # two\n     else e))\n",
		},
		{
			"line before a comma",
			"cc_library(\n    copts = a if b\n    else c\n    # why\n    , srcs = ['s'],\n)\n",
			"cc_library(\n    # why\n    srcs = [\"s\"],\n    copts = a if b else c,\n)\n",
		},
		{
			"line after a comma",
			"cc_library(\n    copts = a if b\n    else c,\n    # why\n    srcs = ['s'],\n)\n",
			"cc_library(\n    # why\n    srcs = [\"s\"],\n    copts = a if b else c,\n)\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := checkIdempotent(t, formatter.Buildtools, []byte(tc.src), filekind.KindBUILD)
			if err != nil || string(out) != tc.want {
				t.Fatalf("got\n%s(%v)\nwant\n%s", out, err, tc.want)
			}
		})
	}
}

// Arguments of rules are sorted, so equal conditionals can change places.
func TestCommentedConditionalInSortedArguments(t *testing.T) {
	const src = `cc_library(
    name = "x",
    deps = f(x = (a  # one
        if b else c)),
    copts = f(x = (a  # two
        if b else c)),
    data = f(x = (a if b else c)),
)
`
	const want = `cc_library(
    name = "x",
    copts = f(x = (a  # two
        if b else c)),
    data = f(x = (a if b else c)),
    deps = f(x = (a  # one
        if b else c)),
)
`
	out, err := checkIdempotent(t, formatter.Buildtools, []byte(src), filekind.KindBUILD)
	if err != nil || string(out) != want {
		t.Fatalf("got\n%s(%v)\nwant\n%s", out, err, want)
	}
}

// Found by a review with random programs. Before, the first and the last were
// refused, and in the second the comment left the dict.
func TestCommentedConditionalReviewCases(t *testing.T) {
	for name, tc := range map[string]struct{ src, want string }{
		"CRLF in a string": {
			"x = (a if b  # one\r\n    else \"\"\"x\r\ny\"\"\")\r\n\r\ny=1\r\n",
			"x = (a if b  # one\n    else \"\"\"x\r\ny\"\"\")\n\ny = 1\n",
		},
		"dict in a parameter": {
			"def f(p = {a if b\n     else c  # why\n     : 1}):\n    pass\n",
			"def f(p = {a if b\n     else c  # why\n     : 1}):\n    pass\n",
		},
		"tuple without parentheses": {
			"x = (a if  # one\n     b else c  # two\n     ), (not  # three\n     d)\n",
			"x = (\n    (\n        a if  # one\n        b else c  # two\n    ),\n    # three\n    (not d),\n)\n",
		},
	} {
		t.Run(name, func(t *testing.T) { checkFormatted(t, tc.src, tc.want) })
	}
}

func checkFormatted(t *testing.T, src, want string) {
	t.Helper()
	for _, kind := range []filekind.Kind{filekind.KindBzl, filekind.KindBUILD, filekind.KindStarlark} {
		out, err := formatter.Buildtools.Format([]byte(src), "test", kind)
		if err != nil || string(out) != want {
			t.Errorf("%s: got\n%q (%v)\nwant\n%q", kind, out, err, want)
			continue
		}
		again, err := formatter.Buildtools.Format(out, "test", kind)
		if err != nil || string(again) != want {
			t.Errorf("%s: a second run gives\n%q (%v)", kind, again, err)
		}
	}
}

func TestCommentedConditionalKeepsDict(t *testing.T) {
	src := "x = [{a if b\n     else c  # why\n     : 1}, f(a=1), {2:3}]\n"
	want := "x = [{a if b\n     else c  # why\n     : 1}, f(a = 1), {2: 3}]\n"
	if out, err := formatter.Buildtools.Format([]byte(src), "test", filekind.KindBzl); err != nil || string(out) != want {
		t.Errorf("got\n%s (%v)", out, err)
	}
}

func TestCommentedConditionalKeepsNoMoreThanNeeded(t *testing.T) {
	const kept = "({a if b\nelse c  # why\n: 1})(%s)((1\nif 6\nelse\n4)  # end\nif d else g)\n"
	src, want := strings.Replace(kept, "%s", "{2==3}", 1), strings.Replace(kept, "%s", "{2 == 3}", 1)
	if out, err := formatter.Buildtools.Format([]byte(src), "test", filekind.KindBzl); err != nil || string(out) != want {
		t.Errorf("got\n%s (%v)", out, err)
	}
}

// Upstream drops the no-break space at the end of the comment, so the default way
// cannot keep the comment. The fallback formats the file instead: it lays out files of
// Bazel and only cleans the others.
const unkeepable = "x = a if (\n    b) else c  # d\u00a0\n"

func TestCommentedConditionalFallback(t *testing.T) {
	const cleaned = unkeepable + "\n\ny = 1\n"
	for kind, want := range map[filekind.Kind]string{
		filekind.KindBzl:      "x = a if (\n    b\n) else c  # d\u00a0\n\ny = 1\n",
		filekind.KindBUILD:    "x = a if (\n    b\n) else c  # d\u00a0\n\ny = 1\n",
		filekind.KindStarlark: cleaned,
	} {
		out, err := checkIdempotent(t, formatter.Buildtools, []byte(unkeepable+"\n\n\n\ny = 1   \n"), kind)
		if err != nil || string(out) != want {
			t.Errorf("%s: got\n%q (%v)\nwant\n%q", kind, out, err, want)
		}
	}
}

func TestCommentedConditionalRefused(t *testing.T) {
	// The engines spell this escape differently, so the check refuses the result.
	_, err := formatter.Buildtools.Format([]byte(unkeepable+"y = '\\8'\n"), "defs.bzl", filekind.KindBzl)
	if !errors.Is(err, formatter.ErrInvalidFormattedOutput) || !strings.Contains(err.Error(), "defs.bzl:2: a comment") {
		t.Errorf("got %v", err)
	}
}
