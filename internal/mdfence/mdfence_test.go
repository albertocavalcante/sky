package mdfence

import (
	"html"
	"testing"
)

func TestFence(t *testing.T) {
	tests := []struct{ content, want string }{
		{"", "```"},
		{"plain text", "```"},
		{"one ` tick", "```"},
		{"two `` ticks", "```"},
		{"three ``` ticks", "````"},
		{"a ``` b ````` c ``", "``````"},
		{"```\nrun at start and end```", "````"},
	}
	for _, tc := range tests {
		if got := Fence(tc.content); got != tc.want {
			t.Errorf("Fence(%q) = %q, want %q", tc.content, got, tc.want)
		}
	}
}

func TestCodeAndHTMLText(t *testing.T) {
	if got := Code("a`b\nc"); got != "``a`b c``" {
		t.Errorf("Code = %q", got)
	}
	if got := Code("`x`"); got != "`` `x` ``" {
		t.Errorf("Code = %q", got)
	}
	if got := HTMLText("<a>&\n|"); got != "&lt;a&gt;&amp; |" {
		t.Errorf("HTMLText = %q", got)
	}
}

// TestHTMLTextMatchesStdlib pins HTMLText to html.EscapeString, which it
// replaces to keep package html (and its entity tables) out of the binaries.
func TestHTMLTextMatchesStdlib(t *testing.T) {
	for _, in := range []string{"", "plain", `<a href="x">'&'</a>`, "&amp;&lt;", "é<>日本"} {
		if got, want := HTMLText(in), html.EscapeString(in); got != want {
			t.Errorf("HTMLText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCodePreservesSpacesAndEmpty(t *testing.T) {
	for _, tc := range []struct{ in, want string }{{" foo ", "`  foo  `"}, {"", "<code></code>"}, {"   ", "`   `"}} {
		if got := Code(tc.in); got != tc.want {
			t.Errorf("Code(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
