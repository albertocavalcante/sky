package lintrules

import (
	"errors"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

func TestCartesianExpansion(t *testing.T) {
	const pairs = "[x+y for x in range(3) for y in range(4)]"
	for _, tc := range []struct {
		name, src, want string
	}{
		{"pairs", pairs, "3 × 4 = 12"},
		{"host shebang", "#!/usr/bin/env lucicfg\n" + pairs, ""},
		{"suppressed", pairs + "  # skylint: disable=cartesian-expansion", ""},
		{"filter", pairs[:len(pairs)-1] + " if x == y]", "final filter"},
		{"empty", "[x for x in range(0) for y in range(999)]", ""},
		{"maximum", "[x for x in range(999999999) for y in range(999999999)]", "999999998000000001"},
		{"too long", "[x for x in range(1000000000) for y in range(2)]", ""},
		{"nondecimal", "[x for x in range(0x20) for y in range(2)]", ""},
		{"negative", "[x for x in range(-99) for y in range(2)]", ""},
		{"multiple args", "[x for x in range(1, 99) for y in range(2)]", ""},
		{"dependent", "[x for x in range(12) for y in range(x)]", ""},
		{"early filter", "[x for x in range(3) if x for y in range(4)]", ""},
		{"extra loop", "[x for x in range(3) for y in range(4) for z in range(5)]", ""},
		{"dictionary", "{x:y for x in range(3) for y in range(4)}", ""},
		{"bare range", "range(9999999)", ""},
		{"parameter", "def f(range):\n    return " + pairs, ""},
		{"load", "load(\"m.star\", \"range\")\nx = " + pairs, ""},
		{"loop binding", "[y for range in range(3) for y in range(4)]", ""},
		{"local binding", "def f():\n    range = g\n    return " + pairs, ""},
		{"attribute", "[x for x in obj.range(3) for y in range(4)]", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			findings := lint(t, predeclared.Provider{}, 10, tc.src)
			if tc.want == "" && len(findings) == 0 {
				return
			}
			if tc.want == "" || len(findings) != 1 || !strings.Contains(findings[0].Message, tc.want) {
				t.Fatalf("got %v, want %q", findings, tc.want)
			}
		})
	}
}

type customHost struct{ standard bool }

func (h customHost) Environment(string, filekind.Kind) (builtins.Environment, bool) {
	return builtins.Environment{StandardRange: h.standard}, true
}

func TestHostAndThreshold(t *testing.T) {
	const src = "[x for x in range(3) for y in range(4)]"
	for _, tc := range []struct {
		host  builtins.EnvironmentProvider
		limit uint64
		want  int
	}{
		{nil, 10, 0}, {customHost{}, 10, 0}, {customHost{true}, 10, 1}, {customHost{true}, 12, 0}, {customHost{true}, 13, 0},
	} {
		if got := lint(t, tc.host, tc.limit, src); len(got) != tc.want {
			t.Errorf("%+v: %v", tc, got)
		}
	}
}

func lint(t *testing.T, host builtins.EnvironmentProvider, limit uint64, src string) []linter.Finding {
	t.Helper()
	reg := linter.NewRegistry()
	if err := reg.Register(cartesianExpansion(host, limit)); err != nil {
		t.Fatal(err)
	}
	if err := reg.Enable("cartesian-expansion"); err != nil {
		t.Fatal(err)
	}
	findings, err := linter.NewDriver(reg).RunContent("test.star", []byte(src+"\n"))
	if err != nil {
		t.Fatal(err)
	}
	return findings
}

func TestUncertainRangeHost(t *testing.T) {
	reg := linter.NewRegistry()
	if err := reg.Register(cartesianExpansion(predeclared.Provider{}, 10)); err != nil {
		t.Fatal(err)
	}
	if err := reg.Enable("cartesian-expansion"); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{nil, errors.New("host unavailable")} {
		cls := classifier.ClassifierFunc(func(string) (classifier.Classification, error) {
			return classifier.Classification{Dialect: "bazel", FileKind: filekind.KindBzl, Unsure: true}, err
		})
		got, runErr := linter.NewDriverWithClassifier(reg, cls).RunContent("test.bzl", []byte("x = [x for x in range(3) for y in range(4)]\n"))
		if runErr != nil || len(got) != 0 {
			t.Errorf("classification error %v: %v, %v", err, got, runErr)
		}
	}
}
