package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/albertocavalcante/sky/internal/protocol"
)

// dedent trims a leading newline and strips common leading tab indentation
// from raw multi-line Starlark snippets so test cases read like real files.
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

// cursorAt removes the '@' marker from marked and returns the code and the
// marker's position, with a UTF-16 column.
func cursorAt(t *testing.T, marked string) (string, uint32, uint32) {
	t.Helper()
	marked = dedent(marked)
	idx := strings.Index(marked, "@")
	if idx < 0 || strings.Count(marked, "@") != 1 {
		t.Fatalf("want exactly one @ cursor marker in %q", marked)
	}
	line := strings.Count(marked[:idx], "\n")
	char := utf16Len(marked[strings.LastIndex(marked[:idx], "\n")+1 : idx])
	return marked[:idx] + marked[idx+1:], uint32(line), uint32(char)
}

// scopeCase renames the binding under the cursor ('@') in code to newName.
// The rename must produce exactly want, or be refused with a message
// containing refuse.
type scopeCase struct {
	name    string
	code    string
	newName string
	want    string
	refuse  string
}

// bindingScopeCases is the scoping matrix shared by the rename and
// references tests.
var bindingScopeCases = []scopeCase{
	// Loads (bug 4): an unaliased symbol gains an alias; the exported
	// name inside the string is never edited.
	{
		name:    "unaliased load gains an alias",
		newName: "bar",
		code: `
			load("//x:y.bzl", "foo")
			@foo(1)
		`,
		want: `
			load("//x:y.bzl", bar = "foo")
			bar(1)
		`,
	},
	{
		name:    "cursor on the unaliased load string",
		newName: "bar",
		code: `
			load("//x:y.bzl", "@foo")
			foo(1)
		`,
		want: `
			load("//x:y.bzl", bar = "foo")
			bar(1)
		`,
	},
	{
		name:    "single-quoted load string",
		newName: "bar",
		code: `
			load(':y.bzl', 'foo')
			@foo(1)
		`,
		want: `
			load(':y.bzl', bar = 'foo')
			bar(1)
		`,
	},
	{
		name:    "triple-quoted load string",
		newName: "bar",
		code: `
			load(":y.bzl", """foo""")
			@foo(1)
		`,
		want: `
			load(":y.bzl", bar = """foo""")
			bar(1)
		`,
	},
	{
		name:    "other symbols of the load are untouched",
		newName: "c",
		code: `
			load(":y.bzl", "a", "b")
			@a(b)
		`,
		want: `
			load(":y.bzl", c = "a", "b")
			c(b)
		`,
	},
	{
		name:    "aliased load renames the alias",
		newName: "bar",
		code: `
			load(":y.bzl", f = "foo")
			@f(1)
		`,
		want: `
			load(":y.bzl", bar = "foo")
			bar(1)
		`,
	},
	{
		name:    "load shadowed by a parameter",
		newName: "bar",
		code: `
			load(":y.bzl", "foo")
			def g(foo):
			    return foo
			@foo(g(1))
		`,
		want: `
			load(":y.bzl", bar = "foo")
			def g(foo):
			    return foo
			bar(g(1))
		`,
	},
	{
		name:    "raw load string is refused",
		newName: "bar",
		code: `
			load(":y.bzl", r"foo")
			@foo(1)
		`,
		refuse: "not a plain string",
	},
	{
		name:    "escaped load string is refused",
		newName: "bar",
		code: `
			load(":y.bzl", "fo\x6f")
			@foo(1)
		`,
		refuse: "not a plain string",
	},
	{
		name:    "exported name of an aliased load is refused",
		newName: "bar",
		code: `
			load(":y.bzl", f = "@foo")
			f(1)
		`,
		refuse: "cursor",
	},

	// Function scope (bug 5): locals, globals and parameters with the
	// same name are distinct bindings.
	{
		name:    "function local leaves the global",
		newName: "y",
		code: `
			x = 1
			def f():
			    @x = 2
			    return x
			r = (f(), x)
		`,
		want: `
			x = 1
			def f():
			    y = 2
			    return y
			r = (f(), x)
		`,
	},
	{
		name:    "global leaves the function local",
		newName: "y",
		code: `
			@x = 1
			def f():
			    x = 2
			    return x
			r = (f(), x)
		`,
		want: `
			y = 1
			def f():
			    x = 2
			    return x
			r = (f(), y)
		`,
	},
	{
		name:    "a later assignment makes a name local to the whole def",
		newName: "y",
		code: `
			x = 1
			def f(c):
			    if c:
			        x = 2
			        return x
			    return 0
			r = (f(True), @x)
		`,
		want: `
			y = 1
			def f(c):
			    if c:
			        x = 2
			        return x
			    return 0
			r = (f(True), y)
		`,
	},
	{
		name:    "global rebinding is one binding",
		newName: "y",
		code: `
			x = 1
			def f():
			    return x
			x = 2
			r = @x
		`,
		want: `
			y = 1
			def f():
			    return y
			y = 2
			r = y
		`,
	},
	{
		name:    "loop variable in a def",
		newName: "y",
		code: `
			def f(items):
			    t = 0
			    for @x in items:
			        t += x
			    return t
			x = 3
			r = (f([1, 2]), x)
		`,
		want: `
			def f(items):
			    t = 0
			    for y in items:
			        t += y
			    return t
			x = 3
			r = (f([1, 2]), x)
		`,
	},
	{
		name:    "def name shadowed by a parameter",
		newName: "h",
		code: `
			def @f():
			    return 1
			def g(f):
			    return f
			r = (f(), g(2))
		`,
		want: `
			def h():
			    return 1
			def g(f):
			    return f
			r = (h(), g(2))
		`,
	},

	// Parameters and keyword arguments: only calls that resolve to the
	// function owning the parameter are edited.
	{
		name:    "parameter leaves another def's parameter and its calls",
		newName: "b",
		code: `
			def f(@a):
			    return a
			def g(a):
			    return a * 2
			r = (f(a = 1), g(a = 2), g(3))
		`,
		want: `
			def f(b):
			    return b
			def g(a):
			    return a * 2
			r = (f(b = 1), g(a = 2), g(3))
		`,
	},
	{
		name:    "keyword unpacking into another def does not block",
		newName: "b",
		code: `
			def f(@a, **kw):
			    return a
			def g(a):
			    return a
			d = {"a": 1}
			r = (f(1), g(**d))
		`,
		want: `
			def f(b, **kw):
			    return b
			def g(a):
			    return a
			d = {"a": 1}
			r = (f(1), g(**d))
		`,
	},
	{
		name:    "same-named nested defs are resolved separately",
		newName: "b",
		code: `
			def f():
			    def helper(@a):
			        return a
			    return helper(a = 1)
			def g():
			    def helper(a):
			        return a
			    return helper(a = 2)
			r = (f(), g())
		`,
		want: `
			def f():
			    def helper(b):
			        return b
			    return helper(b = 1)
			def g():
			    def helper(a):
			        return a
			    return helper(a = 2)
			r = (f(), g())
		`,
	},
	{
		name:    "cursor on a keyword label renames the parameter",
		newName: "b",
		code: `
			def f(a):
			    return a
			r = f(@a = 1)
		`,
		want: `
			def f(b):
			    return b
			r = f(b = 1)
		`,
	},
	{
		name:    "recursive keyword call",
		newName: "total",
		code: `
			def f(n, @acc = 0):
			    return acc if n == 0 else f(n - 1, acc = acc + n)
			r = f(3)
		`,
		want: `
			def f(n, total = 0):
			    return total if n == 0 else f(n - 1, total = total + n)
			r = f(3)
		`,
	},
	{
		name:    "keyword label of an unresolvable call is refused",
		newName: "b",
		code: `
			def g(f):
			    return f(@a = 1)
		`,
		refuse: "keyword argument",
	},
	{
		name:    "keyword label of a foreign call is refused",
		newName: "label",
		code: `
			native.rule(@name = 1)
		`,
		refuse: "keyword argument",
	},
	{
		name:    "keyword label the callee does not declare is refused",
		newName: "c",
		code: `
			def f(b):
			    return b
			r = f(@a = 1)
		`,
		refuse: "keyword argument",
	},
	{
		name:    "typed parameter",
		newName: "y",
		code: `
			x = 1
			def f(@x: int = 2):
			    return x
			r = (f(), x)
		`,
		want: `
			x = 1
			def f(y: int = 2):
			    return y
			r = (f(), x)
		`,
	},
	{
		name:    "name used in an annotation is refused",
		newName: "U",
		code: `
			@T = 1
			def f(x: T):
			    return x
		`,
		refuse: "annotation",
	},
	{
		name:    "new name used in a return annotation is refused",
		newName: "T",
		code: `
			def f(@x) -> T:
			    return x
		`,
		refuse: "annotation",
	},
	{
		name:    "global next to a typed parameter",
		newName: "y",
		code: `
			@x = 1
			def f(x: int = 2):
			    return x
			r = (f(), x)
		`,
		want: `
			y = 1
			def f(x: int = 2):
			    return x
			r = (f(), y)
		`,
	},

	// Closures and nested functions.
	{
		name:    "enclosing local follows into the closure",
		newName: "y",
		code: `
			x = 10
			def outer():
			    @x = 1
			    def inner():
			        return x + 1
			    return inner()
			r = (outer(), x)
		`,
		want: `
			x = 10
			def outer():
			    y = 1
			    def inner():
			        return y + 1
			    return inner()
			r = (outer(), x)
		`,
	},
	{
		name:    "free use in the closure resolves to the enclosing local",
		newName: "y",
		code: `
			x = 10
			def outer():
			    x = 1
			    def inner():
			        return @x + 1
			    return inner()
			r = (outer(), x)
		`,
		want: `
			x = 10
			def outer():
			    y = 1
			    def inner():
			        return y + 1
			    return inner()
			r = (outer(), x)
		`,
	},
	{
		name:    "outer parameter leaves the inner parameter",
		newName: "y",
		code: `
			def outer(@x):
			    def inner(x):
			        return x
			    return inner(x = x) + x
			r = outer(1)
		`,
		want: `
			def outer(y):
			    def inner(x):
			        return x
			    return inner(x = y) + y
			r = outer(1)
		`,
	},
	{
		name:    "inner parameter renames only calls to inner",
		newName: "y",
		code: `
			def outer(x):
			    def inner(@x):
			        return x
			    return inner(x = x) + x
			r = outer(1)
		`,
		want: `
			def outer(x):
			    def inner(y):
			        return y
			    return inner(y = x) + x
			r = outer(1)
		`,
	},
	{
		name:    "default value is the enclosing binding",
		newName: "y",
		code: `
			@x = 1
			def f(x = x):
			    return x
			r = f()
		`,
		want: `
			y = 1
			def f(x = y):
			    return x
			r = f()
		`,
	},
	{
		name:    "parameter leaves the default that names the global",
		newName: "z",
		code: `
			x = 1
			def f(@x = x):
			    return x
			r = f()
		`,
		want: `
			x = 1
			def f(z = x):
			    return z
			r = f()
		`,
	},
	{
		name:    "parameter named like its function",
		newName: "g",
		code: `
			def f(@f):
			    return f
			r = f(1)
		`,
		want: `
			def f(g):
			    return g
			r = f(1)
		`,
	},

	// Comprehensions and lambdas.
	{
		name:    "comprehension variable",
		newName: "y",
		code: `
			x = [1, 2]
			r = [@x for x in x]
		`,
		want: `
			x = [1, 2]
			r = [y for y in x]
		`,
	},
	{
		name:    "first comprehension iterable is the enclosing binding",
		newName: "y",
		code: `
			x = [1, 2]
			r = [x for x in @x]
		`,
		want: `
			y = [1, 2]
			r = [x for x in y]
		`,
	},
	{
		name:    "comprehension inside a def keeps the parameter",
		newName: "n",
		code: `
			def f(@i):
			    return [i * 2 for i in range(i)]
			r = f(3)
		`,
		want: `
			def f(n):
			    return [i * 2 for i in range(n)]
			r = f(3)
		`,
	},
	{
		name:    "global leaves a lambda parameter",
		newName: "y",
		code: `
			x = 5
			f = lambda x: x + 1
			r = (f(1), @x)
		`,
		want: `
			y = 5
			f = lambda x: x + 1
			r = (f(1), y)
		`,
	},
	{
		name:    "lambda parameter leaves the global",
		newName: "y",
		code: `
			x = 5
			f = lambda @x: x + 1
			r = (f(1), x)
		`,
		want: `
			x = 5
			f = lambda y: y + 1
			r = (f(1), x)
		`,
	},
	{
		name:    "lambda closes over a def local",
		newName: "m",
		code: `
			k = 10
			def f():
			    @k = 2
			    g = lambda v: v * k
			    return g(3)
			r = (f(), k)
		`,
		want: `
			k = 10
			def f():
			    m = 2
			    g = lambda v: v * m
			    return g(3)
			r = (f(), k)
		`,
	},
	{
		name:    "immediately called lambda renames its label",
		newName: "b",
		code: `
			r = (lambda @a: a)(a = 1)
		`,
		want: `
			r = (lambda b: b)(b = 1)
		`,
	},
	{
		name:    "lambda called through a variable is refused",
		newName: "b",
		code: `
			f = lambda @a: a
			r = f(a = 1)
		`,
		refuse: "cannot be resolved",
	},

	// Builtins and names this file does not define.
	{
		name:    "parameter shadowing a builtin",
		newName: "n",
		code: `
			def f(@len):
			    return len
			r = (f(1), len([1]))
		`,
		want: `
			def f(n):
			    return n
			r = (f(1), len([1]))
		`,
	},
	{
		name:    "builtin is refused",
		newName: "n",
		code: `
			r = @len([1])
		`,
		refuse: "not defined in this file",
	},
	{
		name:    "undefined global is refused",
		newName: "n",
		code: `
			r = @foo(1)
		`,
		refuse: "not defined in this file",
	},
	{
		name:    "attribute name is refused",
		newName: "y",
		code: `
			x = 1
			r = x.@x
		`,
		refuse: "cursor",
	},
	{
		name:    "string is refused",
		newName: "y",
		code: `
			x = 1
			r = "@x"
		`,
		refuse: "cursor",
	},

	// Capture is judged for the renamed binding only.
	{
		name:    "capture ignores another function's names",
		newName: "y",
		code: `
			def f(@x):
			    return x
			def g(x, y):
			    return x + y
			r = (f(1), g(1, 2))
		`,
		want: `
			def f(y):
			    return y
			def g(x, y):
			    return x + y
			r = (f(1), g(1, 2))
		`,
	},
	{
		name:    "capture of a free global is refused",
		newName: "y",
		code: `
			y = 5
			def f(@x):
			    return x + y
		`,
		refuse: "already",
	},
	{
		name:    "capture across a closure is refused",
		newName: "y",
		code: `
			def outer():
			    @x = 1
			    def inner():
			        y = 2
			        return x + y
			    return inner()
			r = outer()
		`,
		refuse: "already",
	},
	{
		name:    "closure binding the new name without using the old one",
		newName: "y",
		code: `
			def outer():
			    @x = 1
			    def inner(y):
			        return y
			    return inner(x)
			r = outer()
		`,
		want: `
			def outer():
			    y = 1
			    def inner(y):
			        return y
			    return inner(y)
			r = outer()
		`,
	},

	// Text encodings and layouts.
	{
		name:    "CRLF line endings",
		newName: "y",
		code:    "x = 1\r\ndef f():\r\n    @x = 2\r\n    return x\r\nr = (f(), x)\r\n",
		want:    "x = 1\r\ndef f():\r\n    y = 2\r\n    return y\r\nr = (f(), x)\r\n",
	},
	{
		name:    "non-ASCII text before the name",
		newName: "y",
		code:    "s = \"\U0001F600\u00e9\"; @x = 1\nr = (s, x)\n",
		want:    "s = \"\U0001F600\u00e9\"; y = 1\nr = (s, y)\n",
	},
	{
		name:    "non-ASCII text before an unaliased load",
		newName: "bar",
		code:    "load(\":\u00e9\U0001F600.bzl\", \"foo\")\n@foo(1)\n",
		want:    "load(\":\u00e9\U0001F600.bzl\", bar = \"foo\")\nbar(1)\n",
	},
	{
		name:    "multi-line load with comments",
		newName: "bar",
		code: `
			load(
			    ":y.bzl",
			    # the symbol
			    "foo",  # trailing
			    "baz",
			)
			@foo(baz)
		`,
		want: `
			load(
			    ":y.bzl",
			    # the symbol
			    bar = "foo",  # trailing
			    "baz",
			)
			bar(baz)
		`,
	},
	{
		name:    "same symbol loaded twice",
		newName: "bar",
		code: `
			load(":a.bzl", "foo")
			load(":b.bzl", "foo")
			@foo()
		`,
		want: `
			load(":a.bzl", bar = "foo")
			load(":b.bzl", bar = "foo")
			bar()
		`,
	},

	// Parameter forms and binding statements.
	{
		name:    "keyword-only parameter",
		newName: "b",
		code: `
			def f(*, @a):
			    return a
			r = f(a = 1)
		`,
		want: `
			def f(*, b):
			    return b
			r = f(b = 1)
		`,
	},
	{
		name:    "*args parameter",
		newName: "xs",
		code: `
			def f(*@args):
			    return len(args)
			r = f(1, 2)
		`,
		want: `
			def f(*xs):
			    return len(xs)
			r = f(1, 2)
		`,
	},
	{
		name:    "**kwargs parameter keeps call labels",
		newName: "kw",
		code: `
			def f(**@kwargs):
			    return kwargs
			r = f(kwargs = 1)
		`,
		want: `
			def f(**kw):
			    return kw
			r = f(kwargs = 1)
		`,
	},
	{
		name:    "augmented assignment is the same local",
		newName: "u",
		code: `
			def f():
			    @t = 1
			    t += 2
			    return t
			t = 0
			r = (f(), t)
		`,
		want: `
			def f():
			    u = 1
			    u += 2
			    return u
			t = 0
			r = (f(), t)
		`,
	},
	{
		name:    "nested comprehension variable",
		newName: "y",
		code: `
			x = [[1], [2]]
			r = [[@x for x in row] for row in x]
		`,
		want: `
			x = [[1], [2]]
			r = [[y for y in row] for row in x]
		`,
	},
	{
		name:    "global used by the outer comprehension iterable",
		newName: "y",
		code: `
			@x = [[1], [2]]
			r = [[x for x in row] for row in x]
		`,
		want: `
			y = [[1], [2]]
			r = [[x for x in row] for row in y]
		`,
	},

	// A function used as a value can be called through an attribute.
	{
		name:    "function stored in a struct field",
		newName: "b",
		code: `
			def f(@a):
			    return a
			s = struct(f = f)
			r = s.f(a = 1)
		`,
		refuse: "used as a value",
	},
	{
		name:    "function passed as a call argument",
		newName: "b",
		code: `
			def f(@a):
			    return a
			s = wrap(f)
			r = s.g(a = 1)
		`,
		refuse: "used as a value",
	},
	{
		name:    "function stored in a list",
		newName: "b",
		code: `
			def f(@a):
			    return a
			fs = [f]
			r = o.m(fs).g(a = 1)
		`,
		refuse: "used as a value",
	},
	{
		name:    "function stored in a dict",
		newName: "b",
		code: `
			def f(@a):
			    return a
			d = {"k": f}
			r = d.get("k")(a = 1)
		`,
		refuse: "cannot be resolved",
	},
	{
		name:    "function assigned to a variable",
		newName: "b",
		code: `
			def f(@a):
			    return a
			g = f
			h = struct(g = g)
			r = h.g(a = 1)
		`,
		refuse: "used as a value",
	},
	{
		name:    "attribute call of a function never used as a value",
		newName: "b",
		code: `
			def f(@a):
			    return a
			r = f(a = 1)
			def g(ctx):
			    return ctx.actions.run(a = 2)
		`,
		want: `
			def f(b):
			    return b
			r = f(b = 1)
			def g(ctx):
			    return ctx.actions.run(a = 2)
		`,
	},
	{
		name:    "predeclared module call next to a function used as a value",
		newName: "label",
		code: `
			def m(@name):
			    native.genrule(name = name)
			macros = [m]
		`,
		want: `
			def m(label):
			    native.genrule(name = label)
			macros = [m]
		`,
	},
}

