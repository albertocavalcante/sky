package formatter_test

import (
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// The check of the operand of not reads escapes that only Buck2 accepts, as in
// prelude/rust/build.bzl. The new escapes mean the same there.
func TestFormatBuck2EscapesAndNot(t *testing.T) {
	const src = "X = ['\\d', '\\x85', \"\\377\"]\nY = not  X\n"
	const want = "X = [\"\\\\d\", \"\\205\", \"\\377\"]\nY = not X\n"
	out, err := formatter.Buildtools.Format([]byte(src), "f.bzl", filekind.KindBzl)
	if err != nil || string(out) != want {
		t.Errorf("got %v\n%s", err, out)
	}
	again, err := formatter.Buildtools.Format(out, "f.bzl", filekind.KindBzl)
	if err != nil || string(again) != string(out) {
		t.Errorf("second run: got %v\n%s", err, again)
	}
}
