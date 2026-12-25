package formatter_test

import (
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// A comment at the end of a statement does not hide the comment on the next line, which
// gets a blank line above it. Files such as .scl and .star keep their blank lines in the
// CST engine.
func TestBlankLineBelowTrailingComment(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"above", "def f():\n    x = 1  # behind\n    # above y\n    y = 2\n", "def f():\n    x = 1  # behind\n\n    # above y\n    y = 2\n"},
		{"below", "def f():\n    x = 1  # behind\n    # below x\n\n    y = 2\n", ""},
		{"only behind", "def f():\n    x = 1  # behind\n    y = 2\n", ""},
	} {
		if tc.want == "" {
			tc.want = tc.src
		}
		for _, kind := range []filekind.Kind{
			filekind.KindBUILD, filekind.KindWORKSPACE, filekind.KindMODULE, filekind.KindBzl, filekind.KindBUCK, filekind.KindBzlBuck,
		} {
			for _, engine := range []formatter.Engine{formatter.Buildtools, formatter.CST} {
				got, err := checkIdempotent(t, engine, []byte(tc.src), kind)
				if err != nil || string(got) != tc.want {
					t.Errorf("%s, %s, %s: got\n%s(%v)\nwant\n%s", tc.name, kind, engine.Name(), got, err, tc.want)
				}
			}
		}
	}
}