// TestRename_BindingScope runs the scoping matrix through rename. An accepted
// rename of a program that runs must also leave its result (global r)
// unchanged.
func TestRename_BindingScope(t *testing.T) {
	for _, tt := range bindingScopeCases {
		t.Run(tt.name, func(t *testing.T) {
			code, line, char := cursorAt(t, tt.code)
			edit, err := doRename(t, code, line, char, tt.newName)
			if tt.refuse != "" {
				if err == nil {
					var after string
					if edit != nil {
						after = applyEdits(t, code, edit.Changes["file:///rename.star"])
					}
					t.Fatalf("rename must be refused; it produced:\n%s", after)
				}
				if re, ok := err.(*ResponseError); !ok || re.Code != CodeRequestFailed {
					t.Errorf("err = %v, want RequestFailed", err)
				}
				if !strings.Contains(err.Error(), tt.refuse) {
					t.Errorf("refusal %q does not mention %q", err, tt.refuse)
				}
				return
			}
			if err != nil {
				t.Fatalf("rename must be accepted: %v", err)
			}
			if edit == nil {
				t.Fatal("no edits")
			}

			got := applyEdits(t, code, edit.Changes["file:///rename.star"])
			want := dedent(tt.want)
			if diff := cmp.Diff(want, got); diff != "" {
				t.Fatalf("rename mismatch (-want +got):\n%s", diff)
			}
			if before := runStar(code); !strings.HasPrefix(before, "error:") {
				if after := runStar(got); after != before {
					t.Errorf("rename changed behavior: before %s, after %s", before, after)
				}
			}
		})
	}
}

