package parsecompat

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bazel-contrib/buildtools/v10/build"
)

func TestParseReadsWhatBuildtoolsRefuses(t *testing.T) {
	for _, src := range []string{
		"cast(x)\n",
		"cast = isinstance\n",
		"x.cast(y)\n",
		"f(cast = 1)\n",
		"def isinstance(a, b):\n    return cast(a)\n",
		"x: [str, None] = f()\n",
		"def f(a: \"str\", b: [str.type, None] = None) -> \"int\":\n    pass\n",
		"def f(a: {str: int}, b: g(foo = 1)) -> [cast(int)]:\n    pass\n",
		"def f(a: \"é\") -> \"ü\":  # é\n    pass\n",
		"def f(a: \"str\"):\n    return cast(a)\n",
		"x: [] = 1\n",
		"load(\"a.bzl\", cast = \"b\", \"isinstance\")\n\ndef cast(*cast, **isinstance) -> cast:\n    return [cast for cast in lambda isinstance: cast.isinstance(cast = 1)]\n",
		// The syntax of Bazel beside it.
		"def f(a: \"str\"):\n    return cast(list[str, ...], a)\n",
	} {
		if _, err := build.ParseBzl("x.bzl", []byte(src)); err == nil {
			t.Errorf("buildtools reads this now, so parse.go may do less:\n%s", src)
		}
		f, err := Parse(build.TypeBzl, "x.bzl", []byte(src))
		if err != nil {
			t.Errorf("%v\n%s", err, src)
			continue
		}
		if f.Type != build.TypeBzl || f.Path != "x.bzl" {
			t.Errorf("got type %v and path %q", f.Type, f.Path)
		}
		if got := string(build.FormatWithoutRewriting(f)); got != src {
			t.Errorf("got\n%swant\n%s", got, src)
		}
	}
}

