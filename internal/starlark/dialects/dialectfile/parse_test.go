package dialectfile

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

const example = `# A comment before the header.
"""The deploy tool."""

dialect(
    format = 1,
    name = "deploy",
    extends = "starlark",
    files = ["Deployfile", "*.deploy"],
    syntax = ["while", "top_level_control",],
)

def service(name: str, port: int = 80, *, tags: dict[str, list[str]] = {"a": [ 1,
    2 ]}, **kwargs) -> Service | None:
    """Start a service.

    It runs until the end.
    """

def stop(first, /, second, *names: str, now: bool): ...
def ping(): "Say hello."

env: Env
class Env:
    """The machine."""

    region: str
    """Where it is."""
    def get(self, key, /, default = None) -> str:
        ...

    path: Path | None
    # A comment at another indentation.
  # And one more.
class Path:
    def join(*parts): ...
LIMIT: dict[str, list[int]]
"""The limits."""
on_exit: Callable[[Env], None]
class Env2: ...
class Partly:
    known: Callable[..., tuple[int, ...]]
    ...
`

func TestParse(t *testing.T) {
	want := &File{
		Path: "x.pyi", Name: "deploy", Extends: "starlark", Doc: "The deploy tool.",
		Patterns: []Pattern{{"Deployfile", 8, 14}, {"*.deploy", 8, 28}}, Syntax: []Option{{"while", 9, 15}, {"top_level_control", 9, 24}}, line: 4,
		Decls: []Decl{
			{Kind: Function, Name: "service", Type: "Service | None", Doc: "Start a service.\n\nIt runs until the end.", Params: []Param{
				{Name: "name", Type: "str", Required: true},
				{Name: "port", Type: "int", Default: "80"},
				{Name: "tags", Type: "dict[str, list[str]]", Default: `{"a": [1, 2]}`, KeywordOnly: true},
				{Name: "kwargs", KWArgs: true},
			}},
			{Kind: Function, Name: "stop", Params: []Param{
				{Name: "first", Required: true, PositionalOnly: true},
				{Name: "second", Required: true},
				{Name: "names", Type: "str", Variadic: true},
				{Name: "now", Type: "bool", Required: true, KeywordOnly: true},
			}},
			{Kind: Function, Name: "ping", Doc: "Say hello."},
			{Name: "env", Type: "Env"},
			{Name: "LIMIT", Type: "dict[str, list[int]]", Doc: "The limits."},
			{Name: "on_exit", Type: "Callable[[Env], None]"},
		},
		Classes: []Class{
			{Name: "Env", Doc: "The machine.", Members: []Decl{
				{Name: "region", Type: "str", Doc: "Where it is."},
				{Kind: Function, Name: "get", Type: "str", Params: []Param{{Name: "key", Required: true, PositionalOnly: true}, {Name: "default", Default: "None"}}},
				{Name: "path", Type: "Path | None"},
			}},
			{Name: "Path", Members: []Decl{{Kind: Function, Name: "join", Params: []Param{{Name: "parts", Variadic: true}}}}},
			{Name: "Env2", More: true},
			{Name: "Partly", More: true, Members: []Decl{{Name: "known", Type: "Callable[..., tuple[int, ...]]"}}},
		},
	}
	variants := map[string]string{
		"as written":          example,
		"Windows line ends":   strings.ReplaceAll(example, "\n", "\r\n"),
		"byte order mark":     "\ufeff" + example,
		"no line end at last": strings.TrimSuffix(example, "\n"),
		"tabs":                strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(example, "    ", "\t"), "\tsyntax", "    syntax"), "\tfiles", "    files"),
	}
	for name, text := range variants {
		got, err := Parse("x.pyi", []byte(text))
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if clean(got); !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\ngot  %+v\nwant %+v", name, got, want)
		}
	}
}

// clean removes positions and references, which other tests look at.
func clean(f *File) {
	f.refs = nil
	for i := range f.Decls {
		f.Decls[i].types = nil
	}
	for i := range f.Classes {
		c := &f.Classes[i]
		c.line, c.col = 0, 0
		for j := range c.Members {
			c.Members[j].types = nil
		}
	}
}