// TestReferences_BindingScope checks that references report one binding,
// with the declaration included.
func TestReferences_BindingScope(t *testing.T) {
	tests := []struct {
		name string
		code string
		want []string // line:character of each reference
	}{
		{
			name: "function local",
			code: `
				x = 1
				def f():
				    @x = 2
				    return x
				r = (f(), x)
			`,
			want: []string{"2:4", "3:11"},
		},
		{
			name: "global",
			code: `
				@x = 1
				def f():
				    x = 2
				    return x
				r = (f(), x)
			`,
			want: []string{"0:0", "4:10"},
		},
		{
			name: "parameter",
			code: `
				def f(@a):
				    return a
				def g(a):
				    return a
			`,
			want: []string{"0:6", "1:11"},
		},
		{
			name: "keyword label resolves to the parameter",
			code: `
				def f(a):
				    return a
				def g(a):
				    return a
				r = g(@a = 1)
			`,
			want: []string{"2:6", "3:11", "4:6"},
		},
		{
			name: "labels of resolved calls only",
			code: `
				def f(@a):
				    return a
				r = f(a = 1)
				def h(g):
				    return g(a = 2)
			`,
			want: []string{"0:6", "1:11", "2:6"},
		},
		{
			name: "closure",
			code: `
				def outer():
				    x = 1
				    def inner():
				        return @x
				    return inner
			`,
			want: []string{"1:4", "3:15"},
		},
		{
			name: "comprehension variable",
			code: `
				x = [1]
				r = [@x for x in x]
			`,
			want: []string{"1:5", "1:11"},
		},
		{
			name: "builtin reports its free uses",
			code: `
				def f(len):
				    return len
				r = @len([])
				s = len([])
			`,
			want: []string{"2:4", "3:4"},
		},
		{
			name: "unaliased load",
			code: `
				load(":y.bzl", "foo")
				def g(foo):
				    return foo
				@foo(1)
			`,
			want: []string{"0:16", "3:0"},
		},
		{
			name: "comment",
			code: `
				x = 1
				# @x
			`,
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, line, char := cursorAt(t, tt.code)
			var got []string
			for _, l := range doRefs(t, code, line, char, true) {
				got = append(got, fmt.Sprintf("%d:%d", l.Range.Start.Line, l.Range.Start.Character))
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("references mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// TestPrepareRename_BindingScope checks that prepareRename offers exactly the
// symbols that rename accepts.
func TestPrepareRename_BindingScope(t *testing.T) {
	tests := []struct {
		name string
		code string
		ok   bool
	}{
		{
			name: "parameter shadowing a builtin",
			code: `
				def f(@len):
				    return len
			`,
			ok: true,
		},
		{
			name: "unaliased load",
			code: `
				load(":y.bzl", "foo")
				@foo()
			`,
			ok: true,
		},
		{
			name: "keyword label of a resolved call",
			code: `
				def f(a):
				    return a
				f(@a = 1)
			`,
			ok: true,
		},
		{
			name: "free builtin",
			code: `
				r = @len([])
			`,
			ok: false,
		},
		{
			name: "undefined global",
			code: `
				r = @foo()
			`,
			ok: false,
		},
		{
			name: "comment",
			code: `
				x = 1
				# @x
			`,
			ok: false,
		},
		{
			name: "keyword label of a foreign call",
			code: `
				native.rule(@name = 1)
			`,
			ok: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, line, char := cursorAt(t, tt.code)
			s := NewServer(nil)
			uri := "file:///prepare.star"
			openDoc(s, uri, code)

			params, _ := json.Marshal(protocol.PrepareRenameParams{
				TextDocumentPositionParams: protocol.TextDocumentPositionParams{
					TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
					Position:     protocol.Position{Line: line, Character: char},
				},
			})
			res, err := s.Handle(context.Background(), &Request{
				Method: "textDocument/prepareRename",
				Params: params,
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := res != nil && res != (*protocol.Range)(nil); got != tt.ok {
				t.Errorf("prepareRename offered = %v, want %v (result %+v)", got, tt.ok, res)
			}
		})
	}
}

// TestReferences_MatchRenameEdits checks that references and rename agree:
// for every accepted rename in the matrix, the references (declarations
// included) are exactly the edited spans. An unaliased load is edited by an
// insertion before its string, and referenced by the name inside it.
func TestReferences_MatchRenameEdits(t *testing.T) {
	span := func(r protocol.Range) string {
		return fmt.Sprintf("%d:%d-%d:%d", r.Start.Line, r.Start.Character, r.End.Line, r.End.Character)
	}
	for _, tt := range bindingScopeCases {
		if tt.want == "" {
			continue
		}
		t.Run(tt.name, func(t *testing.T) {
			code, line, char := cursorAt(t, tt.code)
			lines := strings.Split(code, "\n")
			edit, err := doRename(t, code, line, char, tt.newName)
			if err != nil || edit == nil {
				t.Fatalf("rename: edit=%v err=%v", edit, err)
			}

			var edited []string
			for _, e := range edit.Changes["file:///rename.star"] {
				r := e.Range
				if r.Start == r.End { // load alias insertion
					text := lines[r.Start.Line]
					at := utf16ColToByte(text, int(r.Start.Character))
					quotes := len(text[at:]) - len(strings.TrimLeft(text[at:], `"'`))
					name := text[at+quotes:]
					name = name[:strings.IndexAny(name, `"'`)]
					r.Start.Character += uint32(quotes)
					r.End.Character = r.Start.Character + uint32(utf16Len(name))
				}
				edited = append(edited, span(r))
			}

			var refs []string
			for _, l := range doRefs(t, code, line, char, true) {
				refs = append(refs, span(l.Range))
			}
			slices.Sort(edited)
			slices.Sort(refs)
			if diff := cmp.Diff(edited, refs); diff != "" {
				t.Errorf("references differ from rename edits (-edits +refs):\n%s", diff)
			}
		})
	}
}

func TestReferences_AnnotatedParameterIsDeclaration(t *testing.T) {
	tests := []struct {
		name string
		code string
		want []string
	}{
		{
			name: "first annotated parameter",
			code: `
				def f(@x: int, y: int = 2):
				    return x + y
			`,
			want: []string{"1:11"},
		},
		{
			name: "second annotated parameter with default",
			code: `
				def f(x: int, @y: int = 2):
				    return x + y
			`,
			want: []string{"1:15"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, line, char := cursorAt(t, tc.code)
			var got []string
			for _, l := range doRefs(t, code, line, char, false) {
				got = append(got, fmt.Sprintf("%d:%d", l.Range.Start.Line, l.Range.Start.Character))
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("references without declaration mismatch (-want +got):\n%s", diff)
			}
		})
	}
}
