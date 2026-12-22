package formatter_test

import (
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// Buildifier sorts the lists given to visibility() in .bzl files since 10.x, whoever
// defines the function. Only Bazel has it as a builtin whose order means nothing.
func TestVisibilityOrder(t *testing.T) {
	const src = "x = visibility([\"b\", \"a\", \"b\"])\n"
	const sorted = "x = visibility([\"a\", \"b\"])\n"
	for _, tc := range []struct {
		path string
		kind filekind.Kind
		want string
	}{
		{"x.bzl", filekind.KindBzl, sorted},
		{"x.bzl", filekind.KindBzlBuck, src},
		{"x.bxl", filekind.KindBzlBuck, src},
		{"BUCK", filekind.KindBUCK, "x = visibility([\n    \"b\",\n    \"a\",\n    \"b\",\n])\n"},
		{"x.bzl", filekind.KindStarlark, src},
		{"x.star", filekind.KindStarlark, src},
		{"Tiltfile", filekind.KindStarlark, src},
	} {
		got, err := formatter.Buildtools.Format([]byte(src), tc.path, tc.kind)
		if err != nil {
			t.Errorf("%s as %s: %v", tc.path, tc.kind, err)
		} else if string(got) != tc.want {
			t.Errorf("%s as %s: got %q, want %q", tc.path, tc.kind, got, tc.want)
		}
	}
}
