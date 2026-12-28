package linter

import (
	"maps"
	"strings"
	"testing"

	"github.com/bazel-contrib/buildtools/v10/build"
)

// nodeSpans skips most calls of Span. It must find what a call per node finds.
func TestNodeSpansAgreesWithSpan(t *testing.T) {
	src := strings.Join([]string{
		"x = (a +",
		"    b * c -",
		"    d.e(f)[g][h:i]) if (j",
		"    ) else not (",
		"    k) if l else -m",
		"def f(a, b = [",
		"        1]):",
		"    if a:",
		"        return",
		"    elif b:",
		"        x = {",
		"            a: b for a in b}",
		"    elif a:",
		"        pass",
		"    else:",
		"        for i in a:",
		"            g = lambda: (i,",
		"                i)",
		"",
	}, "\n")
	file, err := build.ParseBzl("a.bzl", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	want := make(map[int]int)
	build.Walk(file, func(expr build.Expr, _ []build.Expr) {
		start, end := expr.Span()
		if end.Line > want[start.Line] {
			want[start.Line] = end.Line
		}
	})
	if got := nodeSpans(file); !maps.Equal(got, want) {
		t.Errorf("nodeSpans = %v, want %v", got, want)
	}
}
