package checker

import (
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func TestLoadOfNonBzlFile(t *testing.T) {
	const bad = "load() of a file Bazel cannot load"
	tests := []struct {
		name, dialect, file, src string
		kind                     filekind.Kind
		want                     bool
	}{
		{"data file in bzl", "bazel", "a.bzl", `load(":data.txt", "x")`, filekind.KindBzl, true},
		{"data file in BUILD", "bazel", "BUILD", `load("//pkg:data.json", "x")`, filekind.KindBUILD, true},
		{"package label", "bazel", "a.bzl", `load("//pkg", "x")`, filekind.KindBzl, true},
		{"bzl", "bazel", "a.bzl", `load(":a.bzl", "x")`, filekind.KindBzl, false},
		{"scl", "bazel", "a.bzl", `load("//:c.scl", "x")`, filekind.KindBzl, false},
		{"relative", "bazel", "a.bzl", `load("lib.bzl", "x")`, filekind.KindBzl, false},
		{"external", "bazel", "a.bzl", `load("@r//p:d/e.bzl", "x")`, filekind.KindBzl, false},
		{"buck2", "buck2", "a.bzl", `load(":data.json", "x")`, filekind.KindBzl, false},
		{"plain", "starlark", "a.star", `load("lib.star", "x")`, filekind.KindStarlark, false},
		{"custom dialect", "tilt", "Tiltfile", `load("ext://restart", "x")`, filekind.KindStarlark, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := New(OptionsFor(predeclared.Provider{}, tt.dialect, tt.kind))
			diags, err := c.CheckFile(tt.file, []byte(tt.src+"\nprint(x)\n"))
			if err != nil {
				t.Fatal(err)
			}
			got := false
			for _, d := range diags {
				got = got || d.Code == "load-not-bzl" && strings.Contains(d.Message, "cannot load")
			}
			if got != tt.want {
				t.Errorf("%s = %v, want %v: %+v", bad, got, tt.want, diags)
			}
		})
	}
}

// The Starlark spec has *args after named arguments, and so do go.starlark.net
// and Bazel: a call such as f(a = 1, *l) is not an error.
func TestStarArgsAfterKeywordIsValid(t *testing.T) {
	c := New(OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBzl))
	diags, err := c.CheckFile("a.bzl", []byte("def foo(a, *args):\n    print(a, args)\n\nl = []\nfoo(a = 1, *l)\n"))
	if err != nil || len(diags) != 0 {
		t.Fatalf("diags = %+v, err = %v", diags, err)
	}
}
