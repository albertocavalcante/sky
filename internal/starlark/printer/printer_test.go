package printer_test

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/parsecompat"
	"github.com/albertocavalcante/sky/internal/starlark/printer"
)

func parse(t *testing.T, src string) *build.File {
	t.Helper()
	f, err := parsecompat.Parse(build.TypeBuild, "BUILD.bazel", []byte(src))
	if err != nil {
		t.Fatalf("parsing %q: %v", src, err)
	}
	return f
}

func TestFormatKeepsNonASCIIText(t *testing.T) {
	tests := []struct {
		name, src, want string
	}{
		{"two-byte", `x = 'é'`, `x = "é"`},
		{"three-byte", `x = '€'`, `x = "€"`},
		{"four-byte", `x = '😀'`, `x = "😀"`},
		{"triple", "x = '''é\n€'''", "x = \"\"\"é\n€\"\"\""},
		{"raw", `x = r'é\d'`, `x = r"é\d"`},
		{"inner double quote stays single-quoted", `x = 'é"'`, `x = 'é"'`},
		{"ASCII escapes beside it", `x = 'é\n\'\\\x41\0'`, `x = "é\n'\\A\000"`},
		{"unicode escapes keep their spelling", `x = '\u00e9\U0001F600\u0041'`, `x = "\u00e9\U0001F600A"`},
		{"octal escapes keep their spelling", `x = '\303\251é'`, `x = "\303\251é"`},
		{"unknown escape", `x = "é\d"`, `x = "é\\d"`},
		{"unknown escape and double quote", `x = '"é\d"'`, `x = "\"é\\d\""`},
		{"unknown escape in triple quotes", `x = '''"é\d"é'''`, `x = """"é\\d"é"""`},
		// Upstream indexes a 256-entry table with the rune and panics.
		{"escaped wide rune", `x = "\€"`, `x = "\\€"`},

		{"escaped wide rune beside a double quote", `x = '"\€'`, `x = "\"\\€"`},
		{"escaped backslash before wide rune", `x = '\\€'`, `x = "\\€"`},
		{"backslash before wide rune in raw string", `x = r'\€'`, `x = r"\€"`},
		{"escaped byte 0xff beside it", `x = 'é\377\\377'`, `x = "é\377\\377"`},
		{"unknown digit escape", `x = 'é\8'`, `x = "é\\8"`},

		{"CRLF in triple quotes", "x = '''a\r\nb'''", "x = \"\"\"a\r\nb\"\"\""},
		{"CR in triple quotes", "x = '''a\rb'''", "x = \"\"\"a\rb\"\"\""},
		{"CR before escaped line feed", "x = '''a\r\\nb'''", "x = \"\"\"a\r\\nb\"\"\""},
		{"CR before unicode-escaped line feed", "x = '''a\r\\u000ab'''", "x = \"\"\"a\r\\nb\"\"\""},
		{"CR before continued line and line feed", "x = '''a\r\\\n\nb'''", "x = \"\"\"a\r\\nb\"\"\""},
		{"CRLF before escaped line feed", "x = '''a\r\n\\nb'''", "x = \"\"\"a\r\n\nb\"\"\""},
		{"written CR escape", "x = '''a\\r\r\nb'''", "x = \"\"\"a\\r\r\nb\"\"\""},
		{"continued CRLF line", "x = '''a\\\r\nb'''", "x = \"\"\"a\\\nb\"\"\""},
		{"continued CRLF line in double quotes", "x = \"\"\"a\\\r\nb\"\"\"", "x = \"\"\"a\\\nb\"\"\""},

		{"joined label", `r(name = "n", deps = ["//é" + ":x"])`, `r(
    name = "n",
    deps = ["//é:x"],
)`},
		{"joined label with byte escapes", `r(name = "n", deps = ["//\351" + ":\351é"])`, `r(
    name = "n",
    deps = ["//\351:\351é"],
)`},
		{"shortened label", `r(name = "n", deps = ["//a/é:é"])`, `r(
    name = "n",
    deps = ["//a/é"],
)`},

		{"shortened raw label", `r(name = "n", deps = [r'//a/é:é'])`, `r(
    name = "n",
    deps = ["//a/é"],
)`},

		{"load module", `load('é.bzl', "a")`, `load("é.bzl", "a")`},
		{"load symbol", `load("a.bzl", "é", b = 'ü', ç = "c")`, `load("a.bzl", "é", b = "ü", ç = "c")`},
		{"many load symbols", `load("a.bzl", "é0", "é1", "é2", "é3", "é4", "é5", "é6", "é7", "é8", "é9", "éa", "éb")`,
			`load("a.bzl", "é0", "é1", "é2", "é3", "é4", "é5", "é6", "é7", "é8", "é9", "éa", "éb")`},
		{"load symbol beside placeholder text", "load(\"a.bzl\", \"é\")\nx = \"sky_load_symbol_0_\"",
			"load(\"a.bzl\", \"é\")\n\nx = \"sky_load_symbol_0_\""},

		{"parameter type", `def f(x: 'é') -> 'ü':
    pass`, `def f(x: "é") -> "ü":
    pass`},
		{"docstring", "def f():\n  '''é\n  b\n  '''", "def f():\n    \"\"\"é\n    b\n    \"\"\""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("panic: %v", r)
				}
			}()
			got := string(printer.Format(parse(t, tt.src)))
			if want := tt.want + "\n"; got != want {
				t.Fatalf("Format(%q)\n got %q\nwant %q", tt.src, got, want)
			}
			if again := string(printer.Format(parse(t, got))); again != got {
				t.Errorf("not idempotent: %q then %q", got, again)
			}
		})
	}
}

