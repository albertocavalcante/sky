package formatter_test

import (
	"slices"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// Both engines give these files the same layout.
func TestLayoutOfPlainFiles(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"spaces", "x=a+b*-c\nf( a,b=1 )[ 0 ]\n", "x = a + b * -c\nf(a, b = 1)[0]\n"},
		{"blocks", "def f(a,b=1):\n  if a: return b\n  return a;pass\n", "def f(a, b = 1):\n    if a:\n        return b\n    return a\n    pass\n"},
		{"items", "f(a,\n  b+\n  c)\n", "f(\n    a,\n    b +\n    c,\n)\n"},
		{"one line", "x = [\n    a, b]\ny = [a, b,]\n", "x = [\n    a,\n    b,\n]\ny = [a, b]\n"},
		{"blank lines", "\n\na\n\n\nb\ndef f():\n\n    c\nd\n", "a\n\nb\n\ndef f():\n    c\n\nd\n"},
		{"comments", "a #b\n#c\nd\n", "a  #b\n\n#c\nd\n"},
		{"docstring", "def f():\n  \"\"\"a\n\n    b\n  \"\"\"\n", "def f():\n    \"\"\"a\n\n      b\n    \"\"\"\n"},
		{"no line break at the end", "a = 1", "a = 1\n"},
		{"no line break at the end of a comment", "if a:\n    b\n    # c", "if a:\n    b\n    # c\n"},
		{"blank lines at the end", "a\n\n\n", "a\n"},
		{"line breaks of Windows", "if a:\r\n  b\r\n\r\n\r\nc\r\n", "if a:\n    b\n\nc\n"},
	} {
		for _, kind := range slices.Concat(bracketKinds, []filekind.Kind{filekind.KindBzl, filekind.KindBzlmod, filekind.KindBzlBuck}) {
			for _, engine := range []formatter.Engine{formatter.Buildtools, formatter.CST} {
				got, err := checkIdempotent(t, engine, []byte(tc.src), kind)
				if err != nil || string(got) != tc.want {
					t.Errorf("%s, %s, %s: got\n%s(%v)\nwant\n%s", tc.name, kind, engine.Name(), got, err, tc.want)
				}
			}
		}
	}
}

// Both engines give MODULE.bazel files the same layout.
func TestLayoutOfModuleFiles(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"calls", "module(name = \"a\", version = \"1\")\nbazel_dep(name=\"b\",version=\"2\")\n", "module(\n    name = \"a\",\n    version = \"1\",\n)\n\nbazel_dep(name = \"b\", version = \"2\")\n"},
		{"lists", "a = [1]\nb = [ 1,2 ]\n", "a = [1]\n\nb = [\n    1,\n    2,\n]\n"},
		{"blank lines", "bazel_dep(name = \"a\")\n\nbazel_dep(name = \"b\")\nbazel_dep(name = \"c\", dev_dependency = True)\n\n\n# d\ninclude(\"e\")\n", "bazel_dep(name = \"a\")\nbazel_dep(name = \"b\")\n\nbazel_dep(name = \"c\", dev_dependency = True)\n\n# d\ninclude(\"e\")\n"},
		{"extension", "e = use_extension(\"a\", \"e\")\n\nuse_repo(e, \"b\",\n  \"c\")\nf()", "e = use_extension(\"a\", \"e\")\nuse_repo(\n    e,\n    \"b\",\n    \"c\",\n)\n\nf()\n"},
	} {
		for _, engine := range []formatter.Engine{formatter.Buildtools, formatter.CST} {
			got, err := checkIdempotent(t, engine, []byte(tc.src), filekind.KindMODULE)
			if err != nil || string(got) != tc.want {
				t.Errorf("%s, %s: got\n%s(%v)\nwant\n%s", tc.name, engine.Name(), got, err, tc.want)
			}
		}
	}
}

// The default engine puts each argument of a call in a BUCK file on its own line. The CST
// engine keeps the call on one line, as buildifier and starlark_fmt do.
func TestCSTLayoutOfBuckFiles(t *testing.T) {
	const src = "a(name=\"b\",deps=[ \":c\" ])\n\n\n\nx=1\n"
	const want = "a(name = \"b\", deps = [\":c\"])\n\nx = 1\n"
	if got, err := checkIdempotent(t, formatter.CST, []byte(src), filekind.KindBUCK); err != nil || string(got) != want {
		t.Errorf("got\n%s(%v)\nwant\n%s", got, err, want)
	}
}

// buildifier cannot read these files. Those with tabs keep the layout outside brackets.
func TestCSTLayoutWithoutBuildifier(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"bytes", "x=f(b'a',\n  b)\n", "x = f(\n    b'a',\n    b,\n)\n"},
		{"tabs", "f(\n\ta,\n\n\tb\n) \ndef g(a,b):\n\tpass\n", "f(\n\ta,\n\tb,\n)\ndef g(a,b):\n\tpass\n"},
		{"tabs and line breaks of Windows", "f(\r\n\ta\r\n)\r\nif a:\r\n\tb=1\r\n", "f(\n\ta,\n)\nif a:\n\tb=1\n"},
		{"tabs, no line break at the end", "if a:\n\tb", "if a:\n\tb\n"},
		{"tab in a string", "x=\"\"\"\n\ta\"\"\"\ny=1\n", "x = \"\"\"\n\ta\"\"\"\ny = 1\n"},
	} {
		got, err := checkIdempotent(t, formatter.CST, []byte(tc.src), filekind.KindStarlark)
		if err != nil || string(got) != tc.want {
			t.Errorf("%s: got\n%s(%v)\nwant\n%s", tc.name, got, err, tc.want)
		}
	}
}
