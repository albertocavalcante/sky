package formatter_test

import (
	"testing"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// evalX runs src with go.starlark.net and returns the string bound to x.
func evalX(t *testing.T, src []byte) string {
	t.Helper()
	globals, err := starlark.ExecFileOptions(&syntax.FileOptions{}, &starlark.Thread{}, "x.star", src, nil)
	if err != nil {
		t.Fatalf("Starlark cannot load %q: %v", src, err)
	}
	s, ok := starlark.AsString(globals["x"])
	if !ok {
		t.Fatalf("x is not a string in %q", src)
	}
	return s
}

// Formatting must not change what a string evaluates to, or make a loadable
// file unloadable (issue #386).
func TestFormatPreservesStringValues(t *testing.T) {
	literals := map[string]string{
		"two-byte":            `'café'`,
		"three-byte":          `'€'`,
		"four-byte":           `'😀'`,
		"unicode escape":      `'\u00e9 \U0001F600'`,
		"triple":              "'''é\n€'''",
		"raw":                 `r'é\d'`,
		"double quotes":       `"é"`,
		"CRLF triple":         "'''a\r\nb'''",
		"CRLF raw triple":     "r'''a\r\nb'''",
		"CRLF triple unicode": "'''é\r\n\\r€'''",
	}
	for name, lit := range literals {
		for _, k := range propertyKinds {
			for _, engine := range engineList() {
				t.Run(name+"/"+string(k.kind)+"/"+engine.Name(), func(t *testing.T) {
					src := []byte("x = " + lit + "\n")
					out, err := checkIdempotent(t, engine, src, k.kind)
					if err != nil {
						t.Fatal(err)
					}
					if got, want := evalX(t, out), evalX(t, src); got != want {
						t.Errorf("value changed from %q to %q\noutput: %q", want, got, out)
					}
				})
			}
		}
	}
}

func TestFormatPreservesNonASCIILoadSymbols(t *testing.T) {
	const src = `load('m.star', 'é', b = 'ü')` + "\nx = é + b\n"
	load := func(*starlark.Thread, string) (starlark.StringDict, error) {
		return starlark.StringDict{"é": starlark.String("1"), "ü": starlark.String("2")}, nil
	}
	for _, engine := range engineList() {
		out, err := engine.Format([]byte(src), "x.star", formatter.DetectKind("x.star"))
		if err != nil {
			t.Fatal(err)
		}
		globals, err := starlark.ExecFileOptions(&syntax.FileOptions{}, &starlark.Thread{Load: load}, "x.star", out, nil)
		if err != nil {
			t.Errorf("%s: Starlark cannot load %q: %v", engine.Name(), out, err)
			continue
		}
		if got := globals["x"]; got != starlark.String("12") {
			t.Errorf("%s: x = %v, want \"12\"", engine.Name(), got)
		}
	}
}

// A decoded double quote keeps the original single-quoted spelling.
func TestCSTKeepsEscapedDoubleQuotes(t *testing.T) {
	for _, literal := range []string{`'a\"b'`, `'a\x22b'`, `'a\042b'`} {
		for _, kind := range []filekind.Kind{filekind.KindBUILD, filekind.KindBzl, filekind.KindBUCK} {
			t.Run(string(kind)+"/"+literal, func(t *testing.T) {
				src := []byte("x = " + literal + "\n")
				out, err := checkIdempotent(t, formatter.CST, src, kind)
				if err != nil || string(out) != string(src) {
					t.Fatalf("got %q (%v), want %q", out, err, src)
				}
			})
		}
	}
}

func TestCSTTripleQuotes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		kind      filekind.Kind
		src, want string
	}{
		{"docstring", filekind.KindBzl, "def f():\n    '''Doc.'''\n    pass\n", "def f():\n    \"\"\"Doc.\"\"\"\n    pass\n"},
		{"multiline", filekind.KindBUILD, "x = '''a\nb'''\n", "x = \"\"\"a\nb\"\"\"\n"},
		{"two after UTF-8", filekind.KindBzl, "x = \"é\" + '''a''' + '''b'''\n", "x = \"é\" + \"\"\"a\"\"\" + \"\"\"b\"\"\"\n"},
		{"raw", filekind.KindBUCK, "x = r'''a\\b'''\n", "x = r\"\"\"a\\b\"\"\"\n"},
		{"double quote", filekind.KindBzl, "x = '''a\"b'''\n", "x = '''a\"b'''\n"},
		{"escaped quote", filekind.KindBzl, "x = '''a\\x22b'''\n", "x = '''a\\x22b'''\n"},
		{"comment", filekind.KindBUILD, "# '''x'''\n", "# '''x'''\n"},
		{"plain", filekind.KindStarlark, "x = '''a'''\n", "x = '''a'''\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := checkIdempotent(t, formatter.CST, []byte(tc.src), tc.kind)
			if err != nil || string(out) != tc.want {
				t.Fatalf("got %q (%v), want %q", out, err, tc.want)
			}
			if tc.src[0] == 'x' && evalX(t, out) != evalX(t, []byte(tc.src)) {
				t.Fatal("string value changed")
			}
		})
	}
}
