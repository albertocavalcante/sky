package linter

import "testing"

func TestLoadLines(t *testing.T) {
	tests := []struct {
		name string
		text string
		want int
	}{
		{name: "empty", text: "", want: 0},
		{name: "single load", text: `load(":a.bzl", "a")`, want: 1},
		{name: "spaces before paren", text: `load   (":a.bzl", "a")`, want: 1},
		{name: "tabs and spaces before paren", text: "load\t \t(\":a.bzl\", \"a\")", want: 1},
		{name: "multiple loads across lines", text: "x = 1\nload(\":a.bzl\", \"a\")\nload\t(\":b.bzl\", \"b\")\n", want: 2},
		{name: "crlf lines", text: "x = 1\r\nload(\":a.bzl\", \"a\")\r\nload (\":b.bzl\", \"b\")\r\n", want: 2},
		{name: "bare cr does not start line", text: "x = 1\rload(\":a.bzl\", \"a\")", want: 0},
		{name: "cr between load and paren", text: "load\r(\":a.bzl\", \"a\")", want: 0},
		{name: "newline between load and paren", text: "load\n(\":a.bzl\", \"a\")", want: 0},
		{name: "vertical tab and form feed between load and paren", text: "load\v(\":a\")\nload\f(\":b\")", want: 0},
		{name: "nbsp between load and paren", text: "load\u00a0(\":a.bzl\", \"a\")", want: 0},
		{name: "indented loads ignored", text: " load(\":a\")\n\tload(\":b\")\n", want: 0},
		{name: "case sensitive", text: "LOAD(\":a\")\nLoad(\":b\")\n", want: 0},
		{name: "identifier prefix ignored", text: "load_all(\":a\")\nloader(\":b\")\n", want: 0},
		{name: "bare load without paren", text: "load\nload   \t\nload = 1", want: 0},
		{name: "two loads on one line count once", text: `load(":a", "a"); load(":b", "b")`, want: 1},
		{name: "unicode surrounding and arguments", text: "# café\nload(\"π.bzl\", \"α\")\n", want: 1},
		{name: "leading and trailing newlines", text: "\n\nload(\":a\", \"a\")\n\n", want: 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := loadLines(tc.text); got != tc.want {
				t.Errorf("loadLines(%q) = %d, want %d", tc.text, got, tc.want)
			}
		})
	}
}
