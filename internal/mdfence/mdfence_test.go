package mdfence

import "testing"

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
