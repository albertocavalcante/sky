package buildtools

import (
	"slices"
	"strings"
	"testing"

	"github.com/bazel-contrib/buildtools/v10/build"
)

// A method that changes a list or dict is a use of a variable whose value other
// code can see too.
func TestUnusedVariableWithSharedValue(t *testing.T) {
	d := allRulesDriver(t)
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"item of a dict", "d = b[\"k\"]\nd.append(1)", nil},
		{"with a type", "d: list[int] = b[\"k\"]\nd.append(1)", nil},
		{"result of a call", "d = b.setdefault(\"k\", [])\nd.append(1)", nil},
		{"other name", "d = b\nd.update(x = 1)", nil},
		{"unpacked", "d, _e = b\nd.append(1)", nil},
		{"in a loop", "for x in b:\n    d = b[x]\n    d.append(x)", nil},
		{"in a comprehension", "d = b[\"k\"]\nreturn [d.append(x) for x in b]", nil},
		{"in an inner function", "d = b[\"k\"]\n\ndef g():\n    d.append(1)\n\nreturn g", nil},
		{"shared in one branch", "d = []\nif b:\n    d = b[\"k\"]\nd.append(1)", nil},

		{"parameter", "if x:\n    b = []\nb.append(1)", nil},
		{"parameter of an inner function", "def g(d = None):\n    d = []\n    d.append(1)\n\nreturn [g, b]", nil},

		{"new list", "d = []\nd.append(b)", []string{"d"}},
		{"new dict", "d = {\"a\": b}\nd.update(x = 1)", []string{"d"}},
		{"new list from a comprehension", "d = [x for x in b]\nd.append(1)", []string{"d"}},
		{"not changed", "d = b[\"k\"]", []string{"d"}},
		{"another variable changed", "d = b[\"k\"]\ne = b[\"l\"]\ne.append(1)", []string{"d"}},
		{"non-ident receiver mutated", "d = b[\"k\"]\nb.get(\"l\").append(1)", []string{"d"}},
	} {
		src := "def f(b):\n    " + strings.ReplaceAll(tc.body, "\n", "\n    ") + "\n"
		if got := quoted(t, d, src, "unused-variable"); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %q, want %q in\n%s", tc.name, got, tc.want, src)
		}
	}
}

// Another function with the same name for a shared value takes no finding away.
func TestUnusedVariableInTwoFunctions(t *testing.T) {
	src := "def f():\n    d = []\n    d.append(1)\n\ndef g(b):\n    d = b[1]\n    d.append(1)\n"
	if got := quoted(t, allRulesDriver(t), src, "unused-variable"); !slices.Equal(got, []string{"d"}) {
		t.Errorf("got %q, want one d", got)
	}
}

// Statements outside of functions are looked at together, but not with functions.
func TestUnusedVariableOutsideOfFunctions(t *testing.T) {
	d := allRulesDriver(t)
	for src, want := range map[string][]string{
		"_d = X[\"k\"]\n_d.append(1)\n":                           nil,
		"_d = []\n_d.append(1)\n":                                 {"_d"},
		"_d = []\n_d.append(1)\n\ndef f(_d):\n    _d.append(1)\n": {"_d"},
	} {
		if got := quoted(t, d, src, "unused-variable"); !slices.Equal(got, want) {
			t.Errorf("got %q, want %q in\n%s", got, want, src)
		}
	}
}

func TestRebindsNamesWithTypes(t *testing.T) {
	for src, want := range map[string]bool{
		"type attr = int\n":        true,
		"attr: int\n":              true,
		"attr: int = 1\n":          true,
		"def f(attr: int): pass\n": true,
		"x: attr = 1\n":            false,
		"type A = attr\n":          false,
	} {
		f, err := build.ParseBzl("a.bzl", []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		if got := rebinds(f, map[string]bool{"attr": true}, ""); got != want {
			t.Errorf("rebinds = %v, want %v in %s", got, want, src)
		}
	}
}

// Only the iterable of the first for is evaluated outside the comprehension.
func TestUnusedVariableComprehensionSource(t *testing.T) {
	d := allRulesDriver(t)
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"list", "return [x for x in x]", nil},
		{"dict", "return {x: 1 for x in x}", nil},
		{"attribute", "return [x for x in x.files]", nil},
		{"local", "xs = [x]\nreturn [xs for xs in xs]", nil},
		{"shadowed parameter", "return [x for x in [1]]", []string{"x"}},
		{"later iterable", "return [y for x in [[1]] for y in x]", []string{"x"}},
		{"nested", "return [x for x in [x for x in x]]", nil},
		{"lambda parameter", "return lambda x: [x for x in x]", []string{"x"}},
		{"keyword", "return [x for x in g(x = [1])]", []string{"x"}},
	} {
		src := "def f(x):\n    " + strings.ReplaceAll(tc.body, "\n", "\n    ") + "\n"
		if got := quoted(t, d, src, "unused-variable"); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %q, want %q in\n%s", tc.name, got, tc.want, src)
		}
	}
}

func TestUnusedVariableRestoresComprehensions(t *testing.T) {
	const src = "def f(xs):\n    return [x for x in [xs for xs in xs]]\n"
	f, err := build.ParseBzl("a.bzl", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	before := string(build.FormatWithoutRewriting(f))
	check := buildtoolsCheck("unused-variable", nil)
	for range 2 {
		if got := check(f); len(got) != 0 {
			t.Fatalf("unexpected findings: %v", got)
		}
		if after := string(build.FormatWithoutRewriting(f)); after != before {
			t.Fatalf("check changed the tree: got %q, want %q", after, before)
		}
	}
}