// Python stubs have self. A method means the same without it.
func TestSelf(t *testing.T) {
	params := func(method string) []Param {
		t.Helper()
		f, err := Parse("x", []byte("dialect(name = \"a\")\nclass C:\n    def "+method+": ..."))
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		return f.Classes[0].Members[0].Params
	}
	for with, without := range map[string]string{
		"join(self, path)":              "join(path)",
		"join(self: C, path: str = '')": "join(path: str = '')",
		"join(self, /, path)":           "join(path)",
		"join(self, path, /)":           "join(path, /)",
		"join(self, *, path)":           "join(*, path)",
		"join(self)":                    "join()",
	} {
		if got, want := params(with), params(without); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, but %s: %+v", with, got, without, want)
		}
	}
	for method, want := range map[string]int{"f(a, self)": 2, "f(*self)": 1, "f(self = 1)": 1, "f(*, self)": 1} {
		if got := params(method); len(got) != want {
			t.Errorf("%s: %+v", method, got)
		}
	}
	f, err := Parse("x", []byte("dialect(name = \"a\")\ndef f(self): ..."))
	if err != nil || len(f.Decls[0].Params) != 1 {
		t.Errorf("outside a class: %+v, %v", f, err)
	}
}

// A docstring can end the file without a line end inside nested blocks.
func TestParseEndsInBlock(t *testing.T) {
	f, err := Parse("x", []byte("dialect(name = \"a\")\nclass b:\n    def d():\n      \"e\""))
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Classes[0].Members[0].Doc; got != "e" {
		t.Errorf("doc = %q", got)
	}
}

func TestExpressionText(t *testing.T) {
	for in, want := range map[string]string{
		`a . b [ c ]`:            `a.b[c]`,
		`( 1 , )`:                `(1,)`,
		`( 1 , 2 , )`:            `(1, 2)`,
		`f( x = - 1 )`:           `f(x=-1)`,
		`Callable[[A], B]|None`:  `Callable[[A], B] | None`,
		`...`:                    `...`,
		`{ }`:                    `{}`,
		`r'\d  +'`:               `r'\d  +'`,
		"'''a\n   b'''":          `'''a b'''`,
		`1.5e3 + 0x1F`:           `1.5e3 + 0x1F`,
		"[ # comment\n 'x' ]":    `['x']`,
		`{ 'a' : 1 , 'b' : [] }`: `{'a': 1, 'b': []}`,
	} {
		f, err := Parse("x", []byte("dialect(name = \"a\")\ndef f(p = "+in+"): ..."))
		if err != nil {
			t.Errorf("%s: %v", in, err)
		} else if got := f.Decls[0].Params[0].Default; got != want {
			t.Errorf("%s: got %q, want %q", in, got, want)
		}
	}
}

