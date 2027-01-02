package docgen

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestExtractFile(t *testing.T) {
	src := []byte(`"""Module docstring.

This is the module description.
"""

def public_func(name, count=1):
    """A public function.

    Does something useful.

    Args:
        name: The name parameter.
        count: How many times. Defaults to 1.

    Returns:
        A string result.

    Example:
        result = public_func("test", 3)
    """
    pass

def _private_func():
    """A private function."""
    pass

MY_CONSTANT = 42
_PRIVATE_VAR = "hidden"
`)

	doc, err := ExtractFile("test.star", src, DefaultOptions())
	if err != nil {
		t.Fatalf("ExtractFile failed: %v", err)
	}

	// Check module docstring
	if !strings.Contains(doc.Docstring, "Module docstring") {
		t.Errorf("expected module docstring, got %q", doc.Docstring)
	}

	// Check functions (should only have public)
	if len(doc.Functions) != 1 {
		t.Errorf("expected 1 public function, got %d", len(doc.Functions))
	}

	if doc.Functions[0].Name != "public_func" {
		t.Errorf("expected public_func, got %s", doc.Functions[0].Name)
	}

	// Check function params
	fn := doc.Functions[0]
	if len(fn.Params) != 2 {
		t.Errorf("expected 2 params, got %d", len(fn.Params))
	}

	if fn.Params[0].Name != "name" || fn.Params[0].HasDefault {
		t.Errorf("unexpected first param: %+v", fn.Params[0])
	}

	if fn.Params[1].Name != "count" || !fn.Params[1].HasDefault {
		t.Errorf("unexpected second param: %+v", fn.Params[1])
	}

	// Check globals (should only have public)
	if len(doc.Globals) != 1 {
		t.Errorf("expected 1 public global, got %d", len(doc.Globals))
	}

	if doc.Globals[0].Name != "MY_CONSTANT" {
		t.Errorf("expected MY_CONSTANT, got %s", doc.Globals[0].Name)
	}
}

func TestExtractFileWithPrivate(t *testing.T) {
	src := []byte(`
def public():
    pass

def _private():
    pass
`)

	opts := Options{IncludePrivate: true}
	doc, err := ExtractFile("test.star", src, opts)
	if err != nil {
		t.Fatalf("ExtractFile failed: %v", err)
	}

	if len(doc.Functions) != 2 {
		t.Errorf("expected 2 functions with IncludePrivate, got %d", len(doc.Functions))
	}
}

func TestParseDocstring(t *testing.T) {
	docstring := `Short summary.

This is a longer description that spans
multiple lines.

Args:
    name: The name to use.
    count: How many times to repeat.
        Can be any positive integer.

Returns:
    A formatted string.

Raises:
    ValueError: If count is negative.

Example:
    result = my_func("test", 3)
    print(result)

Note:
    This is a note about the function.
`

	parsed := ParseDocstring(docstring)

	if parsed.Summary != "Short summary." {
		t.Errorf("unexpected summary: %q", parsed.Summary)
	}

	if !strings.Contains(parsed.Description, "longer description") {
		t.Errorf("unexpected description: %q", parsed.Description)
	}

	if len(parsed.Args) != 2 {
		t.Errorf("expected 2 args, got %d", len(parsed.Args))
	}

	if parsed.Args["name"] != "The name to use." {
		t.Errorf("unexpected name arg: %q", parsed.Args["name"])
	}

	if !strings.Contains(parsed.Args["count"], "positive integer") {
		t.Errorf("unexpected count arg: %q", parsed.Args["count"])
	}

	if !strings.Contains(parsed.Returns, "formatted string") {
		t.Errorf("unexpected returns: %q", parsed.Returns)
	}

	if parsed.Raises["ValueError"] != "If count is negative." {
		t.Errorf("unexpected raises: %q", parsed.Raises["ValueError"])
	}

	if !strings.Contains(parsed.Example, "my_func") {
		t.Errorf("unexpected example: %q", parsed.Example)
	}

	if !strings.Contains(parsed.Note, "note about") {
		t.Errorf("unexpected note: %q", parsed.Note)
	}
}

