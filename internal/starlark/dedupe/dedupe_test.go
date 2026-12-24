package dedupe

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"github.com/albertocavalcante/sky/internal/starlark/linter/buildtools"
)

// The cases run both tools, because the match depends on where each one puts
// its position.
func TestDiagnostics(t *testing.T) {
	const bom = "\ufeff"
	for _, tc := range []struct {
		name, src string
		rule      string
		all, want []string // what skycheck reports, and what is left of it
	}{
		{"loaded symbol", "load(\"//a:b.bzl\", \"f\")\n", "load", []string{"1:20 unused"}, nil},
		{"loaded symbol with an alias", "load(\"//a:b.bzl\", local = \"f\")\n", "load", []string{"1:19 unused"}, nil},
		{"local variable", "def f():\n    x = 1\n", "unused-variable", []string{"2:5 unused"}, nil},
		{"after non-ASCII text", "def f():\n    print(\"é😀\"); x = 1\n", "unused-variable", []string{"2:18 unused"}, nil},
		{"after a byte order mark", bom + "load(\"//a:b.bzl\", \"f\")\n", "load", []string{"1:21 unused"}, nil},
		{"two names on one line", "def f():\n    x = 1; y = 2\n", "unused-variable", []string{"2:5 unused", "2:12 unused"}, nil},
		{"rule is off", "def f():\n    x = 1\n", "load", []string{"2:5 unused"}, []string{"2:5 unused"}},
		{
			"other problem at the place of a load finding",
			"load(\"//a:b.bzl\", \"f\")\nload(\"//a:c.bzl\", \"f\")\nf()\n",
			"load",
			[]string{"2:20 resolve-error"},
			[]string{"2:20 resolve-error"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := linter.NewRegistry()
			if err := registry.Register(buildtools.AllRules()...); err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(registry.Disable("all"), registry.Enable(tc.rule)); err != nil {
				t.Fatal(err)
			}
			findings, err := linter.NewDriver(registry).RunContent("a.bzl", []byte(tc.src))
			if err != nil {
				t.Fatal(err)
			}
			all, err := checker.New(checker.DefaultOptions()).CheckFile("a.bzl", []byte(tc.src))
			if err != nil {
				t.Fatal(err)
			}
			left := Diagnostics(all, findings)
			if got := places(all); !slices.Equal(got, tc.all) {
				t.Errorf("skycheck reports %q, want %q", got, tc.all)
			}
			if got := places(left); !slices.Equal(got, tc.want) {
				t.Errorf("left %q, want %q", got, tc.want)
			}
		})
	}
}

func places(diagnostics []checker.Diagnostic) []string {
	var out []string
	for _, d := range diagnostics {
		out = append(out, fmt.Sprintf("%d:%d %s", d.Pos.Line, d.Pos.Col, d.Code))
	}
	return out
}