// Every mistake names its line, and says what to do.
func TestParseErrors(t *testing.T) {
	const h = "dialect(name = \"a\")\n"
	for _, tt := range []struct{ text, want string }{
		{"", `x:1:1: a dialect file starts with dialect(name = "..."), found the end of the file`},
		{"def f(): ...", `x:1:1: a dialect file starts with dialect(name = "..."), found "def"`},
		{"dialect()", `x:1:1: dialect() needs a name`},
		{"dialect(\n  name = 3)", `x:2:10: expected a string, found "3"`},
		{"dialect(\n  name = \"A b\")", `x:2:3: the name "A b" must be lower case`},
		{"dialect(name = \"a\",\n  name = \"b\")", `x:2:3: name is set twice`},
		{"dialect(name = \"a\",\n  file = [])", `x:2:3: unknown setting "file" (known: format, name, extends, files, implementation, syntax, load_suffix, root_files, load_functions, format_style; if it is new, update Sky)`},
		// The value of a later setting can have any form.
		{"dialect(name = \"a\",\n  colour = $new)", `x:2:3: unknown setting "colour"`},
		{"dialect(name = \"a\", files = [\"" + strings.Repeat("a", 256) + "\"])", `no file has such a long name`},
		{"dialect(name = \"a\", files = [" + patterns(maxPatterns+1) + "])", `more than 100 file patterns`},
		{"dialect(name = \"a\", files = [\"b/*.c\"])", `x:1:30: file pattern "b/*.c": it is compared with the name of a file`},
		{"dialect(name = \"a\", files = [\"*\"])", `it needs a part of the name`},
		{"dialect(name = \"a\", files = [\"[a-z]*\"])", `it needs a part of the name`},
		{"dialect(name = \"a\", files = [\"*.[!x]*[a-z]\"])", `it needs a part of the name`},
		{"dialect(name = \"a\", files = [\"[\"])", `it is not a valid pattern`},
		{"dialect(name = \"a\", files = [\"b\", \"b\"])", `"b" is listed twice`},
		{"dialect(name = \"a\", syntax = [\"whiles\"])", `x:1:31: unknown syntax "whiles" (known: set, no_set, while, top_level_control, global_reassign, load_binds_globally, recursion; if it is new, update Sky)`},
		{"dialect(name = \"a\",\n implementation = \"python\")", `x:2:19: unknown implementation "python" (known: go, java, rust; if it is new, update Sky)`},
		{"dialect(name = \"a\", syntax = [\"set\",\n\"no_set\"])", `x:2:1: syntax has both "set" and "no_set"`},
		{"dialect(name = \"a\", implementation = [])", `expected a string`},
		{"dialect(name = \"a\", load_suffix = \"\")", `load_suffix "": it must start with "."`},
		{"dialect(name = \"a\", load_suffix = \"bara.sky\")", `load_suffix "bara.sky": it must start with "."`},
		{"dialect(name = \"a\", load_suffix = \".\")", `load_suffix ".": it must start with "."`},
		{"dialect(name = \"a\", load_suffix = \"a/.sky\")", `load_suffix "a/.sky": it must start with "."`},
		{"dialect(name = \"a\", load_suffix = \".a/b\")", `load_suffix ".a/b": it is a file suffix`},
		{"dialect(name = \"a\", load_suffix = [])", `expected a string`},
		{"dialect(name = \"a\", root_files = \"R\")", `expected "["`},
		{"dialect(name = \"a\", root_files = [\"\"])", `x:1:35: root file "": it must be the name of a file`},
		{"dialect(name = \"a\", root_files = [\"..\"])", `root file "..": it must be the name of a file`},
		{"dialect(name = \"a\", root_files = [\"a/R\"])", `it cannot contain a directory`},
		{"dialect(name = \"a\", root_files = [\"*.root\"])", `it is the exact name of a file and not a pattern`},
		{"dialect(name = \"a\", root_files = [\"" + strings.Repeat("a", 256) + "\"])", `no file has such a long name`},
		{"dialect(name = \"a\", root_files = [\"1\", \"2\", \"3\", \"4\", \"5\", \"6\", \"7\", \"8\", \"9\", \"10\", \"11\"])", `more than 10 root files`},
		{"dialect(name = \"a\", load_functions = \"run\")", `expected "["`},
		{"dialect(name = \"a\", load_functions = [\"\"])", `x:1:39: load function "": it must be the name of a global function`},
		{"dialect(name = \"a\", load_functions = [\"a.run\"])", `load function "a.run"`},
		{"dialect(name = \"a\", load_functions = [\"1run\"])", `load function "1run"`},
		{"dialect(name = \"a\", load_functions = [\"a\", \"b\", \"c\", \"d\", \"e\", \"f\", \"g\", \"h\", \"i\", \"j\", \"k\"])", `more than 10 load functions`},
		{"dialect(name = \"a\", format_style = \"gofmt\")", `x:1:36: unknown format_style "gofmt" (known: buildifier@10.2, lucicfg; if it is new, update Sky)`},
		{"dialect(name = \"a\", format_style = \"\")", `unknown format_style ""`},
		{"dialect(name = \"a\", format_style = [])", `expected a string`},
		{"dialect(name = \"a\", format = 1)", `x:1:21: format must be the first setting`},
		{"dialect(format = \"1\")", `x:1:18: expected the number of the format`},
		{"dialect(name = \"a\"", `x:1:19: missing ")" before the end of the file`},
		{h + "x = 1", `x:2:1: expected x: type, but "=" follows the name`},
		{h + "x: int = 1", `x:2:8: expected the end of the line, found "="`},
		{h + "return 1", `x:2:1: a dialect file only describes names: expected "def", "class", "name: type" or "...", found "return"`},
		{h + "def f():\n  return 1", `x:3:3: a function has only a docstring or "...", because Sky never runs the file; found "return"`},
		{h + "def f():\n  \"doc\"\n  g()", `x:4:3: a function has only a docstring or "..."`},
		{h + "def f(a = 1, b): ...", `x:2:14: parameter b needs a default`},
		{h + "def f(a, a): ...", `x:2:10: parameter a is listed twice`},
		{h + "def f(**k, a): ...", `x:2:12: no parameter can follow **k`},
		{h + "def f(*a, *b): ...", `only one "*" is allowed`},
		{h + "def f(*, *b): ...", `x:2:10: expected a parameter after "*"`},
		{h + "def f(*): ...", `expected the name of a parameter`},
		{h + "def f(/, a): ...", `x:2:7: "/" needs a parameter before it`},
		{h + "def f(a, /, b, /): ...", `x:2:16: only one "/" is allowed`},
		{h + "def f(*, a, /): ...", `x:2:13: "/" must come before "*"`},
		{h + "def f(*a, /): ...", `x:2:11: "/" must come before "*"`},
		{h + "def f(a / b): ...", `x:2:9: expected "," or ")", found "/"`},
		{h + "def f(a b): ...", `x:2:9: expected "," or ")", found "b"`},
		{h + "def f(a = lambda: 1): ...", `x:2:11: only simple values and types are allowed here`},
		{h + "def if(): ...", `x:2:5: "if" is a keyword`},
		{h + "def f()", `expected ":"`},
		{h + "def f():\n", `expected an indented line`},
		{h + "class c(d): ...", `x:2:8: a class cannot have a base class: list the inherited members too, or add "..."`},
		{h + "class c:\n  class d: ...", `x:3:3: a class cannot contain another: describe it at the top level, and write name: Class here`},
		{h + "class c:\n  def __init__(self): ...", `x:3:7: describe how to create a c as a function beside the class: def c(...) -> c: ...`},
		{h + "class str: ...", `x:2:7: str is already a type of Starlark`},
		{h + "class c: ...\nclass c: ...", `x:3:1: c is already described in line 2`},
		{h + "a: 'c'", `x:2:4: write the type without quotes`},
		{h + "a: typing.Any", `x:2:10: a type is a single name, such as Any and not typing.Any`},
		{h + "a: 1", `x:2:4: expected a type, found "1"`},
		{h + "a: list[1]", `x:2:9: expected a type, found "1"`},
		{h + "a: list[int", `missing "]" before the end of the file`},
		{h + "a: list[int int]", `x:2:13: expected "," or "]"`},
		{h + "a: int |", `expected a type, found the end of the line`},
		{h + "a: [int]", `expected a type, found "["`},
		{h + "class c:\n  \"doc\"", `x:2:7: class c has no members: write "..." if you do not know them`},
		{h + "class c: \"doc\"", `class c has no members`},
		{h + "class c:\n  a: int\n  a: str", `x:4:3: a is already described in line 3`},
		{h + "a: int\n\ndef a(): ...", `x:4:1: a is already described in line 2`},
		{h + "a: int\n  b: int", `x:3:3: this line is indented`},
		{h + "class c:\n    a: int\n  b: int", `x:4:3: the indentation does not match any line above`},
		{h + "a: b[c, d", `x:2:10: missing "]" before the end of the file`},
		{h + "a: b[c)", `x:2:7: unexpected ')'`},
		{h + "a: 'b", `x:2:4: the string is not closed`},
		{h + "a: '''b\n\n", `x:2:4: the string is not closed`},
		{h + "a: f'b'", `strings with the prefix "f" are not supported`},
		{h + "a: ", `expected a type, found the end of the line`},
		{h + "a: b;", `x:2:5: unexpected character ';'`},
		{h + "a: b\x00", `unexpected character '\x00'`},
		{h + "é: b\n\xff", `x:3:1: the text is not valid UTF-8`},
		{h + "\"text\"", `a dialect file only describes names`},
		{h + "a: list" + strings.Repeat("[", 40), `x:2:40: brackets are nested too deeply (limit 32)`},
		{strings.Repeat("#", maxSize+1), `the file is larger than 1048576 bytes`},
		{h + names(maxDecls+1), `the file describes more than 10000 names`},
	} {
		_, err := Parse("x", []byte(tt.text))
		var e *Error
		if !errors.As(err, &e) || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%.60q:\ngot  %v\nwant %s", tt.text, err, tt.want)
		}
	}
	for _, text := range []string{
		h + names(maxDecls), h + "a: list" + strings.Repeat("[", 32) + strings.Repeat("]", 32),
		"dialect(name = \"a\", files = [" + patterns(maxPatterns) + "])",
		h + "class glob: ...\ndef glob() -> glob: ...",
	} {
		if _, err := Parse("x", []byte(text)); err != nil {
			t.Errorf("at the limit: %v", err)
		}
	}
}

