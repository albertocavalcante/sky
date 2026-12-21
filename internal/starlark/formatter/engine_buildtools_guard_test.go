package formatter

import "testing"

func TestPreservesTokensAndTrivia(t *testing.T) {
	for _, tc := range []struct {
		name   string
		before string
		after  string
		want   bool
	}{
		{"spacing and final newline", "x=1", "x = 1\n", true},
		{"literal changed", "x = 1\n", "x = 2\n", false},
		{"scope changed", "if a:\n    x = 1\n    y = 2\n", "if a:\n    x = 1\ny = 2\n", false},
		{"comment changed", "x = 1 # one\n", "x = 1 # two\n", false},
		{"comment moved", "x = (1 # one\n if a else 2)\n", "x = (1 if a # one\n else 2)\n", false},
		{"comment moved onto separate line", "x = (1 # one\n if a else 2)\n", "x = (1\n # one\n if a else 2)\n", false},
		{"comment spacing", "x = 1 # one\n", "x = 1  # one\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := preservesTokensAndTrivia([]byte(tc.before), []byte(tc.after)); got != tc.want {
				t.Fatalf("preservesTokensAndTrivia = %v, want %v", got, tc.want)
			}
		})
	}
}