// The tree must show the names and strings of a hidden type at their places.
func TestParseKeepsPositions(t *testing.T) {
	const src = "é = 1\ndef f(é: [A, \"b\"], x: [\n    C,  # why\n    D.type,\n], y: E = F) -> [\n    G,\n]: # end\n    return H, \"i\"\n"
	f, err := Parse(build.TypeBzl, "x.bzl", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	var names, comments []string
	check := func(pos build.Position, text string) {
		if !strings.HasPrefix(src[pos.Byte:], text) {
			t.Errorf("%s: byte %d has %.5q", text, pos.Byte, src[pos.Byte:])
			return
		}
		line := strings.Count(src[:pos.Byte], "\n") + 1
		column := len([]rune(src[strings.LastIndexByte(src[:pos.Byte], '\n')+1:pos.Byte])) + 1
		if pos.Line != line || pos.LineRune != column {
			t.Errorf("%s: got %d:%d, want %d:%d", text, pos.Line, pos.LineRune, line, column)
		}
	}
	build.Walk(f, func(e build.Expr, _ []build.Expr) {
		for _, c := range e.Comment().Suffix {
			check(c.Start, c.Token)
			comments = append(comments, c.Token)
		}
		switch e := e.(type) {
		case *build.Ident:
			check(e.NamePos, e.Name)
			names = append(names, e.Name)
		case *build.StringExpr:
			check(e.Start, e.Token)
			names = append(names, e.Value)
		case *build.DotExpr:
			check(e.NamePos, e.Name)
		}
	})
	if want := []string{"é", "é", "A", "b", "x", "C", "D", "y", "E", "F", "G", "H", "i"}; !slices.Equal(names, want) {
		t.Errorf("got names %q, want %q", names, want)
	}
	slices.Sort(comments)
	if want := []string{"# end", "# why"}; !slices.Equal(comments, want) {
		t.Errorf("got comments %q, want %q", comments, want)
	}
}

func TestParseErrors(t *testing.T) {
	for src, want := range map[string]string{
		"x = (\n":                      "x.bzl:3:1: syntax error",
		"a: \"str\" = 1\nx = 1 1\n":    "x.bzl:2:8: syntax error near 1",
		"cast = 1\nx = 1 1\n":          "x.bzl:2:8: syntax error near 1",
		"cast = 1 1\n":                 "x.bzl:1:7: syntax error near =",
		"def f(a: [1 2]):\n    pass\n": "x.bzl:1:11: syntax error near [",
	} {
		f, err := Parse(build.TypeBzl, "x.bzl", []byte(src))
		if err == nil || !strings.HasPrefix(err.Error(), want) || f != nil {
			t.Errorf("%q: got %v, want %s", src, err, want)
		}
	}
}

// Where buildtools reads cast or isinstance as part of another token, or of a
// comment or string, no mask may stand in its place.
func TestParseMasksOnlyWholeNames(t *testing.T) {
	// buildtools takes every rune that is not ASCII, and every invalid byte, for a letter.
	for _, src := range []string{
		"cast % \xd0cast\n",
		"€cast = 1\ncast(x)\n",
		"cast(y\u00a0isinstance)\n",
		"cast(cast€)\n",
		"cast(1cast)\n",
	} {
		f, err := Parse(build.TypeBzl, "x.bzl", []byte(src))
		if err != nil {
			t.Errorf("%q: %v", src, err)
		} else if got := string(build.FormatWithoutRewriting(f)); got != src {
			t.Errorf("%q became %q", src, got)
		}
	}
	// The lexer here sees a name where buildtools sees part of a number, a comment or a string.
	for _, src := range []string{
		"cast(1e+cast)\n",
		"# a\rcast\ncast(x)\n",
		"x = \"a\rcast\"\ncast(x)\n",
		"load(\"a\", \"b\r\", \"cast\")\ncast(x)  # a\rcast\n",
		"load(\"a.b\rzl\", \"cast\", x = \"_000\")\n# a\rcast\ncast(x)\n",
		// The lexer here ends the type at the carriage return, buildtools does not.
		"x: \"a\"\r | b = 1\n",
		"def f() -> \"a\"\r | b:\n    pass\n",
	} {
		if f, err := Parse(build.TypeBzl, "x.bzl", []byte(src)); err == nil {
			t.Errorf("%q: read as %q", src, build.FormatWithoutRewriting(f))
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add("def f(a: \"str\", b: [\n  x,\n]) -> [cast(int)]:\n  pass\n")
	f.Add("cast%\xd0cast")
	f.Fuzz(func(t *testing.T, src string) {
		file, err := Parse(build.TypeBzl, "x.bzl", []byte(src))
		if err != nil {
			return
		}
		build.Walk(file, func(e build.Expr, _ []build.Expr) {
			if id, ok := e.(*build.Ident); ok && id.NamePos.Line > 0 && !strings.HasPrefix(src[id.NamePos.Byte:], id.Name) {
				t.Fatalf("%s is not at %v in %q", id.Name, id.NamePos, src)
			}
		})
	})
}

// A backslash in front of the line break of Windows continues the line, and
// nothing moves to another line or byte offset.
func TestParseCRLFContinuations(t *testing.T) {
	for _, src := range []string{
		"x = 1 + \\\n    2\ny = x\n",
		"x = a\\\n\\\n+ b\nif a:\n    \\\n    b\n",
		"x = \"a\" + \\\n    \"\"\"c\nd\\\ne\"\"\"\n# e \\\ny = 1\n",
		"x: [str, None] = a and \\\n    b\n",
	} {
		crlf := []byte(strings.ReplaceAll(src, "\n", "\r\n"))
		original := slices.Clone(crlf)
		got, err := Parse(build.TypeBzl, "x.bzl", crlf)
		if err != nil {
			t.Errorf("%q: %v", crlf, err)
			continue
		}
		if !slices.Equal(crlf, original) {
			t.Errorf("source changed to %q", crlf)
		}
		build.Walk(got, func(e build.Expr, _ []build.Expr) {
			switch e := e.(type) {
			case *build.Ident:
				if at := e.NamePos.Byte; string(crlf[at:at+len(e.Name)]) != e.Name {
					t.Errorf("%q: %s is at byte %d", crlf, e.Name, at)
				}
			case *build.StringExpr:
				start, end := e.Span()
				value, _, err := build.Unquote(string(crlf[start.Byte:end.Byte]))
				if err != nil || value != e.Value || e.Token != string(crlf[start.Byte:end.Byte]) {
					t.Errorf("%q: string %q with value %q at %d", crlf, e.Token, e.Value, start.Byte)
				}
			}
		})
	}
}

// The message about syntax that buildtools cannot read stays the same after a
// continued line.
func TestDiagnoseCRLFContinuations(t *testing.T) {
	src := []byte("x = 1 + \\\r\n    2\r\ny = 5.e10\r\n")
	_, err := Parse(build.TypeDefault, "x.star", src)
	var unsupported *UnsupportedError
	if err := Diagnose("x.star", src, err); !errors.As(err, &unsupported) || unsupported.Line != 3 {
		t.Errorf("got %v", err)
	}
}

// A "\r" alone ends no string or comment for buildtools, so what looks like a
// continuation behind it is left alone.
func TestJoinContinuationsKeepsSourceWithLoneCR(t *testing.T) {
	for _, src := range []string{
		"x = \"a\r \\\r\nb\"\r\n",
		"# a\r b \\\r\nx=1\r\n",
	} {
		if got := joinContinuations([]byte(src)); string(got) != src {
			t.Errorf("%q became %q", src, got)
		}
	}
}

func TestParseTypedCRLFContinuations(t *testing.T) {
	for _, src := range []string{
		"def f(a: [str, None]) -> \\\n  [str, None]:\n    pass\n",
		"x: \\\n  [str, None] = 1\n",
		"def f(a: [str, \\\n  None]):\n    pass\n",
		"def f(a: [str, None]):\n    return cast(a) + \\\n        1\n",
	} {
		crlf := strings.ReplaceAll(src, "\n", "\r\n")
		want, err := Parse(build.TypeDefault, "BUCK", []byte(src))
		if err != nil {
			t.Fatalf("%q: %v", src, err)
		}
		got, err := Parse(build.TypeDefault, "BUCK", []byte(crlf))
		if err != nil {
			t.Errorf("%q: %v", crlf, err)
			continue
		}
		if g, w := build.FormatWithoutRewriting(got), build.FormatWithoutRewriting(want); string(g) != string(w) {
			t.Errorf("%q: got %q, want %q", crlf, g, w)
		}
	}
}