func TestParseArgsDirectly(t *testing.T) {
	// Test parseArgsSection directly with known content
	content := `    name: The name to use.
    count: How many times to repeat.
        Can be any positive integer.`

	args := parseArgsSection(content)

	if len(args) != 2 {
		t.Errorf("expected 2 args, got %d: %v", len(args), args)
	}

	if args["name"] != "The name to use." {
		t.Errorf("name = %q", args["name"])
	}

	if !strings.Contains(args["count"], "positive integer") {
		t.Errorf("count = %q", args["count"])
	}
}

func TestParseDocstringNoSections(t *testing.T) {
	docstring := "Just a simple description with no sections."

	parsed := ParseDocstring(docstring)

	if parsed.Summary != docstring {
		t.Errorf("unexpected summary: %q", parsed.Summary)
	}

	if len(parsed.Args) != 0 {
		t.Errorf("expected no args, got %d", len(parsed.Args))
	}
}

func TestRenderMarkdown(t *testing.T) {
	doc := &ModuleDoc{
		File:      "example.star",
		Docstring: "Example module.",
		Functions: []FunctionDoc{
			{
				Name:      "greet",
				Docstring: "Greet someone.\n\nArgs:\n    name: Who to greet.",
				Params: []ParamDoc{
					{Name: "name"},
				},
				Line: 5,
			},
		},
		Globals: []GlobalDoc{
			{Name: "VERSION", Value: `"1.0.0"`, Line: 1},
		},
	}

	// Parse the docstring
	doc.Functions[0].Parsed = ParseDocstring(doc.Functions[0].Docstring)

	var buf bytes.Buffer
	err := RenderMarkdown(&buf, doc, DefaultMarkdownOptions())
	if err != nil {
		t.Fatalf("RenderMarkdown failed: %v", err)
	}

	output := buf.String()

	// Check for expected content
	checks := []string{
		"# example.star",
		"Example module.",
		"## Functions",
		"### `greet`",
		"def greet(name)",
		"Greet someone.",
		"**Arguments:**",
		"| `name` |",
		"## Variables",
		"### `VERSION`",
	}

	for _, check := range checks {
		if !strings.Contains(output, check) {
			t.Errorf("expected output to contain %q", check)
		}
	}
}

