package formatter_test

import (
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// Both engines sort arguments and lists in the same files.
func TestEnginesSortArguments(t *testing.T) {
	compact := func(s string) string {
		return strings.NewReplacer(",)", ")", ",]", "]").Replace(strings.Join(strings.Fields(s), ""))
	}
	for _, tc := range []struct{ name, src, sorted string }{
		{"arguments", "foo(b = first(), a = second())\n", "foo(a = second(), b = first())\n"},
		{"arguments with a priority", "foo(deps = first(), name = \"n\")\n", "foo(name = \"n\", deps = first())\n"},
		{"list", "foo(srcs = [\"b\", \"a\"])\n", "foo(srcs = [\"a\", \"b\"])\n"},
	} {
		for _, k := range propertyKinds {
			want := tc.src
			switch k.kind {
			case filekind.KindBUILD, filekind.KindMODULE, filekind.KindWORKSPACE:
				want = tc.sorted
			}
			for _, engine := range []formatter.Engine{formatter.Buildtools, formatter.CST} {
				got, err := engine.Format([]byte(tc.src), k.path, k.kind)
				if err != nil {
					t.Errorf("%s, %s, %s: %v", tc.name, k.kind, engine.Name(), err)
				} else if compact(string(got)) != compact(want) {
					t.Errorf("%s, %s, %s: got\n%swant\n%s", tc.name, k.kind, engine.Name(), got, want)
				}
			}
		}
	}
}

// A .bzl file is not laid out as MODULE.bazel because of the names in it.
func TestEnginesKeepBzlLayout(t *testing.T) {
	const src = "def my_override(a):\n    pass\n\nx = 1\ny = 2\nfoo(a, b)\nz = 3\n"
	for _, engine := range []formatter.Engine{formatter.Buildtools, formatter.CST} {
		if out, err := engine.Format([]byte(src), "x.bzl", filekind.KindBzl); err != nil || string(out) != src {
			t.Errorf("%s: got\n%s (%v)", engine.Name(), out, err)
		}
	}
}

// The other rewrites of the CST engine still apply where it keeps the order.
func TestCSTFormatsWithoutSortingArguments(t *testing.T) {
	const src = `x = 0   ` + `
load(":b.bzl", "d", "c")
load(":a.bzl", 'a')
foo(name = "a_name_that_is_long_enough", deps = second(), args = ["-b", "-a"], visibility = [])
x = 1
# Comment.
y = [
    "b",
    "a"
]
`
	const want = `x = 0

load(":a.bzl", "a")
load(":b.bzl", "c", "d")

foo(name = "a_name_that_is_long_enough", deps = second(), args = ["-b", "-a"], visibility = [])
x = 1

# Comment.
y = [
    "b",
    "a",
]
`
	for _, kind := range []filekind.Kind{filekind.KindBzl, filekind.KindBzlmod, filekind.KindBUCK, filekind.KindBzlBuck} {
		if out, err := formatter.CST.Format([]byte(src), "test", kind); err != nil || string(out) != want {
			t.Errorf("%s: got\n%s (%v)", kind, out, err)
		}
	}
}

// The order check compares what arguments mean, not how numbers and operators
// are written: the printer writes .5 as 0.5 and --2 as -(-2).
func TestEnginesAcceptRespelledArguments(t *testing.T) {
	for _, arg := range []string{".5", ".5e3", "00", "--2", "- -x", "~~x", "+-x", "not -x", "- -.5", ".5e999"} {
		for _, k := range propertyKinds {
			src := []byte("y = f(1, " + arg + ")\n")
			for _, engine := range []formatter.Engine{formatter.Buildtools, formatter.CST} {
				if _, err := engine.Format(src, k.path, k.kind); err != nil {
					t.Errorf("%q, %s, %s: %v", arg, k.kind, engine.Name(), err)
				}
			}
		}
	}
}

// buildifier sorts a list by a "keep sorted" comment that the guard reads
// differently from it. The result must not depend on the run.
func TestBuildtoolsAcceptsSortedListsInArguments(t *testing.T) {
	const src = "f(a = [  # keep sorted\n    [\"b\", \"a\"], [\"d\", \"c\"],\n])\n"
	for range 20 {
		for _, k := range propertyKinds {
			if _, err := formatter.Buildtools.Format([]byte(src), k.path, k.kind); err != nil {
				t.Fatalf("%s: %v", k.kind, err)
			}
		}
	}
}
