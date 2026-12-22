package index

import (
	"reflect"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// skyquery has no --dialect: whose file it is changes the kind, and the kind changes
// nothing in the answers. If this fails, skyquery has to follow the project's dialects.
func TestAnswersDoNotDependOnTheDialect(t *testing.T) {
	const source = `"""D."""
load("//a:b.bzl", "x", y = "z")
load("@prelude//:rules.bzl", "x")

package(default_visibility = ["//visibility:public"])

A, (B, C) = 1, (2, [3 if x else 4])
D = [i for i in range(3) if i]

def f(a, *args, b = 1, **kwargs):
    """F."""
    native.cc_library(name = a)

cc_library(name = "x", deps = ["//a/b:b", ":c"] + select({"//c": [":d"]}))
f(
    "y",  # comment
    b = lambda q: q,
)
`
	kinds := []filekind.Kind{filekind.KindBUILD, filekind.KindBUCK, filekind.KindBzl, filekind.KindBzlBuck, filekind.KindStarlark}
	var want *File
	for _, kind := range kinds {
		tree, err := parseFile([]byte(source), "x", kind)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		got := ExtractFile(tree, "x", "")
		if want == nil {
			want = got
			if len(got.Defs) != 1 || len(got.Loads) != 2 || len(got.Calls) < 3 || len(got.Assigns) < 2 {
				t.Fatalf("incomplete: %+v", got)
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want as for %s: %+v", kind, got, kinds[0], want)
		}
	}
}
