package formatter_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// dedent trims a leading newline and strips common leading tab indentation
// from raw multi-line Starlark snippets so expected formatting reads like real code.
func dedent(s string) string {
	s = strings.TrimPrefix(s, "\n")
	lines := strings.Split(s, "\n")
	minTabs := -1
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		tabs := len(line) - len(strings.TrimLeft(line, "\t"))
		if minTabs < 0 || tabs < minTabs {
			minTabs = tabs
		}
	}
	if minTabs <= 0 {
		return s
	}
	prefix := strings.Repeat("\t", minTabs)
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			lines[i] = ""
			continue
		}
		lines[i] = strings.TrimPrefix(line, prefix)
	}
	return strings.Join(lines, "\n")
}

// The upstream printer moves comments across conditional branches and
// produces output that it changes again on the next formatting pass.
func TestBuildtoolsPreservesMultilineConditionalComments(t *testing.T) {
	src := []byte(dedent(`
		x = (
		    1  # one
		    if a  # two
		    else 2  # three
		)
	`))
	for _, tc := range propertyKinds {
		t.Run(string(tc.kind), func(t *testing.T) {
			out, err := formatter.Buildtools.Format(src, tc.path, tc.kind)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(string(src), string(out)); diff != "" {
				t.Fatalf("conditional comments changed (-want +got):\n%s", diff)
			}
			again, err := formatter.Buildtools.Format(out, tc.path, tc.kind)
			if err != nil {
				t.Fatalf("second format failed: %v", err)
			}
			if diff := cmp.Diff(string(out), string(again)); diff != "" {
				t.Fatalf("formatting is unstable (-first +second):\n%s", diff)
			}
		})
	}
}

func TestBuildtoolsPreservesNestedConditionalComments(t *testing.T) {
	src := dedent(`
		x = (
		    1  # one
		    if a  # two
		    else (
		        2  # inner then
		        if b  # inner condition
		        else 3  # inner else
		    )
		)
	`)
	out, err := formatter.Buildtools.Format([]byte(strings.TrimSuffix(src, "\n")), "test.bzl", filekind.KindBzl)
	if err != nil {
		t.Fatalf("nested conditional failed: %v", err)
	}
	if diff := cmp.Diff(src, string(out)); diff != "" {
		t.Fatalf("nested conditional mismatch (-want +got):\n%s", diff)
	}
	again, err := formatter.Buildtools.Format(out, "test.bzl", filekind.KindBzl)
	if err != nil {
		t.Fatalf("second format failed: %v", err)
	}
	if diff := cmp.Diff(string(out), string(again)); diff != "" {
		t.Fatalf("formatting is unstable (-first +second):\n%s", diff)
	}
}

func TestBuildtoolsFormatsUncommentedConditionalNormally(t *testing.T) {
	src := []byte("x=1 if a else 2  # followed by a comment\n")
	want := "x = 1 if a else 2  # followed by a comment\n"
	out, err := formatter.Buildtools.Format(src, "test.bzl", filekind.KindBzl)
	if err != nil {
		t.Fatalf("ordinary conditional failed: %v", err)
	}
	if diff := cmp.Diff(want, string(out)); diff != "" {
		t.Fatalf("ordinary conditional mismatch (-want +got):\n%s", diff)
	}
}

func TestCommentedConditionalAllowsOtherRewrites(t *testing.T) {
	conditional := dedent(`
		x = (
		    1  # one
		    if a else
		    2
		)
	`)
	tests := []struct {
		name   string
		before string
		want   string
	}{
		{
			name:   "quote",
			before: conditional + "y = 's'\n",
			want:   conditional + "y = \"s\"\n",
		},
		{
			name:   "load",
			before: "load(\":b.bzl\", \"z\", \"a\")\n\n" + conditional,
			want:   "load(\":b.bzl\", \"a\", \"z\")\n\n" + conditional,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := formatter.Buildtools.Format([]byte(tc.before), "test.bzl", filekind.KindBzl)
			if err != nil {
				t.Fatalf("format failed: %v", err)
			}
			if diff := cmp.Diff(tc.want, string(out)); diff != "" {
				t.Fatalf("format mismatch (-want +got):\n%s", diff)
			}
			again, err := formatter.Buildtools.Format(out, "test.bzl", filekind.KindBzl)
			if err != nil {
				t.Fatalf("second format failed: %v", err)
			}
			if diff := cmp.Diff(string(out), string(again)); diff != "" {
				t.Fatalf("second format mismatch (-first +second):\n%s", diff)
			}
		})
	}
}

