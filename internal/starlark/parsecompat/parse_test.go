package parsecompat

import (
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

func FuzzParse(f *testing.F) {
	f.Add("def f(a: \"str\", b: [\n  x,\n]) -> [cast(int)]:\n  pass\n")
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
