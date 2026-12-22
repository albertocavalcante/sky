package printer_test

import (
	"reflect"
	"testing"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/printer"
)

func TestFormatWithoutRewritingNestedNot(t *testing.T) {
	tests := []struct{ name, src, want string }{
		{"membership", "x = not not a in b\n", "x = not not a in b\n"},
		{"three", "x = not not not a % b\n", "x = not not not a % b\n"},
		{"explicit group", "x = not (not a) in b\n", "x = not (not a) in b\n"},
		{"no operator", "x = not not a\n", "x = not not a\n"},
		{
			"comments",
			"x = (\n    # one\n    not  # two\n    # three\n    not  # four\n    # five\n    a in b  # six\n)\n",
			"x = (\n    # one\n    # two\n    # four\n    not not\n    # three\n    # five\n    a in b  # six\n)\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := parse(t, tt.src)
			for range 2 {
				if got := string(printer.FormatWithoutRewriting(f)); got != tt.want {
					t.Errorf("got  %q\nwant %q", got, tt.want)
				}
				if !reflect.DeepEqual(f, parse(t, tt.src)) {
					t.Fatal("printing changed the tree")
				}
			}
		})
	}
}

// Rewriting before the nots are joined would drop the parentheses.
func TestFormatNestedNotKeepsCommentedOperand(t *testing.T) {
	const src = "x = f(\n    k = not\n    # why\n    not (a) + b,\n)\n"
	const want = "x = f(\n    k = not not\n    # why\n    (a) + b,\n)\n"
	if got := string(printer.Format(parse(t, src))); got != want {
		t.Errorf("Format: got %q\nwant %q", got, want)
	}
	f := parse(t, src)
	f.Type = build.TypeDefault
	printer.Rewrite(f)
	if got := string(printer.FormatWithoutRewriting(f)); got != want {
		t.Errorf("Rewrite: got %q\nwant %q", got, want)
	}
}
