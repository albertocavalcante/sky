package formatter_test

import (
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// The results are those of buildtools at 7186f635531b (October 2022), the version that
// lucicfg 1.47.0 uses, except for the two cases that say otherwise.
func TestTightClosing(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"keyword arguments", "f(\n    a = 1,\n    **b,\n)\n", "f(\n    a = 1,\n    **b\n)\n"},
		{"arguments", "f(\n    a,\n    *b\n)\n", "f(\n    a,\n    *b\n)\n"},
		{"other arguments", "f(\n    *a,\n    b = 1\n)\n", "f(\n    *a,\n    b = 1,\n)\n"},
		{"product", "f(\n    a *\n    b\n)\n", "f(\n    a *\n    b,\n)\n"},
		{"one line", "f(a, **b,)\n", "f(a, **b)\n"},
		{"nested", "f(\n    g(\n        *a,\n    ),\n    **b,\n)\n", "f(\n    g(\n        *a\n    ),\n    **b\n)\n"},
		{"in the argument", "f(\n    **g(\n        **a,\n    ),\n)\n", "f(\n    **g(\n        **a\n    )\n)\n"},
		{"comment behind the argument", "f(\n    **b,  # c\n)\n", "f(\n    **b  # c\n)\n"},
		{"comment before the bracket", "f(\n    **b,\n    # c, )\n)\n", "f(\n    **b\n    # c, )\n)\n"},
		{"list", "a = [\n    1,\n    2\n]\n", "a = [\n    1,\n    2,\n]\n"},
		{"text that looks like a call", "a = \"\"\"f(\n    **b,\n)\"\"\"\n", "a = \"\"\"f(\n    **b,\n)\"\"\"\n"},
		{"parameters", "def f(\n        a,\n        b = 1,\n):\n    pass\n", "def f(\n        a,\n        b = 1):\n    pass\n"},
		{"starred parameters", "def f(\n        *a,\n        **b\n):\n    pass\n", "def f(\n        *a,\n        **b):\n    pass\n"},
		{"default", "def f(\n        a = g(\n            **b,\n        ),\n):\n    pass\n", "def f(\n        a = g(\n            **b\n        )):\n    pass\n"},
		{"bracket alone on a line", "def f(a, b\n):\n    pass\n", "def f(a, b):\n    pass\n"},
		{"comma and bracket on a line", "def f(a\n    , ):\n    pass\n", "def f(a):\n    pass\n"},
		{"some parameters on a line", "def f(a, b,\n    c\n):\n    pass\n", "def f(\n        a,\n        b,\n        c):\n    pass\n"},
		// Here 10.2.0 does this. The version of lucicfg moves the comments behind the colon
		// and into the body.
		{"comment behind a parameter", "def f(\n        a,  # c\n):\n    pass\n", "def f(\n        a  # c\n):\n    pass\n"},
		{"comment after the parameters", "def f(\n        a,\n        # c\n):\n    pass\n", "def f(\n        a\n        # c\n):\n    pass\n"},
	} {
		for _, engine := range []formatter.Engine{formatter.Default, formatter.Buildtools, formatter.CST} {
			sources := map[string]string{tc.src: tc.want}
			if !strings.Contains(tc.src, `"""`) { // the line breaks in a string are its value
				sources[strings.ReplaceAll(tc.src, "\n", "\r\n")] = tc.want
			}
			if engine != formatter.CST { // it does not read a byte order mark
				sources["\ufeff"+tc.src] = "\ufeff" + tc.want
			}
			for src, want := range sources {
				got, err := checkIdempotent(t, formatter.TightClosing(engine), []byte(src), filekind.KindStarlark)
				if err != nil || string(got) != want {
					t.Errorf("%s, %s: got\n%s(%v)\nwant\n%s", tc.name, engine.Name(), got, err, want)
				}
			}
		}
	}
}

// A file that only gets its line ends cleaned keeps the rest, with the note.
func TestTightClosingWithoutLayout(t *testing.T) {
	const src = "def f():\n\treturn g(\n\t\t**a,\n\t)  \n"
	const want = "def f():\n\treturn g(\n\t\t**a,\n\t)\n"
	got := formatter.FormatSource(formatter.TightClosing(formatter.Default), []byte(src), "a.star", filekind.KindStarlark)
	if got.Err != nil || got.Note == "" || string(got.Formatted) != want {
		t.Errorf("error %v, note %q, got\n%s", got.Err, got.Note, got.Formatted)
	}
}

// The CST engine keeps tabs.
func TestTightClosingWithTabs(t *testing.T) {
	const src = "def f(\n\ta,\n\t**b,\n\t):\n\tpass\n"
	const want = "def f(\n\ta,\n\t**b):\n\tpass\n"
	got, err := checkIdempotent(t, formatter.TightClosing(formatter.CST), []byte(src), filekind.KindStarlark)
	if err != nil || string(got) != want {
		t.Errorf("got\n%s(%v)", got, err)
	}
}

func TestTightClosingAllowsWhile(t *testing.T) {
	const src = "while a:\n    f(\n        **b,\n    )\n"
	const want = "while a:\n    f(\n        **b\n    )\n"
	for _, engine := range []formatter.Engine{
		formatter.TightClosing(formatter.AllowWhile(formatter.CST)),
		formatter.AllowWhile(formatter.TightClosing(formatter.CST)),
		formatter.TightClosing(formatter.TightClosing(formatter.AllowWhile(formatter.CST))),
	} {
		if got, err := engine.Format([]byte(src), "a.star", filekind.KindStarlark); err != nil || string(got) != want {
			t.Errorf("got\n%s(%v)", got, err)
		}
	}
	// Syntax error input is rejected without panicking.
	if _, err := formatter.TightClosing(formatter.CST).Format([]byte("def f(\n    a,\n"), "bad.star", filekind.KindStarlark); err == nil {
		t.Error("expected syntax error for unclosed def")
	}
}
