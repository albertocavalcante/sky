package treewalk

import (
	"slices"
	"sync"
	"testing"

	"github.com/bazelbuild/buildtools/build"
)

const source = `load(":m.bzl", "foo", bar = "baz")

def f(a, b = [1, 2], *args, **kwargs):
    for x, y in {"k": (1, 2)}.items():
        if x and not y:
            return a[1:2] if b else -a[0]
        elif x:
            pass
    return [lambda z: z for q in args if q]

def g(*, k):
    return foo(k, bar = {1: 2}, *[3])
`

func parse(t testing.TB) *build.File {
	t.Helper()
	file, err := build.ParseBzl("x.bzl", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	return file
}

type visit struct {
	node  build.Expr
	stack []build.Expr
}

func record(file *build.File, walk func(build.Expr, func(build.Expr, []build.Expr))) []visit {
	var visits []visit
	walk(file, func(x build.Expr, stk []build.Expr) {
		visits = append(visits, visit{x, slices.Clone(stk)})
	})
	return visits
}

func TestWalkVisitsWhatBuildWalkVisits(t *testing.T) {
	file := parse(t)
	got, want := record(file, Walk), record(file, build.Walk)
	if !slices.EqualFunc(got, want, func(a, b visit) bool {
		return a.node == b.node && slices.Equal(a.stack, b.stack)
	}) {
		t.Fatalf("visits differ: got %d, want %d", len(got), len(want))
	}
	Walk(nil, func(build.Expr, []build.Expr) { t.Fatal("visited a nil tree") })
}

// Meaningful under -race: build.Walk fails this test.
func TestConcurrentWalksOfOneTree(t *testing.T) {
	file := parse(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { Walk(file, func(build.Expr, []build.Expr) {}) })
	}
	wg.Wait()
}

func BenchmarkWalk(b *testing.B) {
	file := parse(b)
	for name, walk := range map[string]func(build.Expr, func(build.Expr, []build.Expr)){"treewalk": Walk, "build": build.Walk} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				walk(file, func(build.Expr, []build.Expr) {})
			}
		})
	}
}
