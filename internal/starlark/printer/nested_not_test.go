package printer_test

import (
	"reflect"
	"testing"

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
			"x = (\n    # one\n    # two\n    # four\n    not\n    # three\n    not\n    # five\n    a in b  # six\n)\n",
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
