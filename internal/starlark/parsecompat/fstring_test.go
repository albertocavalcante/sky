package parsecompat_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/parsecompat"
)

func TestDiagnoseFStrings(t *testing.T) {
	for src, want := range map[string]int{ // the column on line 2
		"X = 1\nY = f\"a {X}\"\n":                  5,
		"X = 1\nY = [g(fr'''{X[\"a\"]}''')]\n":     8,
		"X = 1\nY = f\"{X[\"a\"]}\"\n":             5,
		"X = 1\nY = cast([str, None], f\"{X}\")\n": 23,
		"X = 1\nY = = f\"a {X}\"\n":                0,
		"X = 1\nY = f\"a {X\"\n":                   0,
		"X = 1\nY = \"a {X}\" \"b\n":               0,
	} {
		_, parseErr := parsecompat.Parse(build.TypeBzl, "a.bzl", []byte(src))
		if parseErr == nil {
			t.Fatalf("%q: buildtools reads it", src)
		}
		err := parsecompat.DiagnoseFStrings("a.bzl", []byte(src), parseErr, parsecompat.Parser(build.TypeBzl))
		var unsupported *parsecompat.UnsupportedError
		if !errors.As(err, &unsupported) {
			if want != 0 || err != parseErr {
				t.Errorf("%q: got %v, want column %d", src, err, want)
			}
			continue
		}
		if unsupported.Line != 2 || unsupported.Column != want || !strings.Contains(err.Error(), "buildtools cannot read f-strings, an extension that is not in the Starlark spec") {
			t.Errorf("%q: got %d:%d %v, want column %d", src, unsupported.Line, unsupported.Column, err, want)
		}
	}
	if err := parsecompat.DiagnoseFStrings("a.bzl", []byte("X = f\"\""), nil, parsecompat.Parser(build.TypeBzl)); err != nil {
		t.Errorf("no error became %v", err)
	}
}
