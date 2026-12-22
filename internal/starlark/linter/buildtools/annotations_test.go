package buildtools

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bazel-contrib/buildtools/v10/build"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/annotation"
	"github.com/albertocavalcante/sky/internal/starlark/annotation/annotationtest"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

// quoted returns the first quoted name in the message of each finding of a rule.
func quoted(t *testing.T, d *linter.Driver, src, rule string) []string {
	t.Helper()
	findings, err := d.RunContent("f.bzl", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range findings {
		if f.Rule == rule {
			names = append(names, strings.Split(f.Message, `"`)[1])
		}
	}
	slices.Sort(names)
	return names
}

func TestChecksSeeAnnotations(t *testing.T) {
	d := allRulesDriver(t)
	for _, tc := range []struct {
		rule, src string
		want      []string
	}{
		{"load", "load(\":a.bzl\", \"A\", \"B\", \"C\", \"D\", \"E\")\n\ndef f(x: A | None) -> B.T:\n    y: typing.Callable[[C], D] = x\n    return y\n", []string{"E"}},
		{"load", "load(\":a.bzl\", \"A\", \"B\", \"C\", \"D\")\n\ndef f(x: g(A), y: B if 1 else 2):\n    return cast(C, x), y\n", []string{"D"}},
		{"unused-variable", "_A = record()\n_B = 1\n\ndef f(x: list[_A | None]):\n    return x\n", []string{"_B"}},
		{"unused-variable", "def f():\n    x: int = 1\n    y: int = 1\n    return y\n", []string{"x"}},
		{"uninitialized", "def f(c):\n    if c:\n        x = 1\n        print(x)\n    x: int = 2\n    return x\n", nil},
		{"uninitialized", "def f(c):\n    if c:\n        x: int = 1\n    return x\n", []string{"x"}},
		{"redefined-variable", "x: int = 1\nx: int = 2\n", []string{"x"}},
	} {
		if got := quoted(t, d, tc.src, tc.rule); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %q, want %q in\n%s", tc.rule, got, tc.want, tc.src)
		}
	}
}

// The next rule must see the types again.
func TestChecksRestoreTheTree(t *testing.T) {
	f, err := build.ParseBzl("f.bzl", []byte("_A = 1\n\ndef f():\n    x: list[_A] = 1\n    return x\n"))
	if err != nil {
		t.Fatal(err)
	}
	before := string(build.FormatWithoutRewriting(f))
	for _, name := range []string{"load", "unused-variable", "uninitialized", "redefined-variable", "ctx-args"} {
		buildtoolsCheck(name, nil)(f)
		if after := string(build.FormatWithoutRewriting(f)); after != before {
			t.Fatalf("%s changed the file:\n%s", name, after)
		}
	}
}

func TestFixSeesTypeOfAnnotatedArgs(t *testing.T) {
	const src = "def _impl(ctx):\n    args: T = ctx.actions.args()\n    args.add(ctx.files.srcs, join_with = \",\")\n"
	fixes := fixesOf(t, allRulesDriver(t), "f.bzl", src, "ctx-args")
	if len(fixes) != 1 || fixes[0] == nil {
		t.Fatalf("got %v, want one fix", fixes)
	}
	if got, want := applyOne(src, fixes[0]), strings.Replace(src, "args.add(", "args.add_joined(", 1); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// An annotated assignment to a name counts as a new meaning of it.
func TestFixSeesAnnotatedRebinding(t *testing.T) {
	const src = "def f():\n    return PACKAGE_NAME\n\nnative: int = 1\n"
	if fixes := fixesOf(t, allRulesDriver(t), "f.bzl", src, "package-name"); len(fixes) != 1 || fixes[0] != nil {
		t.Errorf("got %v, want one finding without a fix", fixes)
	}
}

func TestFixKeepsLoadsOfTypes(t *testing.T) {
	t.Parallel()
	registry := linter.NewRegistry()
	if err := registry.Register(AllRules()...); err != nil {
		t.Fatal(err)
	}
	if err := registry.Enable("load"); err != nil {
		t.Fatal(err)
	}
	d := linter.NewDriver(registry)
	opts := &syntax.FileOptions{}
	for seed := range uint64(120) {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			t.Parallel()
			prog := annotationtest.New(seed, annotationtest.Options{Comments: true})
			if got := quoted(t, d, prog.Source, "load"); !slices.Equal(got, prog.UnusedLoads) {
				t.Fatalf("seed %d: unused %q, want %q\n%s", seed, got, prog.UnusedLoads, prog.Source)
			}
			fixed, _ := fixPass(t, d, "f.bzl", prog.Source)
			if got := quoted(t, d, fixed, "load"); len(got) != 0 {
				t.Fatalf("seed %d: still unused: %q\n%s", seed, got, fixed)
			}
			f, err := annotation.Parse(opts, "f.bzl", []byte(fixed), 0, annotation.Buck2)
			if err != nil {
				t.Fatalf("seed %d: %v\n%s", seed, err, fixed)
			}
			var types, loaded []string
			for _, typ := range f.Types {
				types = append(types, annotationtest.Dump(typ))
			}
			for _, stmt := range f.Stmts {
				if load, ok := stmt.(*syntax.LoadStmt); ok {
					for _, id := range load.To {
						loaded = append(loaded, id.Name)
					}
				}
			}
			slices.Sort(loaded)
			if !slices.Equal(types, prog.Types) || !slices.Equal(loaded, prog.UsedLoads) {
				t.Fatalf("seed %d: loads %q, want %q; types %q\n%s", seed, loaded, prog.UsedLoads, types, fixed)
			}
		})
	}
}

// buildtools before 10.3.0 could not read any of these files.
func TestLintNewTypeSyntax(t *testing.T) {
	d := allRulesDriver(t)
	for _, src := range []string{
		"type A = B | None\n",
		"type A[T] = B[T]\n",
		"W: list[B]\n",
		"def f[T](x: T) -> B:\n    return x\n",
		"def f(x: Callable[..., B]):\n    return x\n",
	} {
		if got := quoted(t, d, "load(\":a.bzl\", \"B\", \"C\")\n\n"+src, "load"); !slices.Equal(got, []string{"C"}) {
			t.Errorf("unused loads %q, want C only, in\n%s", got, src)
		}
	}
}