func TestHasDocumentation(t *testing.T) {
	tests := []struct {
		name   string
		parsed *ParsedDocstring
		want   bool
	}{
		{"nil", nil, false},
		{"empty", &ParsedDocstring{}, false},
		{"summary only", &ParsedDocstring{Summary: "test"}, true},
		{"args only", &ParsedDocstring{Args: map[string]string{"a": "b"}}, true},
		{"returns only", &ParsedDocstring{Returns: "something"}, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.parsed.HasDocumentation()
			if got != tc.want {
				t.Errorf("HasDocumentation() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSplitArgKey(t *testing.T) {
	for key, want := range map[string][2]string{
		"x":                    {"x", ""},
		"x (int)":              {"x", "int"},
		"x(int)":               {"x", "int"},
		"**kwargs (dict)":      {"**kwargs", "dict"},
		"x (int, optional)":    {"x", "int, optional"},
		"x (list[(int, str)])": {"x", "list[(int, str)]"},
		"x ()":                 {"x", ""},
		"x (int":               {"x (int", ""},
		"x (int) or so":        {"x (int) or so", ""},
		"see f (x)":            {"see f (x)", ""},
		"2x (int)":             {"2x (int)", ""},
		"***x (int)":           {"***x (int)", ""},
		"(int)":                {"(int)", ""},
	} {
		if name, typ := splitArgKey(key); name != want[0] || typ != want[1] {
			t.Errorf("%q: got %q and %q, want %q", key, name, typ, want)
		}
	}
}

func TestArgTypes(t *testing.T) {
	// The Args section wins over an extra one, in any order.
	got := ParseDocstring("Keyword Args:\n    a (x): one\n    b (y): two\n\nArgs:\n    a (z): three\n").ArgTypes
	if len(got) != 2 || got["a"] != "z" || got["b"] != "y" {
		t.Errorf("got %v", got)
	}
}

func TestExtractFile_ReassignedGlobalsNotDuplicated(t *testing.T) {
	src := `X = 1
X += 2
X = 3
Y = []
Y += [1]
`
	doc, err := ExtractFile("a.bzl", []byte(src), DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Globals) != 2 {
		t.Fatalf("got %d globals, want 2: %+v", len(doc.Globals), doc.Globals)
	}
}

func TestExtractFile_DestructuredGlobals(t *testing.T) {
	src := `A, B = 1, 2
[D] = [3]
(E, [F, _G]) = (4, [5, 6])
H, I = pair()
s.x, d[0], J = 1, 2, 3
B = 7
(K) = 8
`
	for _, private := range []bool{false, true} {
		doc, err := ExtractFile("a.bzl", []byte(src), Options{IncludePrivate: private})
		if err != nil {
			t.Fatal(err)
		}

		var got []string
		for _, g := range doc.Globals {
			got = append(got, fmt.Sprintf("%s=%s:%d", g.Name, g.Value, g.Line))
		}

		want := []string{
			"A=1:1",
			"B=7:1",
			"D=3:2",
			"E=4:3",
			"F=5:3",
			"H=pair():4",
			"I=pair():4",
			"J=3:5",
			"K=8:7",
		}
		if private {
			want = slices.Insert(want, 5, "_G=6:3")
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("private=%v globals mismatch (-want +got):\n%s", private, diff)
		}
	}
}

func TestExtractFile_UnmatchedUnpackingKeepsTarget(t *testing.T) {
	tests := []struct {
		src  string
		want []string // name|target|value
	}{
		{
			src:  "x, _x = f()",
			want: []string{"x|(x, _x)|f()", "_x|(x, _x)|f()"},
		},
		{
			src:  "a, b = d",
			want: []string{"a|(a, b)|d", "b|(a, b)|d"},
		},
		{
			src:  "A, B = 1, 2, 3",
			want: []string{"A|(A, B)|(1, 2, 3)", "B|(A, B)|(1, 2, 3)"},
		},
		{
			src:  "[a] = d",
			want: []string{"a|[a]|d"},
		},
		{
			src:  "s.x, b = f()",
			want: []string{"b|(s.x, b)|f()"},
		},
		{
			// The whole left side is kept, not the inner one that might match.
			src: "(a, b), c, d = (1, 2)",
			want: []string{
				"a|((a, b), c, d)|(1, 2)",
				"b|((a, b), c, d)|(1, 2)",
				"c|((a, b), c, d)|(1, 2)",
				"d|((a, b), c, d)|(1, 2)",
			},
		},
		{
			// Matched at the outer level, not at the inner one.
			src:  "a, (b, c) = (1, f())",
			want: []string{"a||1", "b|(b, c)|f()", "c|(b, c)|f()"},
		},
		{
			src:  "a, b = 1, 2",
			want: []string{"a||1", "b||2"},
		},
		{
			// Reassignment replaces the target, also with none.
			src: `a = 1
a, b = f()`,
			want: []string{"a|(a, b)|f()", "b|(a, b)|f()"},
		},
		{
			src: `a, b = f()
a = 1`,
			want: []string{"a||1", "b|(a, b)|f()"},
		},
		{
			// An augmented assignment does not redefine a global.
			src: `X = 1
X += 2`,
			want: []string{"X||1"},
		},
	}

	for _, tc := range tests {
		doc, err := ExtractFile("a.bzl", []byte(tc.src), Options{IncludePrivate: true})
		if err != nil {
			t.Fatal(err)
		}

		var got []string
		for _, g := range doc.Globals {
			got = append(got, g.Name+"|"+g.Target+"|"+g.Value)
		}
		if diff := cmp.Diff(tc.want, got); diff != "" {
			t.Errorf("%q globals mismatch (-want +got):\n%s", tc.src, diff)
		}
	}
}