// Escaping that does not involve non-ASCII text or carriage returns in the
// source belongs to buildtools.
func TestFormatMatchesBuildtoolsForASCII(t *testing.T) {
	for _, lit := range []string{
		`'a'`, `'a"b'`, `'a\"b'`, `"a\d"`, `'"\d'`, `'''"a"" \d'''`, `'\a\b\f\n\r\t\v\0\x7f'`,
		`'\303\251'`, `'\xe9'`, `r'\d'`, `r'''a'''`, "'''a\nb'''", "'a\\\nb'", "'\x01\t'",
	} {
		src := "x = " + lit
		got, want := printer.Format(parse(t, src)), build.Format(parse(t, src))
		if string(got) != string(want) {
			t.Errorf("Format(%q) = %q, buildtools prints %q", src, got, want)
		}
	}
}

// A linter fix prints one edited function without rewriting the file.
func TestFormatWithoutRewritingEditedFunction(t *testing.T) {
	f := parse(t, "def f(x):\n    s = 'é'\n    x += [1]\n")
	def := f.Stmt[0].(*build.DefStmt)
	def.Body[1] = &build.CallExpr{
		X:    &build.DotExpr{X: &build.Ident{Name: "x"}, Name: "append"},
		List: []build.Expr{&build.LiteralExpr{Token: "1"}},
	}
	def.Body = append(def.Body, &build.StringExpr{Value: "ü"})
	want := "def f(x):\n    s = \"é\"\n    x.append(1)\n    \"ü\"\n"
	if got := string(printer.FormatWithoutRewriting(f)); got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

// A fix that changes the kind of quotes leaves a stale token behind.
func TestFormatWithoutRewritingChangedQuotes(t *testing.T) {
	f := parse(t, "x = '''é'''\n")
	f.Stmt[0].(*build.AssignExpr).RHS.(*build.StringExpr).TripleQuote = false
	if got, want := string(printer.FormatWithoutRewriting(f)), "x = \"é\"\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestFormatWithoutRewritingRestoresTree(t *testing.T) {
	const src = "load('a', 'é', b = 'ü')\nx = 'é'\ny = '''a\\\r\nb'''\nz = (a), (not  # why\n    b)\nw = (c,  # d\n    e)\n"
	f := parse(t, src)
	first := printer.FormatWithoutRewriting(f)
	if !reflect.DeepEqual(f, parse(t, src)) {
		t.Error("printing changed the tree")
	}
	if second := printer.FormatWithoutRewriting(f); string(second) != string(first) {
		t.Errorf("printed %q then %q", first, second)
	}
}

// Upstream counts an elif as one more level of nesting.
func TestFormatDocstringIndentation(t *testing.T) {
	const def = "def g():\n%[1]s    \"\"\"Doc.\n\n%[1]s    More.\n%[1]s    \"\"\"\n%[1]s    pass\n"
	tests := []struct{ name, before, indent, after string }{
		{"if", "    if a:\n", "        ", ""},
		{"elif", "    if a:\n        pass\n    elif b:\n", "        ", ""},
		{"second elif", "    if a:\n        pass\n    elif b:\n        pass\n    elif c:\n", "        ", ""},
		{"else after elif", "    if a:\n        pass\n    elif b:\n        pass\n    else:\n", "        ", ""},
		{"if in elif", "    if a:\n        pass\n    elif b:\n        if c:\n", "            ", ""},
		{"if in else", "    if a:\n        pass\n    else:\n        if b:\n", "            ", "        pass\n"},
		{"commented else", "    if a:\n        pass\n    else:  # why\n        if b:\n", "            ", ""},
		{"commented if in else", "    if a:\n        pass\n    else:\n        # why\n        if b:\n", "            ", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := "def f():\n" + tt.before + tt.indent + fmt.Sprintf(def, tt.indent) + tt.after
			if got := formatAs(t, build.TypeBzl, src); got != src {
				t.Errorf("got\n%s\nwant\n%s", got, src)
			}
		})
	}
	// "else:" with a lone "if" is printed as "elif".
	got := formatAs(t, build.TypeBzl, "def f():\n    if a:\n        pass\n    else:\n        if b:\n            "+fmt.Sprintf(def, "            "))
	want := "def f():\n    if a:\n        pass\n    elif b:\n        " + fmt.Sprintf(def, "        ")
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// Upstream removes the parentheses in build files, and 1.x is not valid.
func TestFormatNumberAttributes(t *testing.T) {
	for _, src := range []string{"x = (1).y\n", "x = 1.5.y\n", "x = f((0x1).y.z)\n"} {
		if got := formatAs(t, build.TypeBuild, src); got != src {
			t.Errorf("got %q, want %q", got, src)
		}
	}
}

// Upstream turns 00.5 into 0o0.5 and 1.5e0 into 1.5e, which are not numbers.
func TestFormatFloats(t *testing.T) {
	for src, want := range map[string]string{
		"00.5":    "00.5",
		"01.5":    "01.5",
		"000.":    "000.",
		"01e5":    "01e5",
		"00E+05":  "00E+05",
		"01.5E+3": "01.5e3",
		"0x1e":    "0x1e",
		"1.5e0":   "1.5e0",
		"1.5E+00": "1.5e0",
		"1.5e10":  "1.5e10",
		"1.5e-0":  "1.5e-0",
		"0.5":     "0.5",
		"0e1":     "0e1",
		".5":      "0.5",
		"0x0e1":   "0x0e1",
		"0123":    "0o123",
		"00":      "0o0",
		"0o17":    "0o17",
		"0":       "0",
	} {
		if got := formatAs(t, build.TypeBzl, "x = "+src+"\n"); got != "x = "+want+"\n" {
			t.Errorf("%s: got %q, want %q", src, got, want)
		}
	}
}
