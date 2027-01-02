package dedupe

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"github.com/albertocavalcante/sky/internal/starlark/linter/buildtools"
	"github.com/albertocavalcante/sky/internal/starlark/typeinfo"
)

// The cases run both tools, because the match depends on where each one puts
// its position.
func TestMerge(t *testing.T) {
	const (
		bom      = "\ufeff"
		twice    = "load(\"//a:b.bzl\", \"f\")\nload(\"//a:c.bzl\", \"f\")\nf()\n"
		redefine = "A = 1\nA = 2\n"
	)
	for _, tc := range []struct {
		name, file, src string
		rule            string
		check, lint     []string // what each tool reports
		wantCheck       []string // what is left of it
		wantLint        []string
	}{
		// An unused name: the finding stays.
		{"loaded symbol", "a.bzl", "load(\"//a:b.bzl\", \"f\")\n", "load", []string{"1:20 unused"}, []string{"1:20 load"}, nil, []string{"1:20 load"}},
		{"loaded symbol with an alias", "a.bzl", "load(\"//a:b.bzl\", local = \"f\")\n", "load", []string{"1:19 unused"}, []string{"1:19 load"}, nil, []string{"1:19 load"}},
		{"local variable", "a.bzl", "def f():\n    x = 1\n", "unused-variable", []string{"2:5 unused"}, []string{"2:5 unused-variable"}, nil, []string{"2:5 unused-variable"}},
		{"after non-ASCII text", "a.bzl", "def f():\n    print(\"é😀\"); x = 1\n", "unused-variable", []string{"2:18 unused"}, []string{"2:18 unused-variable"}, nil, []string{"2:18 unused-variable"}},
		{"after a byte order mark", "a.bzl", bom + "load(\"//a:b.bzl\", \"f\")\n", "load", []string{"1:21 unused"}, []string{"1:21 load"}, nil, []string{"1:21 load"}},
		{"two names on one line", "a.bzl", "def f():\n    x = 1; y = 2\n", "unused-variable", []string{"2:5 unused", "2:12 unused"}, []string{"2:5 unused-variable", "2:12 unused-variable"}, nil, []string{"2:5 unused-variable", "2:12 unused-variable"}},
		{"rule is off", "a.bzl", "def f():\n    x = 1\n", "load", []string{"2:5 unused"}, nil, []string{"2:5 unused"}, nil},

		// A name that is bound twice: the error stays.
		{"global set twice", "a.bzl", redefine, "redefined-variable", []string{"2:1 resolve-error"}, []string{"2:1 redefined-variable"}, []string{"2:1 resolve-error"}, nil},
		{"global set twice where the host allows it", "BUILD", redefine, "redefined-variable", nil, []string{"2:1 redefined-variable"}, nil, []string{"2:1 redefined-variable"}},
		{"name loaded twice", "a.bzl", twice, "load", []string{"2:20 resolve-error"}, []string{"2:20 load"}, []string{"2:20 resolve-error"}, nil},
		{"name loaded twice and unused", "a.bzl", strings.TrimSuffix(twice, "f()\n"), "load", []string{"2:20 resolve-error"}, []string{"1:20 load", "2:20 load"}, []string{"2:20 resolve-error"}, []string{"1:20 load"}},

		{"name loaded twice by one statement", "BUILD", "load(\"//a:b.bzl\", \"f\", f = \"g\")\nf()\n", "load", []string{"1:24 resolve-error"}, []string{"1:24 load"}, []string{"1:24 resolve-error"}, nil},

		// An operation that fails and that skylint gives advice about: the advice stays.
		{"loop over a string", "a.bzl", "def f():\n    for _ in \"é\":\n        pass\n", "string-iteration", []string{"2:14 type-error"}, []string{"2:14 string-iteration"}, nil, []string{"2:14 string-iteration"}},
		{"loop over a string, rule is off", "a.bzl", "def f():\n    for _ in \"a\":\n        pass\n", "load", []string{"2:14 type-error"}, nil, []string{"2:14 type-error"}, nil},
		{"sum of dictionaries", "a.bzl", "A = {1: 2} + {}\n", "dict-concatenation", []string{"1:5 type-error"}, []string{"1:5 dict-concatenation"}, nil, []string{"1:5 dict-concatenation"}},
		{"loop over a depset", "a.bzl", "def f():\n    for _ in depset([1]):\n        pass\n", "depset-iteration", []string{"2:14 type-error"}, []string{"2:14 depset-iteration"}, nil, []string{"2:14 depset-iteration"}},
		{"member of a depset", "a.bzl", "A = 1 in depset([1])\n", "depset-iteration", []string{"1:5 type-error"}, []string{"1:10 depset-iteration"}, []string{"1:5 type-error"}, []string{"1:10 depset-iteration"}},
		{"sum of depsets", "a.bzl", "A = depset([1]) + depset([2])\n", "depset-union", []string{"1:5 type-error"}, []string{"1:5 depset-union"}, nil, []string{"1:5 depset-union"}},
		{"union of depsets", "a.bzl", "A = depset([1]) | depset([2])\n", "depset-union", []string{"1:5 type-error"}, []string{"1:5 depset-union"}, nil, []string{"1:5 depset-union"}},
		{"sum of depsets in place", "a.bzl", "def f():\n    d = depset([1])\n    d += depset([2])\n", "depset-union", []string{"3:5 type-error"}, []string{"3:5 depset-union"}, nil, []string{"3:5 depset-union"}},
		{"loop over a depset, rule is off", "a.bzl", "def f():\n    for _ in depset([1]):\n        pass\n", "load", []string{"2:14 type-error"}, nil, []string{"2:14 type-error"}, nil},

		// Two problems at one place: both stay.
		{"difference of depsets in a loop", "a.bzl", "def f():\n    for _ in depset([1]) - depset([2]):\n        pass\n", "depset-iteration", []string{"2:14 type-error"}, []string{"2:14 depset-iteration"}, []string{"2:14 type-error"}, []string{"2:14 depset-iteration"}},
		{"sum of a string and a number in a loop", "a.bzl", "def f():\n    for _ in \"a\" + 1:\n        pass\n", "string-iteration", []string{"2:14 type-error"}, []string{"2:14 string-iteration"}, []string{"2:14 type-error"}, []string{"2:14 string-iteration"}},
		{"other operator at a sum of dictionaries", "a.bzl", "A = {} - 1 + 2\n", "dict-concatenation", []string{"1:5 type-error"}, []string{"1:5 dict-concatenation"}, []string{"1:5 type-error"}, []string{"1:5 dict-concatenation"}},
		{"sum of a number and a dictionary", "a.bzl", "A = 1 + {}\n", "dict-concatenation", []string{"1:5 type-error"}, []string{"1:5 dict-concatenation"}, []string{"1:5 type-error"}, []string{"1:5 dict-concatenation"}},
		{"other advice about a global set twice", "a.bzl", "A = [1]\nA += [2]\n", "list-append", []string{"2:1 resolve-error"}, []string{"2:1 list-append"}, []string{"2:1 resolve-error"}, []string{"2:1 list-append"}},
		{"private name that is also unused", "a.bzl", "load(\"//a:b.bzl\", \"_f\")\n", "load", []string{"1:20 resolve-error"}, []string{"1:20 load"}, []string{"1:20 resolve-error"}, []string{"1:20 load"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := linter.NewRegistry()
			if err := registry.Register(buildtools.AllRules()...); err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(registry.Disable("all"), registry.Enable(tc.rule)); err != nil {
				t.Fatal(err)
			}
			findings, err := linter.NewDriver(registry).RunContent(tc.file, []byte(tc.src))
			if err != nil {
				t.Fatal(err)
			}
			// buildtools reports the variables of a function in a random order.
			slices.SortFunc(findings, func(a, b linter.Finding) int {
				return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Column, b.Column))
			})
			kind := filekind.KindBzl
			if tc.file == "BUILD" {
				kind = filekind.KindBUILD
			}
			env, _ := predeclared.Provider{}.Environment("bazel", kind)
			opts := checker.OptionsFor(predeclared.Provider{}, "bazel", kind)
			diagnostics, err := checker.New(opts).CheckFile(tc.file, []byte(tc.src))
			if err != nil {
				t.Fatal(err)
			}
			diagnostics, err = typeinfo.Parse([]byte(tc.src), env).AddCheck(t.Context(), tc.file, []byte(tc.src), diagnostics)
			if err != nil {
				t.Fatal(err)
			}
			leftDiagnostics, leftFindings := Merge(diagnostics, findings)
			for _, c := range []struct {
				what      string
				got, want []string
			}{
				{"skycheck reports", places(diagnostics), tc.check},
				{"skylint reports", findingPlaces(findings), tc.lint},
				{"left of skycheck", places(leftDiagnostics), tc.wantCheck},
				{"left of skylint", findingPlaces(leftFindings), tc.wantLint},
			} {
				if !slices.Equal(c.got, c.want) {
					t.Errorf("%s: %q, want %q", c.what, c.got, c.want)
				}
			}
		})
	}
}

func findingPlaces(findings []linter.Finding) []string {
	var out []string
	for _, f := range findings {
		out = append(out, fmt.Sprintf("%d:%d %s", f.Line, f.Column, f.Rule))
	}
	return out
}

func places(diagnostics []checker.Diagnostic) []string {
	var out []string
	for _, d := range diagnostics {
		out = append(out, fmt.Sprintf("%d:%d %s", d.Pos.Line, d.Pos.Col, d.Code))
	}
	return out
}
