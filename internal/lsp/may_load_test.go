package lsp

import "testing"

func TestMayLoad(t *testing.T) {
	for text, want := range map[string]bool{
		`load(":a.bzl", "expect")`:             true,
		`load(":a.bzl", check = "expect")`:     true,
		`load(":a.bzl", 'expect')`:             true,
		`load(":a.bzl", """expect""")`:         true,
		`load(":a.bzl", r"expect")`:            true,
		"load(\n    \":a.bzl\",\n\"expect\",)": true,
		`load(":a.bzl", "expected")`:           false,
		`load(":expect.bzl", "other")`:         false,
		`expect("expect")`:                     false,
		`load(":a.bzl", x = "\x65xpect")`:      false, // not worth parsing every file for
		``:                                     false,
	} {
		if got := mayLoad([]byte(text), "expect"); got != want {
			t.Errorf("mayLoad(%q) = %v, want %v", text, got, want)
		}
	}
}
