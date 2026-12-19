package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
)

// cursorAt removes the '@' marker from marked and returns the code and the
// marker's position, with a UTF-16 column.
func cursorAt(t *testing.T, marked string) (string, uint32, uint32) {
	t.Helper()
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
		name: "unaliased load gains an alias", newName: "bar",
		code: "load(\"//x:y.bzl\", \"foo\")\n@foo(1)\n",
		want: "load(\"//x:y.bzl\", bar = \"foo\")\nbar(1)\n",
	},
	{
		name: "cursor on the unaliased load string", newName: "bar",
		code: "load(\"//x:y.bzl\", \"@foo\")\nfoo(1)\n",
		want: "load(\"//x:y.bzl\", bar = \"foo\")\nbar(1)\n",
	},
	{
		name: "single-quoted load string", newName: "bar",
		code: "load(':y.bzl', 'foo')\n@foo(1)\n",
		want: "load(':y.bzl', bar = 'foo')\nbar(1)\n",
	},
	{
		name: "triple-quoted load string", newName: "bar",
		code: "load(\":y.bzl\", \"\"\"foo\"\"\")\n@foo(1)\n",
		want: "load(\":y.bzl\", bar = \"\"\"foo\"\"\")\nbar(1)\n",
	},
	{
		name: "other symbols of the load are untouched", newName: "c",
		code: "load(\":y.bzl\", \"a\", \"b\")\n@a(b)\n",
		want: "load(\":y.bzl\", c = \"a\", \"b\")\nc(b)\n",
	},
	{
		name: "aliased load renames the alias", newName: "bar",
		code: "load(\":y.bzl\", f = \"foo\")\n@f(1)\n",
		want: "load(\":y.bzl\", bar = \"foo\")\nbar(1)\n",
	},
	{
		name: "load shadowed by a parameter", newName: "bar",
		code: "load(\":y.bzl\", \"foo\")\ndef g(foo):\n    return foo\n@foo(g(1))\n",
		want: "load(\":y.bzl\", bar = \"foo\")\ndef g(foo):\n    return foo\nbar(g(1))\n",
	},
	{
		name: "raw load string is refused", newName: "bar",
		code:   "load(\":y.bzl\", r\"foo\")\n@foo(1)\n",
		refuse: "not a plain string",
	},
	{
		name: "escaped load string is refused", newName: "bar",
		code:   "load(\":y.bzl\", \"fo\\x6f\")\n@foo(1)\n",
		refuse: "not a plain string",
	},
	{
		name: "exported name of an aliased load is refused", newName: "bar",
		code:   "load(\":y.bzl\", f = \"@foo\")\nf(1)\n",
		refuse: "cursor",
	},

	// Function scope (bug 5): locals, globals and parameters with the
	// same name are distinct bindings.
	{
		name: "function local leaves the global", newName: "y",
		code: "x = 1\ndef f():\n    @x = 2\n    return x\nr = (f(), x)\n",
		want: "x = 1\ndef f():\n    y = 2\n    return y\nr = (f(), x)\n",
	},
	{
		name: "global leaves the function local", newName: "y",
		code: "@x = 1\ndef f():\n    x = 2\n    return x\nr = (f(), x)\n",
		want: "y = 1\ndef f():\n    x = 2\n    return x\nr = (f(), y)\n",
	},
	{
		name: "a later assignment makes a name local to the whole def", newName: "y",
		code: "x = 1\ndef f(c):\n    if c:\n        x = 2\n        return x\n    return 0\nr = (f(True), @x)\n",
		want: "y = 1\ndef f(c):\n    if c:\n        x = 2\n        return x\n    return 0\nr = (f(True), y)\n",
	},
	{
		name: "global rebinding is one binding", newName: "y",
		code: "x = 1\ndef f():\n    return x\nx = 2\nr = @x\n",
		want: "y = 1\ndef f():\n    return y\ny = 2\nr = y\n",
	},
	{
		name: "loop variable in a def", newName: "y",
		code: "def f(items):\n    t = 0\n    for @x in items:\n        t += x\n    return t\nx = 3\nr = (f([1, 2]), x)\n",
		want: "def f(items):\n    t = 0\n    for y in items:\n        t += y\n    return t\nx = 3\nr = (f([1, 2]), x)\n",
	},
	{
		name: "def name shadowed by a parameter", newName: "h",
		code: "def @f():\n    return 1\ndef g(f):\n    return f\nr = (f(), g(2))\n",
		want: "def h():\n    return 1\ndef g(f):\n    return f\nr = (h(), g(2))\n",
	},

	// Parameters and keyword arguments: only calls that resolve to the
	// function owning the parameter are edited.
	{
		name: "parameter leaves another def's parameter and its calls", newName: "b",
		code: "def f(@a):\n    return a\ndef g(a):\n    return a * 2\nr = (f(a = 1), g(a = 2), g(3))\n",
		want: "def f(b):\n    return b\ndef g(a):\n    return a * 2\nr = (f(b = 1), g(a = 2), g(3))\n",
	},
	{
		name: "keyword unpacking into another def does not block", newName: "b",
		code: "def f(@a, **kw):\n    return a\ndef g(a):\n    return a\nd = {\"a\": 1}\nr = (f(1), g(**d))\n",
		want: "def f(b, **kw):\n    return b\ndef g(a):\n    return a\nd = {\"a\": 1}\nr = (f(1), g(**d))\n",
	},
	{
		name: "same-named nested defs are resolved separately", newName: "b",
		code: "def f():\n    def helper(@a):\n        return a\n    return helper(a = 1)\ndef g():\n    def helper(a):\n        return a\n    return helper(a = 2)\nr = (f(), g())\n",
		want: "def f():\n    def helper(b):\n        return b\n    return helper(b = 1)\ndef g():\n    def helper(a):\n        return a\n    return helper(a = 2)\nr = (f(), g())\n",
	},
	{
		name: "cursor on a keyword label renames the parameter", newName: "b",
		code: "def f(a):\n    return a\nr = f(@a = 1)\n",
		want: "def f(b):\n    return b\nr = f(b = 1)\n",
	},
	{
		name: "recursive keyword call", newName: "total",
		code: "def f(n, @acc = 0):\n    return acc if n == 0 else f(n - 1, acc = acc + n)\nr = f(3)\n",
		want: "def f(n, total = 0):\n    return total if n == 0 else f(n - 1, total = total + n)\nr = f(3)\n",
	},
	{
		name: "keyword label of an unresolvable call is refused", newName: "b",
		code:   "def g(f):\n    return f(@a = 1)\n",
		refuse: "keyword argument",
	},
	{
		name: "keyword label of a foreign call is refused", newName: "label",
		code:   "native.rule(@name = 1)\n",
		refuse: "keyword argument",
	},
	{
		name: "keyword label the callee does not declare is refused", newName: "c",
		code:   "def f(b):\n    return b\nr = f(@a = 1)\n",
		refuse: "keyword argument",
	},
	{
		name: "typed parameter", newName: "y",
		code: "x = 1\ndef f(@x: int = 2):\n    return x\nr = (f(), x)\n",
		want: "x = 1\ndef f(y: int = 2):\n    return y\nr = (f(), x)\n",
	},
	{
		name: "name used in an annotation is refused", newName: "U",
		code:   "@T = 1\ndef f(x: T):\n    return x\n",
		refuse: "annotation",
	},
	{
		name: "new name used in a return annotation is refused", newName: "T",
		code:   "def f(@x) -> T:\n    return x\n",
		refuse: "annotation",
	},
	{
		name: "global next to a typed parameter", newName: "y",
		code: "@x = 1\ndef f(x: int = 2):\n    return x\nr = (f(), x)\n",
		want: "y = 1\ndef f(x: int = 2):\n    return x\nr = (f(), y)\n",
	},

	// Closures and nested functions.
	{
		name: "enclosing local follows into the closure", newName: "y",
		code: "x = 10\ndef outer():\n    @x = 1\n    def inner():\n        return x + 1\n    return inner()\nr = (outer(), x)\n",
		want: "x = 10\ndef outer():\n    y = 1\n    def inner():\n        return y + 1\n    return inner()\nr = (outer(), x)\n",
	},
	{
		name: "free use in the closure resolves to the enclosing local", newName: "y",
		code: "x = 10\ndef outer():\n    x = 1\n    def inner():\n        return @x + 1\n    return inner()\nr = (outer(), x)\n",
		want: "x = 10\ndef outer():\n    y = 1\n    def inner():\n        return y + 1\n    return inner()\nr = (outer(), x)\n",
	},
	{
		name: "outer parameter leaves the inner parameter", newName: "y",
		code: "def outer(@x):\n    def inner(x):\n        return x\n    return inner(x = x) + x\nr = outer(1)\n",
		want: "def outer(y):\n    def inner(x):\n        return x\n    return inner(x = y) + y\nr = outer(1)\n",
	},
	{
		name: "inner parameter renames only calls to inner", newName: "y",
		code: "def outer(x):\n    def inner(@x):\n        return x\n    return inner(x = x) + x\nr = outer(1)\n",
		want: "def outer(x):\n    def inner(y):\n        return y\n    return inner(y = x) + x\nr = outer(1)\n",
	},

	{
		name: "default value is the enclosing binding", newName: "y",
		code: "@x = 1\ndef f(x = x):\n    return x\nr = f()\n",
		want: "y = 1\ndef f(x = y):\n    return x\nr = f()\n",
	},
	{
		name: "parameter leaves the default that names the global", newName: "z",
		code: "x = 1\ndef f(@x = x):\n    return x\nr = f()\n",
		want: "x = 1\ndef f(z = x):\n    return z\nr = f()\n",
	},
	{
		name: "parameter named like its function", newName: "g",
		code: "def f(@f):\n    return f\nr = f(1)\n",
		want: "def f(g):\n    return g\nr = f(1)\n",
	},

	// Comprehensions and lambdas.
	{
		name: "comprehension variable", newName: "y",
		code: "x = [1, 2]\nr = [@x for x in x]\n",
		want: "x = [1, 2]\nr = [y for y in x]\n",
	},
	{
		name: "first comprehension iterable is the enclosing binding", newName: "y",
		code: "x = [1, 2]\nr = [x for x in @x]\n",
		want: "y = [1, 2]\nr = [x for x in y]\n",
	},
	{
		name: "comprehension inside a def keeps the parameter", newName: "n",
		code: "def f(@i):\n    return [i * 2 for i in range(i)]\nr = f(3)\n",
		want: "def f(n):\n    return [i * 2 for i in range(n)]\nr = f(3)\n",
	},
	{
		name: "global leaves a lambda parameter", newName: "y",
		code: "x = 5\nf = lambda x: x + 1\nr = (f(1), @x)\n",
		want: "y = 5\nf = lambda x: x + 1\nr = (f(1), y)\n",
	},
	{
		name: "lambda parameter leaves the global", newName: "y",
		code: "x = 5\nf = lambda @x: x + 1\nr = (f(1), x)\n",
		want: "x = 5\nf = lambda y: y + 1\nr = (f(1), x)\n",
	},
	{
		name: "lambda closes over a def local", newName: "m",
		code: "k = 10\ndef f():\n    @k = 2\n    g = lambda v: v * k\n    return g(3)\nr = (f(), k)\n",
		want: "k = 10\ndef f():\n    m = 2\n    g = lambda v: v * m\n    return g(3)\nr = (f(), k)\n",
	},
	{
		name: "immediately called lambda renames its label", newName: "b",
		code: "r = (lambda @a: a)(a = 1)\n",
		want: "r = (lambda b: b)(b = 1)\n",
	},
	{
		name: "lambda called through a variable is refused", newName: "b",
		code:   "f = lambda @a: a\nr = f(a = 1)\n",
		refuse: "cannot be resolved",
	},

	// Builtins and names this file does not define.
	{
		name: "parameter shadowing a builtin", newName: "n",
		code: "def f(@len):\n    return len\nr = (f(1), len([1]))\n",
		want: "def f(n):\n    return n\nr = (f(1), len([1]))\n",
	},
	{
		name: "builtin is refused", newName: "n",
		code:   "r = @len([1])\n",
		refuse: "not defined in this file",
	},
	{
		name: "undefined global is refused", newName: "n",
		code:   "r = @foo(1)\n",
		refuse: "not defined in this file",
	},
	{
		name: "attribute name is refused", newName: "y",
		code:   "x = 1\nr = x.@x\n",
		refuse: "cursor",
	},
	{
		name: "string is refused", newName: "y",
		code:   "x = 1\nr = \"@x\"\n",
		refuse: "cursor",
	},

	// Capture is judged for the renamed binding only.
	{
		name: "capture ignores another function's names", newName: "y",
		code: "def f(@x):\n    return x\ndef g(x, y):\n    return x + y\nr = (f(1), g(1, 2))\n",
		want: "def f(y):\n    return y\ndef g(x, y):\n    return x + y\nr = (f(1), g(1, 2))\n",
	},
	{
		name: "capture of a free global is refused", newName: "y",
		code:   "y = 5\ndef f(@x):\n    return x + y\n",
		refuse: "already",
	},
	{
		name: "capture across a closure is refused", newName: "y",
		code:   "def outer():\n    @x = 1\n    def inner():\n        y = 2\n        return x + y\n    return inner()\nr = outer()\n",
		refuse: "already",
	},
	{
		name: "closure binding the new name without using the old one", newName: "y",
		code: "def outer():\n    @x = 1\n    def inner(y):\n        return y\n    return inner(x)\nr = outer()\n",
		want: "def outer():\n    y = 1\n    def inner(y):\n        return y\n    return inner(y)\nr = outer()\n",
	},

	// Text encodings and layouts.
	{
		name: "CRLF line endings", newName: "y",
		code: "x = 1\r\ndef f():\r\n    @x = 2\r\n    return x\r\nr = (f(), x)\r\n",
		want: "x = 1\r\ndef f():\r\n    y = 2\r\n    return y\r\nr = (f(), x)\r\n",
	},
	{
		name: "non-ASCII text before the name", newName: "y",
		code: "s = \"\U0001F600\u00e9\"; @x = 1\nr = (s, x)\n",
		want: "s = \"\U0001F600\u00e9\"; y = 1\nr = (s, y)\n",
	},
	{
		name: "non-ASCII text before an unaliased load", newName: "bar",
		code: "load(\":\u00e9\U0001F600.bzl\", \"foo\")\n@foo(1)\n",
		want: "load(\":\u00e9\U0001F600.bzl\", bar = \"foo\")\nbar(1)\n",
	},
	{
		name: "multi-line load with comments", newName: "bar",
		code: "load(\n    \":y.bzl\",\n    # the symbol\n    \"foo\",  # trailing\n    \"baz\",\n)\n@foo(baz)\n",
		want: "load(\n    \":y.bzl\",\n    # the symbol\n    bar = \"foo\",  # trailing\n    \"baz\",\n)\nbar(baz)\n",
	},
	{
		name: "same symbol loaded twice", newName: "bar",
		code: "load(\":a.bzl\", \"foo\")\nload(\":b.bzl\", \"foo\")\n@foo()\n",
		want: "load(\":a.bzl\", bar = \"foo\")\nload(\":b.bzl\", bar = \"foo\")\nbar()\n",
	},

	// Parameter forms and binding statements.
	{
		name: "keyword-only parameter", newName: "b",
		code: "def f(*, @a):\n    return a\nr = f(a = 1)\n",
		want: "def f(*, b):\n    return b\nr = f(b = 1)\n",
	},
	{
		name: "*args parameter", newName: "xs",
		code: "def f(*@args):\n    return len(args)\nr = f(1, 2)\n",
		want: "def f(*xs):\n    return len(xs)\nr = f(1, 2)\n",
	},
	{
		name: "**kwargs parameter keeps call labels", newName: "kw",
		code: "def f(**@kwargs):\n    return kwargs\nr = f(kwargs = 1)\n",
		want: "def f(**kw):\n    return kw\nr = f(kwargs = 1)\n",
	},
	{
		name: "augmented assignment is the same local", newName: "u",
		code: "def f():\n    @t = 1\n    t += 2\n    return t\nt = 0\nr = (f(), t)\n",
		want: "def f():\n    u = 1\n    u += 2\n    return u\nt = 0\nr = (f(), t)\n",
	},
	{
		name: "nested comprehension variable", newName: "y",
		code: "x = [[1], [2]]\nr = [[@x for x in row] for row in x]\n",
		want: "x = [[1], [2]]\nr = [[y for y in row] for row in x]\n",
	},
	{
		name: "global used by the outer comprehension iterable", newName: "y",
		code: "@x = [[1], [2]]\nr = [[x for x in row] for row in x]\n",
		want: "y = [[1], [2]]\nr = [[x for x in row] for row in y]\n",
	},

	// A function used as a value can be called through an attribute.
	{
		name: "function stored in a struct field", newName: "b",
		code:   "def f(@a):\n    return a\ns = struct(f = f)\nr = s.f(a = 1)\n",
		refuse: "used as a value",
	},
	{
		name: "function passed as a call argument", newName: "b",
		code:   "def f(@a):\n    return a\ns = wrap(f)\nr = s.g(a = 1)\n",
		refuse: "used as a value",
	},
	{
		name: "function stored in a list", newName: "b",
		code:   "def f(@a):\n    return a\nfs = [f]\nr = o.m(fs).g(a = 1)\n",
		refuse: "used as a value",
	},
	{
		name: "function stored in a dict", newName: "b",
		code:   "def f(@a):\n    return a\nd = {\"k\": f}\nr = d.get(\"k\")(a = 1)\n",
		refuse: "cannot be resolved",
	},
	{
		name: "function assigned to a variable", newName: "b",
		code:   "def f(@a):\n    return a\ng = f\nh = struct(g = g)\nr = h.g(a = 1)\n",
		refuse: "used as a value",
	},
	{
		name: "attribute call of a function never used as a value", newName: "b",
		code: "def f(@a):\n    return a\nr = f(a = 1)\ndef g(ctx):\n    return ctx.actions.run(a = 2)\n",
		want: "def f(b):\n    return b\nr = f(b = 1)\ndef g(ctx):\n    return ctx.actions.run(a = 2)\n",
	},
	{
		name: "predeclared module call next to a function used as a value", newName: "label",
		code: "def m(@name):\n    native.genrule(name = name)\nmacros = [m]\n",
		want: "def m(label):\n    native.genrule(name = label)\nmacros = [m]\n",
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
			if got != tt.want {
				t.Fatalf("rename produced\n%s\nwant\n%s", got, tt.want)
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
		{"function local", "x = 1\ndef f():\n    @x = 2\n    return x\nr = (f(), x)\n", []string{"2:4", "3:11"}},
		{"global", "@x = 1\ndef f():\n    x = 2\n    return x\nr = (f(), x)\n", []string{"0:0", "4:10"}},
		{"parameter", "def f(@a):\n    return a\ndef g(a):\n    return a\n", []string{"0:6", "1:11"}},
		{"keyword label resolves to the parameter", "def f(a):\n    return a\ndef g(a):\n    return a\nr = g(@a = 1)\n", []string{"2:6", "3:11", "4:6"}},
		{"labels of resolved calls only", "def f(@a):\n    return a\nr = f(a = 1)\ndef h(g):\n    return g(a = 2)\n", []string{"0:6", "1:11", "2:6"}},
		{"closure", "def outer():\n    x = 1\n    def inner():\n        return @x\n    return inner\n", []string{"1:4", "3:15"}},
		{"comprehension variable", "x = [1]\nr = [@x for x in x]\n", []string{"1:5", "1:11"}},
		{"builtin reports its free uses", "def f(len):\n    return len\nr = @len([])\ns = len([])\n", []string{"2:4", "3:4"}},
		{"unaliased load", "load(\":y.bzl\", \"foo\")\ndef g(foo):\n    return foo\n@foo(1)\n", []string{"0:16", "3:0"}},
		{"comment", "x = 1\n# @x\n", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, line, char := cursorAt(t, tt.code)
			var got []string
			for _, l := range doRefs(t, code, line, char, true) {
				got = append(got, fmt.Sprintf("%d:%d", l.Range.Start.Line, l.Range.Start.Character))
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("references = %v, want %v", got, tt.want)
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
		{"parameter shadowing a builtin", "def f(@len):\n    return len\n", true},
		{"unaliased load", "load(\":y.bzl\", \"foo\")\n@foo()\n", true},
		{"keyword label of a resolved call", "def f(a):\n    return a\nf(@a = 1)\n", true},
		{"free builtin", "r = @len([])\n", false},
		{"undefined global", "r = @foo()\n", false},
		{"comment", "x = 1\n# @x\n", false},
		{"keyword label of a foreign call", "native.rule(@name = 1)\n", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, line, char := cursorAt(t, tt.code)
			s := NewServer(nil)
			uri := "file:///prepare.star"
			openDoc(s, uri, code)
			params, _ := json.Marshal(protocol.PrepareRenameParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
				Position:     protocol.Position{Line: line, Character: char},
			}})
			res, err := s.Handle(context.Background(), &Request{Method: "textDocument/prepareRename", Params: params})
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
			if !slices.Equal(refs, edited) {
				t.Errorf("references %v differ from rename edits %v", refs, edited)
			}
		})
	}
}

func TestReferences_AnnotatedParameterIsDeclaration(t *testing.T) {
	code, line, char := cursorAt(t, "def f(@x: int, y: int = 2):\n    return x + y\n")
	var got []string
	for _, l := range doRefs(t, code, line, char, false) {
		got = append(got, fmt.Sprintf("%d:%d", l.Range.Start.Line, l.Range.Start.Character))
	}
	if want := []string{"1:11"}; !slices.Equal(got, want) {
		t.Errorf("references without declaration = %v, want %v", got, want)
	}
	code, line, char = cursorAt(t, "def f(x: int, @y: int = 2):\n    return x + y\n")
	got = got[:0]
	for _, l := range doRefs(t, code, line, char, false) {
		got = append(got, fmt.Sprintf("%d:%d", l.Range.Start.Line, l.Range.Start.Character))
	}
	if want := []string{"1:15"}; !slices.Equal(got, want) {
		t.Errorf("references without declaration = %v, want %v", got, want)
	}
}
