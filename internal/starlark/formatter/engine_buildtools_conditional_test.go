package formatter_test

import (
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// The upstream printer moves comments across conditional branches and
// produces output that it changes again on the next formatting pass.
func TestBuildtoolsPreservesMultilineConditionalComments(t *testing.T) {
	src := []byte("x = (\n    1  # one\n    if a  # two\n    else 2  # three\n)\n")
	for _, tc := range propertyKinds {
		t.Run(string(tc.kind), func(t *testing.T) {
			out, err := formatter.Buildtools.Format(src, tc.path, tc.kind)
			if err != nil {
				t.Fatal(err)
			}
			if string(out) != string(src) {
				t.Fatalf("conditional comments changed:\n%s", out)
			}
			again, err := formatter.Buildtools.Format(out, tc.path, tc.kind)
			if err != nil || string(again) != string(out) {
				t.Fatalf("formatting is unstable: %q (%v)", again, err)
			}
		})
	}
}

func TestBuildtoolsPreservesNestedConditionalComments(t *testing.T) {
	const src = "x = (\n    1  # one\n    if a  # two\n    else (\n        2  # inner then\n        if b  # inner condition\n        else 3  # inner else\n    )\n)\n"
	out, err := formatter.Buildtools.Format([]byte(strings.TrimSuffix(src, "\n")), "test.bzl", filekind.KindBzl)
	if err != nil || string(out) != src {
		t.Fatalf("nested conditional: %q (%v)", out, err)
	}
	again, err := formatter.Buildtools.Format(out, "test.bzl", filekind.KindBzl)
	if err != nil || string(again) != string(out) {
		t.Fatalf("formatting is unstable: %q (%v)", again, err)
	}
}

func TestBuildtoolsFormatsUncommentedConditionalNormally(t *testing.T) {
	src := []byte("x=1 if a else 2  # followed by a comment\n")
	out, err := formatter.Buildtools.Format(src, "test.bzl", filekind.KindBzl)
	if err != nil || string(out) != "x = 1 if a else 2  # followed by a comment\n" {
		t.Fatalf("ordinary conditional: %q (%v)", out, err)
	}
}

func TestCommentedConditionalAllowsOtherRewrites(t *testing.T) {
	conditional := "x = (\n    1  # one\n    if a else\n    2\n)\n"
	for _, tc := range []struct{ name, before, want string }{
		{"quote", conditional + "y = 's'\n", conditional + "y = \"s\"\n"},
		{"load", "load(\":b.bzl\", \"z\", \"a\")\n\n" + conditional, "load(\":b.bzl\", \"a\", \"z\")\n\n" + conditional},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := formatter.Buildtools.Format([]byte(tc.before), "test.bzl", filekind.KindBzl)
			if err != nil || string(out) != tc.want {
				t.Fatalf("format = %q, %v; want %q", out, err, tc.want)
			}
			again, err := formatter.Buildtools.Format(out, "test.bzl", filekind.KindBzl)
			if err != nil || string(again) != string(out) {
				t.Fatalf("second format = %q, %v", again, err)
			}
		})
	}
}

// A later conditional without comments must not undo the protection of an
// earlier commented one.
func TestBuildtoolsKeepsCommentedConditionalBeforePlainOne(t *testing.T) {
	const src = "x = (\n    1  # one\n    if a  # two\n    else 2  # three\n)\ny = 1 if b else 2\n"
	out, err := formatter.Buildtools.Format([]byte(src), "test.bzl", filekind.KindBzl)
	if err != nil || string(out) != src {
		t.Fatalf("got %q, %v", out, err)
	}
}