func patterns(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "\"*.p%d\",", i)
	}
	return b.String()
}

func names(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "n%d: int\n", i)
	}
	return b.String()
}

// A file for a later Sky says so, whatever else it contains.
func TestNewerFormat(t *testing.T) {
	for _, format := range []string{"2", "10", "99999999999999999999"} {
		_, err := Parse("x", []byte("dialect(\n  format = "+format+", name = $new, colour = \"red\")\nenum e:\n\t ? \"\"\""))
		if err == nil || !strings.Contains(err.Error(), "x:2:12: the file has format "+format) || !strings.HasSuffix(err.Error(), "so update Sky") {
			t.Errorf("format %s: %v", format, err)
		}
	}
	for _, format := range []string{"0", "01", "1.5", "-1"} {
		if _, err := Parse("x", []byte("dialect(format = "+format+", name = \"a\")")); err == nil || !strings.Contains(err.Error(), "the number of the format") {
			t.Errorf("format %s: %v", format, err)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(example))
	f.Add([]byte("dialect(name = \"a\")\nb: B\nclass B:\n    b: B\n    def d(self, /, x, *, e = 'x\\\n'):\n      \"e\""))
	f.Add([]byte("dialect(format = 2"))
	f.Fuzz(func(t *testing.T, src []byte) {
		file, err := Parse("x", src)
		if err != nil {
			var e *Error
			if !errors.As(err, &e) || e.Line < 1 || e.Col < 1 || e.Line > strings.Count(string(src), "\n")+1 {
				t.Fatalf("error without a valid position: %#v", err)
			}
			return
		}
		if !validName(file.Name) {
			t.Fatalf("name %q", file.Name)
		}
		check := func(decls []Decl) {
			for _, d := range decls {
				if d.Name == "" || strings.ContainsAny(d.Type, "\n\r") {
					t.Fatalf("declaration %+v", d)
				}
				for _, p := range d.Params {
					if p.Name == "" || strings.ContainsAny(p.Type+p.Default, "\n\r") {
						t.Fatalf("parameter %+v", p)
					}
				}
			}
		}
		check(file.Decls)
		for _, c := range file.Classes {
			check(c.Members)
		}
		if set, err := NewSet([]*File{file}, nil); err == nil {
			if set.Dialect(file.Name) == nil {
				t.Fatal("no dialect")
			}
		}
	})
}

// People who know Python stubs type these. Each message says what to write instead.
func TestStubHabits(t *testing.T) {
	const h = "dialect(name = \"a\")\n"
	for _, tt := range []struct{ text, want string }{
		{"import typing", `x:2:1: leave out "import": a dialect file needs no imports, because Sky knows the types`},
		{"from typing import Any", `x:2:1: leave out "from": a dialect file needs no imports`},
		{"class c:\n  import os", `x:3:3: leave out "import"`},
		{"@overload\ndef f(): ...", `x:2:1: leave out @overload and describe the function once, with a type such as int | str where it varies`},
		{"@typing.overload\ndef f(): ...", `x:2:1: leave out @overload and`},
		{"class c:\n  @property\n  def f(self) -> int: ...", `x:3:3: write a property as a value, such as size: int, without @property and def`},
		{"@other\ndef f(): ...", `x:2:1: leave out @other: a dialect file has no decorators`},
		{"@", `x:2:1: a dialect file has no decorators`},
		{"def f(a: int): ...\ndef f(a: str): ...", `x:3:1: f is already described in line 2: describe a function once, with a type such as int | str where it varies`},
		{"class c:\n  def f(): ...\n  def f(a): ...", `x:4:3: f is already described in line 3: describe a function once`},
		{"def f(): pass", `x:2:10: write "..." and not "pass"`},
		{"def f():\n  pass", `x:3:3: write "..." and not "pass"`},
		{"def f():\n  \"doc\"\n  pass", `x:4:3: write "..." and not "pass"`},
		{"class c: pass", `x:2:10: write "..." and not "pass"`},
		{"class c:\n  pass", `x:3:3: write "..." and not "pass"`},
		{"pass", `x:2:1: write "..." and not "pass"`},
		{"a: Optional[str]", `x:2:4: unknown type Optional: write str | None and not Optional[str]`},
		{"a: list[Union[int, str]]", `x:2:9: unknown type Union: write int | str and not Union[int, str]`},
		{"a: Mapping[str, int]", `x:2:4: unknown type Mapping: write dict[str, int] and not Mapping[str, int]`},
		{"a: object", `x:2:4: unknown type object: write Any, or describe a class if it has members`},
		{"a: Dict[str, int]", `x:2:4: unknown type Dict: write dict`},
	} {
		f, err := Parse("x", []byte(h+tt.text))
		if err == nil {
			_, err = NewSet([]*File{f}, nil)
		}
		if err == nil || !strings.HasPrefix(err.Error(), tt.want) {
			t.Errorf("%q:\ngot  %v\nwant %s", tt.text, err, tt.want)
		}
	}
	// A class of the file with such a name is a type like any other.
	f, err := Parse("x", []byte(h+"a: Optional\nclass Optional: ..."))
	if err == nil {
		_, err = NewSet([]*File{f}, nil)
	}
	if err != nil {
		t.Error(err)
	}
}

func TestPositionalOnly(t *testing.T) {
	f, err := Parse("x", []byte("dialect(name = \"a\")\ndef f(a, b, c = 1, /, d = 2, *, e): ...\nclass C:\n  def g(self, a, b, /, c): ..."))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		params []Param
		want   string
	}{{f.Decls[0].Params, "a/ b/ c/ d e"}, {f.Classes[0].Members[0].Params, "a/ b/ c"}} {
		var got []string
		for _, p := range tt.params {
			if p.PositionalOnly {
				p.Name += "/"
			}
			got = append(got, p.Name)
		}
		if text := strings.Join(got, " "); text != tt.want {
			t.Errorf("got %q, want %q", text, tt.want)
		}
	}
}

