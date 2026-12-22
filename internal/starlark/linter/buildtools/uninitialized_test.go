package buildtools

import (
	"slices"
	"strings"
	"testing"
)

// The body of a lambda runs later than the code around it, so a name that is
// set after the lambda is not a mistake there (#497).
func TestUninitializedInLambda(t *testing.T) {
	d := allRulesDriver(t)
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"set later", "g = lambda: h\nh = 1\nreturn g()", nil},
		{"set later with a type", "g = lambda: h\nh: int = 1\nreturn g()", nil},
		{"set later in a tuple", "g = lambda: h\n(a, [h]) = c\nreturn g(a)", nil},
		{"set later in a branch", "g = lambda: h\nif c:\n    h = 1\nreturn g()", nil},
		{"set after the branch", "if c:\n    g = lambda: h\nelse:\n    g = c\nh = 1\nreturn g()", nil},
		{"set by a later loop", "g = lambda: h\nfor h in c:\n    print(g())", nil},
		{"calls itself", "h = lambda n: h(n - 1) if n else 0\nreturn h(c)", nil},
		{"nested lambda", "g = lambda: lambda: h\nh = 1\nreturn g()", nil},
		{"default of a lambda in a lambda", "g = lambda: lambda x = h: x\nh = 1\nreturn g()", nil},
		{"comprehension in a lambda", "g = lambda: [h + x for x in h if h]\nh = 1\nreturn g()", nil},
		{"lambda in a comprehension", "g = [lambda: h for _ in c]\nh = 1\nreturn g", nil},
		{"lambda in the default of a def", "def g(x = lambda: h):\n    return x\n\nh = 1\nreturn g", nil},
		{"next round of a loop", "for x in c:\n    if x:\n        h = 1\n    else:\n        c(lambda: h)", nil},
		{"next round after continue", "for x in c:\n    if x:\n        c(lambda: h)\n        continue\n    h = 1", nil},
		{"after break", "for x in c:\n    if x:\n        g = lambda: h\n        break\nh = 1\nreturn h", nil},
		{"loop variable", "for x in c(lambda: x):\n    print(x)", nil},
		{"own parameter", "if c:\n    x = 1\nreturn lambda x = 2: x", nil},

		{"default", "g = lambda x = h: x\nh = 1\nreturn g()", []string{"h"}},
		{"default and body", "g = lambda h = h: h\nh = 1\nreturn g()", []string{"h"}},
		{"default of a def", "def g(x = h):\n    return x\n\nh = 1\nreturn g", []string{"h"}},
		{"no lambda", "g = h\nh = 1\nreturn g", []string{"h"}},
		{"only set before", "if c:\n    h = 1\nreturn lambda: h", []string{"h"}},
		{"only set in the other branch", "if c:\n    g = lambda: h\nelse:\n    h = 1\n    g = h\nreturn g", []string{"h"}},
		{"returned before it is set", "if c:\n    return lambda: h\nh = 1\nreturn h", []string{"h"}},
		{"set after fail", "if c:\n    c(lambda: h)\n    fail()\nh = 1\nreturn h", []string{"h"}},
		{"set after break", "for x in c:\n    if x:\n        c(lambda: h)\n        break\n    h = 1", []string{"h"}},
		{"only changed later", "if c:\n    h = 1\ng = lambda: h\nh += 1\nreturn g", []string{"h", "h"}},
		{"set in another function", "if c:\n    h = 1\ng = lambda: h\n\ndef k():\n    h = 2\n    return h\n\nreturn g, k", []string{"h"}},
	} {
		src := "def f(c):\n    " + strings.ReplaceAll(tc.body, "\n", "\n    ") + "\n"
		if got := quoted(t, d, src, "uninitialized"); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %q, want %q in\n%s", tc.name, got, tc.want, src)
		}
	}
}

// Loops inside loops must not multiply the work.
func TestUninitializedInDeepLoops(t *testing.T) {
	var src strings.Builder
	src.WriteString("def f(c):\n")
	indent := "    "
	for range 60 {
		src.WriteString(indent + "for x in c:\n")
		indent += "    "
	}
	src.WriteString(indent + "c(lambda: h)\n" + indent + "h = 1\n")
	if got := quoted(t, allRulesDriver(t), src.String(), "uninitialized"); got != nil {
		t.Errorf("got %q, want none", got)
	}
}