// A later conditional without comments must not undo the protection of an
// earlier commented one.
func TestBuildtoolsKeepsCommentedConditionalBeforePlainOne(t *testing.T) {
	src := dedent(`
		x = (
		    1  # one
		    if a  # two
		    else 2  # three
		)
		y = 1 if b else 2
	`)
	out, err := formatter.Buildtools.Format([]byte(src), "test.bzl", filekind.KindBzl)
	if err != nil {
		t.Fatalf("format failed: %v", err)
	}
	if diff := cmp.Diff(src, string(out)); diff != "" {
		t.Fatalf("format mismatch (-want +got):\n%s", diff)
	}
}

// Upstream keeps comments inside brackets in place, so such a conditional gets
// the ordinary formatting. One with comments between its operands is kept.
func TestCommentedConditionalIsFormatted(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "missing comma",
			src: dedent(`
				def f(ctx):
				    x = ctx.a if ctx.a else [
				        # why
				        "-Wall"
				    ]
			`),
			want: dedent(`
				def f(ctx):
				    x = ctx.a if ctx.a else [
				        # why
				        "-Wall",
				    ]
			`),
		},
		{
			name: "single quotes",
			src: dedent(`
				x = a if a else [
				    # why
				    'b',
				]
			`),
			want: dedent(`
				x = a if a else [
				    # why
				    "b",
				]
			`),
		},
		{
			name: "comment after the bracket",
			src: dedent(`
				x = [  # why
				    1, 2] if a else foo()
			`),
			want: dedent(`
				x = [
				    # why
				    1,
				    2,
				] if a else foo()
			`),
		},
		{
			name: "comments between and in operands",
			src: dedent(`
				x = foo(a=1, b=(
				    1  # one
				    if a else ['b',
				      2]  # two
				))
			`),
			want: dedent(`
				x = foo(a = 1, b = (
				    1  # one
				    if a else ['b',
				      2]  # two
				))
			`),
		},
		{
			name: "indentation",
			src: dedent(`
				def f():
				  if a:
				    x = (1  # one
				      if a
				      else """
				  s"""
				    )
			`),
			want: dedent(`
				def f():
				    if a:
				        x = (
				            1  # one
				            if a
				            else """
				  s"""
				        )
			`),
		},
		{
			name: "aligned with the start",
			src: dedent(`
				def f():
				  return foo(a if b  # why
				             else c)
			`),
			want: dedent(`
				def f():
				    return foo(a if b  # why
				               else c)
			`),
		},
		{
			name: "aligned with a start that moves",
			src: dedent(`
				x=foo(a if b  # why
				      else c)
			`),
			want: dedent(`
				x = foo(a if b  # why
				        else c)
			`),
		},
		{
			name: "comment after an argument",
			src: dedent(`
				x = foo(1  # one
				        if a else 2  # two
				        , b)
			`),
			want: dedent(`
				x = foo(
				    1  # one
				    if a else 2,  # two
				    b,
				)
			`),
		},
		{
			name: "rest of the file",
			src: dedent(`
				x = a if a else [
				    # why
				    1,
				]

				def   g( a,b ):
				  x=foo( a=1,b = [ 1,2 ] )
			`),
			want: dedent(`
				x = a if a else [
				    # why
				    1,
				]

				def g(a, b):
				    x = foo(a = 1, b = [1, 2])
			`),
		},
		{
			name: "windows line endings",
			src:  "x = (\r\n  1  # one\r\n  if a else 2\r\n)\r\ny=1\r\n",
			want: dedent(`
				x = (
				    1  # one
				    if a else 2
				)
				y = 1
			`),
		},
		{
			name: "before the bracket of an index",
			src: dedent(`
				x = (a if b
				     else c[
				         d
				         # why
				     ])
			`),
			want: dedent(`
				x = (a if b
				     else c[
				         d
				         # why
				     ])
			`),
		},
		{
			name: "index at the end of a block",
			src: dedent(`
				def f():
				    if a:
				        x = (a if b
				             else c[
				                 d
				                 # why
				             ])
				    else:
				        pass
			`),
			want: dedent(`
				def f():
				    if a:
				        x = (a if b
				             else c[
				                 d
				                 # why
				             ])
				    else:
				        pass
			`),
		},
		{
			name: "after not",
			src: dedent(`
				x = (
				    a
				    if not not  # why
				    b else c  # c
				)
				y=1
			`),
			want: dedent(`
				x = (
				    a
				    if not not  # why
				    b else c  # c
				)
				y = 1
			`),
		},
		{
			name: "spaces in a multiline string",
			src:  "x = (\n    \"\"\"a  \n  b  \n\"\"\"  # one\n    if a\n    else 2\n)\n",
			want: "x = (\n    \"\"\"a  \n  b  \n\"\"\"  # one\n    if a\n    else 2\n)\n",
		},
		{
			name: "spaces at the end of a line",
			src:  "x = (\n    1  # one\n    if a  \n    else 2\n)\n",
			want: dedent(`
				x = (
				    1  # one
				    if a
				    else 2
				)
			`),
		},
		{
			name: "name of the placeholder",
			src: dedent(`
				y = "sky_conditional_0_"
				x = (
				    1  # one
				    if a
				    else 2
				)
			`),
			want: dedent(`
				y = "sky_conditional_0_"
				x = (
				    1  # one
				    if a
				    else 2
				)
			`),
		},
		{
			name: "next statement with if",
			src: dedent(`
				x = (f(a)  # why
				      if b else g(c))
				if d: pass
			`),
			want: dedent(`
				x = (f(a)  # why
				      if b else g(c))
				if d:
				    pass
			`),
		},
		{
			name: "next statement with else",
			src: dedent(`
				if a:
				    x = (b if f(c)  # why
				         else g(d))
				else:
				    pass
			`),
			want: dedent(`
				if a:
				    x = (b if f(c)  # why
				         else g(d))
				else:
				    pass
			`),
		},
		{
			name: "above the conditional",
			src: dedent(`
				x = [
				    # why
				    a  # one
				    if b
				    else c,
				]
			`),
			want: dedent(`
				x = [
				    # why
				    a  # one
				    if b
				    else c,
				]
			`),
		},
		{
			name: "after a parenthesis",
			src: dedent(`
				x = f(  a if b else (  # why
				    c))
			`),
			want: dedent(`
				x = f(a if b else (
				    # why
				    c
				))
			`),
		},
		{
			name: "two conditionals",
			src: dedent(`
				x = (
				    1  # one
				    if a
				    else 2
				)
				y = (
				    3  # three
				    if a
				    else 4
				)
			`),
			want: dedent(`
				x = (
				    1  # one
				    if a
				    else 2
				)
				y = (
				    3  # three
				    if a
				    else 4
				)
			`),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := checkIdempotent(t, formatter.Buildtools, []byte(tc.src), filekind.KindBzl)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tc.want, string(out)); diff != "" {
				t.Fatalf("format mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// The parser gives a comment line before the "]" of an index to the node after
// the brackets, here the end of what is around the conditional.
func TestCommentedConditionalBeforeAnEnd(t *testing.T) {
	conditional := strings.TrimSuffix(dedent(`
		1  # one
		    if a
		    else c[
		        d
		        # why
		    ]
	`), "\n")
	tests := []struct {
		name   string
		before string
		after  string
	}{
		{"list", "x = [\n    ", ",\n]\n"},
		{"set", "x = {\n    ", ",\n}\n"},
		{"dict", "x = {\n    \"k\": ", ",\n}\n"},
		{"tuple", "x = (\n    a,\n    ", ",\n)\n"},
		{"parentheses", "x = (\n    ", "\n)\n"},
		{"call", "x = f(\n    ", ",\n)\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			src := tc.before + conditional + tc.after
			out, err := checkIdempotent(t, formatter.Buildtools, []byte("y=1\n"+src), filekind.KindBzl)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff("y = 1\n"+src, string(out)); diff != "" {
				t.Fatalf("format mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// Upstream has no place for a comment after the last operand here.
func TestCommentedConditionalAtAnEnd(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want string // defaults to src when empty
	}{
		{
			name: "index",
			src: dedent(`
				x = a[
				    b
				    if c
				    else d  # d
				]
			`),
		},
		{
			name: "slice",
			src: dedent(`
				x = a[:b
				      if c
				      else d  # d
				]
			`),
		},
		{
			name: "dict",
			src: dedent(`
				x = {a: b, c
				     if d
				     else e  # e
				     : f}
			`),
		},
		{
			name: "lambda",
			src: dedent(`
				x = (
				    lambda a:  # a
				    b
				    if c
				    else d  # d
				)
			`),
		},
		{
			name: "after a comma",
			src: dedent(`
				x = f(
				    lambda a:  # a
				    b
				    if c
				    else d,  # d
				)
			`),
		},
		{
			name: "one line",
			src: dedent(`
				x = f(
				    a if b  else c  # one
				    ,  # two
				    1  # three
				    if d
				    else 2,
				)
			`),
			want: dedent(`
				x = f(
				    # two
				    a if b else c,  # one
				    1  # three
				    if d
				    else 2,
				)
			`),
		},
		{
			name: "before else",
			src: dedent(`
				if a:
				    x = a[()
				    if b
				    else c.
				      # why
				      d]
				else:
				    pass
			`),
		},
		{
			name: "in another conditional",
			src: dedent(`
				x = (a if b else (c if d
				     else e)  # why
				     if f else g)
			`),
		},
		{
			name: "dict comprehension",
			src: dedent(`
				x = {a if b else
				     c if d else e  # why
				     : f for f in g}
				foo(b = first(), a = second())
			`),
		},
		{
			name: "innermost",
			src: dedent(`
				x = (f(1,2) if a else (b  # why
				     if c else d))
			`),
			want: dedent(`
				x = (f(1, 2) if a else (b  # why
				     if c else d))
			`),
		},
		{
			name: "block",
			src: dedent(`
				def f():
				  if a:
				    x=a[
				    b
				    if c
				    else d  # d
				    ]
			`),
			want: "\n" + dedent(`
				def f():
				    if a:
				        x = a[
				        b
				        if c
				        else d  # d
				        ]
			`),
		},
		{
			name: "parameter",
			src: dedent(`
				def f(a = b  # b
				      if c
				      else d  # d
				      ):
				    x=1
			`),
			want: "\n" + dedent(`
				def f(
				        a = b  # b
				              if c
				              else d,  # d
				):
				    x = 1
			`),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.want
			if want == "" {
				want = tc.src
			}
			out, err := checkIdempotent(t, formatter.Buildtools, []byte("y=1\n"+tc.src), filekind.KindBzl)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff("y = 1\n"+want, string(out)); diff != "" {
				t.Fatalf("format mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// Rewrites of build files remove parentheses that a call on several lines
// needs, and change the number of tokens before the conditional.
func TestCommentedConditionalInRewrittenFile(t *testing.T) {
	call := strings.TrimSuffix(dedent(`
		f
		(x = a  # one
		 if b
		 else c[d]
		 # why
		)
	`), "\n")
	tests := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "parentheses",
			src:  "y=1\nx = (" + call + ")\n",
			want: "y = 1\n\nx = (" + call + ")\n",
		},
		{
			name: "parentheses of a statement",
			src:  "if (" + call + "):\n  pass\n",
			want: "if (" + call + "):\n    pass\n",
		},
		{
			name: "merged loads",
			src: dedent(`
				load(":a.bzl", "b")
				load(":a.bzl", "a")

				x = (a  # one
				     if b else (c if d  # two
				     else e))
			`),
			want: dedent(`
				load(":a.bzl", "a", "b")

				x = (a  # one
				     if b else (c if d  # two
				     else e))
			`),
		},
		{
			name: "line before a comma",
			src: dedent(`
				cc_library(
				    copts = a if b
				    else c
				    # why
				    , srcs = ['s'],
				)
			`),
			want: dedent(`
				cc_library(
				    # why
				    srcs = ["s"],
				    copts = a if b else c,
				)
			`),
		},
		{
			name: "line after a comma",
			src: dedent(`
				cc_library(
				    copts = a if b
				    else c,
				    # why
				    srcs = ['s'],
				)
			`),
			want: dedent(`
				cc_library(
				    # why
				    srcs = ["s"],
				    copts = a if b else c,
				)
			`),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := checkIdempotent(t, formatter.Buildtools, []byte(tc.src), filekind.KindBUILD)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tc.want, string(out)); diff != "" {
				t.Fatalf("format mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// Arguments of rules are sorted, so equal conditionals can change places.
func TestCommentedConditionalInSortedArguments(t *testing.T) {
	src := dedent(`
		cc_library(
		    name = "x",
		    deps = f(x = (a  # one
		        if b else c)),
		    copts = f(x = (a  # two
		        if b else c)),
		    data = f(x = (a if b else c)),
		)
	`)
	want := dedent(`
		cc_library(
		    name = "x",
		    copts = f(x = (a  # two
		        if b else c)),
		    data = f(x = (a if b else c)),
		    deps = f(x = (a  # one
		        if b else c)),
		)
	`)
	out, err := checkIdempotent(t, formatter.Buildtools, []byte(src), filekind.KindBUILD)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want, string(out)); diff != "" {
		t.Fatalf("format mismatch (-want +got):\n%s", diff)
	}
}

// Found by a review with random programs. Before, the first and the last were
// refused, and in the second the comment left the dict.
func TestCommentedConditionalReviewCases(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "CRLF in a string",
			src:  "x = (a if b  # one\r\n    else \"\"\"x\r\ny\"\"\")\r\n\r\ny=1\r\n",
			want: "x = (a if b  # one\n    else \"\"\"x\r\ny\"\"\")\n\ny = 1\n",
		},
		{
			name: "dict in a parameter",
			src: dedent(`
				def f(p = {a if b
				     else c  # why
				     : 1}):
				    pass
			`),
			want: dedent(`
				def f(p = {a if b
				     else c  # why
				     : 1}):
				    pass
			`),
		},
		{
			name: "tuple without parentheses",
			src: dedent(`
				x = (a if  # one
				     b else c  # two
				     ), (not  # three
				     d)
			`),
			want: dedent(`
				x = (
				    (
				        a if  # one
				        b else c  # two
				    ),
				    # three
				    (not d),
				)
			`),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			checkFormatted(t, tc.src, tc.want)
		})
	}
}

func checkFormatted(t *testing.T, src, want string) {
	t.Helper()
	for _, kind := range []filekind.Kind{filekind.KindBzl, filekind.KindBUILD, filekind.KindStarlark} {
		out, err := formatter.Buildtools.Format([]byte(src), "test", kind)
		if err != nil {
			t.Errorf("%s: format failed: %v", kind, err)
			continue
		}
		if diff := cmp.Diff(want, string(out)); diff != "" {
			t.Errorf("%s: format mismatch (-want +got):\n%s", kind, diff)
			continue
		}
		again, err := formatter.Buildtools.Format(out, "test", kind)
		if err != nil {
			t.Errorf("%s: second format failed: %v", kind, err)
			continue
		}
		if diff := cmp.Diff(want, string(again)); diff != "" {
			t.Errorf("%s: second format mismatch (-want +got):\n%s", kind, diff)
		}
	}
}

func TestCommentedConditionalKeepsDict(t *testing.T) {
	src := dedent(`
		x = [{a if b
		     else c  # why
		     : 1}, f(a=1), {2:3}]
	`)
	want := dedent(`
		x = [{a if b
		     else c  # why
		     : 1}, f(a = 1), {2: 3}]
	`)
	out, err := formatter.Buildtools.Format([]byte(src), "test", filekind.KindBzl)
	if err != nil {
		t.Fatalf("format failed: %v", err)
	}
	if diff := cmp.Diff(want, string(out)); diff != "" {
		t.Errorf("format mismatch (-want +got):\n%s", diff)
	}
}

func TestCommentedConditionalKeepsNoMoreThanNeeded(t *testing.T) {
	kept := dedent(`
		({a if b
		else c  # why
		: 1})(%s)((1
		if 6
		else
		4)  # end
		if d else g)
	`)
	src := strings.Replace(kept, "%s", "{2==3}", 1)
	want := strings.Replace(kept, "%s", "{2 == 3}", 1)
	out, err := formatter.Buildtools.Format([]byte(src), "test", filekind.KindBzl)
	if err != nil {
		t.Fatalf("format failed: %v", err)
	}
	if diff := cmp.Diff(want, string(out)); diff != "" {
		t.Errorf("format mismatch (-want +got):\n%s", diff)
	}
}

// Upstream drops the no-break space at the end of the comment, so the default way
// cannot keep the comment. The fallback formats the file instead: it lays out files of
// Bazel and only cleans the others.
const unkeepable = "x = a if (\n    b) else c  # d\u00a0\n"

func TestCommentedConditionalFallback(t *testing.T) {
	const cleaned = unkeepable + "\n\ny = 1\n"
	wantBazel := "x = a if (\n    b\n) else c  # d\u00a0\n\ny = 1\n"
	for kind, want := range map[filekind.Kind]string{
		filekind.KindBzl:      wantBazel,
		filekind.KindBUILD:    wantBazel,
		filekind.KindStarlark: cleaned,
	} {
		out, err := checkIdempotent(t, formatter.Buildtools, []byte(unkeepable+"\n\n\n\ny = 1   \n"), kind)
		if err != nil {
			t.Errorf("%s: format failed: %v", kind, err)
			continue
		}
		if diff := cmp.Diff(want, string(out)); diff != "" {
			t.Errorf("%s: format mismatch (-want +got):\n%s", kind, diff)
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
