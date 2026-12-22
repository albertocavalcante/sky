package buildtools

import (
	"slices"
	"strings"
	"testing"
)

// A method that changes a list or dict is a use of a variable whose value other
// code can see too.
func TestUnusedVariableWithSharedValue(t *testing.T) {
	d := allRulesDriver(t)
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"item of a dict", "d = b[\"k\"]\nd.append(1)", nil},
		{"with a type", "d: list[int] = b[\"k\"]\nd.append(1)", nil},
		{"result of a call", "d = b.setdefault(\"k\", [])\nd.append(1)", nil},
		{"other name", "d = b\nd.update(x = 1)", nil},
		{"unpacked", "d, _e = b\nd.append(1)", nil},
		{"in a loop", "for x in b:\n    d = b[x]\n    d.append(x)", nil},
		{"in a comprehension", "d = b[\"k\"]\nreturn [d.append(x) for x in b]", nil},
		{"in an inner function", "d = b[\"k\"]\n\ndef g():\n    d.append(1)\n\nreturn g", nil},
		{"shared in one branch", "d = []\nif b:\n    d = b[\"k\"]\nd.append(1)", nil},

		{"new list", "d = []\nd.append(b)", []string{"d"}},
		{"new dict", "d = {\"a\": b}\nd.update(x = 1)", []string{"d"}},
		{"new list from a comprehension", "d = [x for x in b]\nd.append(1)", []string{"d"}},
		{"not changed", "d = b[\"k\"]", []string{"d"}},
		{"another variable changed", "d = b[\"k\"]\ne = b[\"l\"]\ne.append(1)", []string{"d"}},
	} {
		src := "def f(b):\n    " + strings.ReplaceAll(tc.body, "\n", "\n    ") + "\n"
		if got := quoted(t, d, src, "unused-variable"); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %q, want %q in\n%s", tc.name, got, tc.want, src)
		}
	}
}

// Another function with the same name for a shared value takes no finding away.
func TestUnusedVariableInTwoFunctions(t *testing.T) {
	src := "def f():\n    d = []\n    d.append(1)\n\ndef g(b):\n    d = b[1]\n    d.append(1)\n"
	if got := quoted(t, allRulesDriver(t), src, "unused-variable"); !slices.Equal(got, []string{"d"}) {
		t.Errorf("got %q, want one d", got)
	}
}