func TestParse_BareCRInStringExpressionCollapsed(t *testing.T) {
	src := "dialect(name = \"a\")\ndef f(x: \"T\rU\" = \"a\rb\") -> \"R\rS\": ...\n"
	f, err := Parse("x.pyi", []byte(src))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	d := f.Decls[0]
	if strings.ContainsAny(d.Type, "\n\r") {
		t.Errorf("return type contains line break: %q", d.Type)
	}
	p := d.Params[0]
	if strings.ContainsAny(p.Type, "\n\r") {
		t.Errorf("param type contains line break: %q", p.Type)
	}
	if strings.ContainsAny(p.Default, "\n\r") {
		t.Errorf("param default contains line break: %q", p.Default)
	}
}

func TestValidationAndLexerBoundaries(t *testing.T) {
	// validName boundaries: 64 valid, 65 invalid, leading 'a'/'z' valid, leading '_'/'0'/'A' invalid.
	if !validName("a") || !validName("z") || !validName(strings.Repeat("a", 64)) {
		t.Error("validName rejected valid names at boundaries")
	}
	for _, bad := range []string{"", strings.Repeat("a", 65), "0abc", "_abc", "Abc", "-abc"} {
		if validName(bad) {
			t.Errorf("validName(%q) = true, want false", bad)
		}
	}

	// checkLoadSuffix, checkRootFile, checkFilePattern at maxPattern and control-char boundaries.
	exactSuffix := "." + strings.Repeat("a", maxPattern-1)
	if msg := checkLoadSuffix(exactSuffix); msg != "" {
		t.Errorf("checkLoadSuffix(exact %d) = %q, want valid", len(exactSuffix), msg)
	}
	if msg := checkLoadSuffix("." + strings.Repeat("a", maxPattern)); msg == "" {
		t.Error("checkLoadSuffix(maxPattern+1) accepted")
	}
	if msg := checkLoadSuffix(".\x1fext"); msg == "" {
		t.Error("checkLoadSuffix(control char) accepted")
	}
	if msg := checkLoadSuffix(".a b"); msg != "" {
		t.Errorf("checkLoadSuffix(space) = %q, want valid", msg)
	}

	exactName := strings.Repeat("a", maxPattern)
	if msg := checkRootFile(exactName); msg != "" {
		t.Errorf("checkRootFile(exact) = %q, want valid", msg)
	}
	if msg := checkRootFile("a\x1fb"); msg == "" {
		t.Error("checkRootFile(control char) accepted")
	}
	if msg := checkRootFile("a b"); msg != "" {
		t.Errorf("checkRootFile(space) = %q, want valid", msg)
	}
	if msg := checkFilePattern(exactName); msg != "" {
		t.Errorf("checkFilePattern(exact) = %q, want valid", msg)
	}
	if msg := checkFilePattern("a\x1fb"); msg == "" {
		t.Error("checkFilePattern(control char) accepted")
	}
	if msg := checkFilePattern("a b"); msg != "" {
		t.Errorf("checkFilePattern(space) = %q, want valid", msg)
	}

	// isIdentifier digit boundary ('0' and '9').
	if isIdentifier("0a") || isIdentifier("9a") || !isIdentifier("a09") || !isIdentifier("_0") {
		t.Error("isIdentifier boundary failed")
	}

	// Reversed syntax conflict ("no_set" before "set").
	if _, err := Parse("x.pyi", []byte(`dialect(name = "a", syntax = ["no_set", "set"])`)); err == nil || !strings.Contains(err.Error(), `syntax has both "set" and "no_set"`) {
		t.Errorf("reversed set/no_set = %v", err)
	}

	// Exact maxSize file is accepted.
	prefix := "dialect(name = \"a\")\n#"
	exactSrc := prefix + strings.Repeat("x", maxSize-len(prefix))
	if _, err := Parse("x.pyi", []byte(exactSrc)); err != nil {
		t.Errorf("Parse(exact maxSize) = %v, want nil", err)
	}

	// String escapes, line continuations, raw strings, and non-ASCII after backslash.
	docSrc := "dialect(name = \"a\")\ndef f():\n    \"a\\nb\\tc\\\\d\\q\\é\\\n    e\"\ndef g():\n    r\"a\\nb\\\nc\"\n# trailing comment\r\n"
	f, err := Parse("x.pyi", []byte(docSrc))
	if err != nil {
		t.Fatalf("Parse escapes failed: %v", err)
	}
	if want := "a\nb\tc\\d\\q\\é    e"; f.Decls[0].Doc != want {
		t.Errorf("normal string doc = %q, want %q", f.Decls[0].Doc, want)
	}
	if want := "a\\nb\\\nc"; f.Decls[1].Doc != want {
		t.Errorf("raw string doc = %q, want %q", f.Decls[1].Doc, want)
	}

	// shorten boundary at 100 vs 101 bytes.
	s100 := strings.Repeat("a", 100)
	if got := shorten(s100); got != s100 {
		t.Errorf("shorten(100) = %q, want unchanged", got)
	}
	if got := shorten(s100 + "b"); got != s100+"..." {
		t.Errorf("shorten(101) = %q, want truncated", got)
	}
}
