package docgen

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestParseDocstring_AliasedSectionsDeterministic(t *testing.T) {
	doc := "Summary.\n\nNote:\n    first\n\nNotes:\n    second\n\nArgs:\n    a: one\n\nArguments:\n    b: two\n"
	for i := 0; i < 50; i++ {
		p := ParseDocstring(doc)
		if p.Note != "second" {
			t.Fatalf("run %d: Note = %q, want %q (last alias wins)", i, p.Note, "second")
		}
		if _, ok := p.Args["b"]; !ok || len(p.Args) != 1 {
			t.Fatalf("run %d: Args = %v, want only b", i, p.Args)
		}
	}
}

func TestToAnchorKeepsUnderscores(t *testing.T) {
	if got := toAnchor("My_Func"); got != "my_func" {
		t.Errorf("toAnchor = %q, want my_func", got)
	}
}

func TestParseDocstring_TypedArgs(t *testing.T) {
	p := ParseDocstring("Summary.\n\nArgs:\n    name (str): the name\n    count (int, optional): how many\n")
	if p.Args["name"] != "the name" {
		t.Errorf("Args = %v", p.Args)
	}
	if p.Args["count"] != "how many" {
		t.Errorf("Args = %v", p.Args)
	}
}

func TestParseDocstring_ExtraSections(t *testing.T) {
	p := ParseDocstring("Summary.\n\nWarning:\n    careful\n\nTodo:\n    fix it\n\nSee Also:\n    other_fn\n\nDeprecated:\n    use new_fn\n")
	if p.Warning != "careful" || p.Todo != "fix it" || p.SeeAlso != "other_fn" || p.Deprecated != "use new_fn" {
		t.Errorf("sections dropped: %+v", p)
	}
}

func TestExtractFile_ReassignedGlobalsNotDuplicated(t *testing.T) {
	src := "X = 1\nX += 2\nX = 3\nY = []\nY += [1]\n"
	doc, err := ExtractFile("a.bzl", []byte(src), DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Globals) != 2 {
		t.Fatalf("got %d globals, want 2: %+v", len(doc.Globals), doc.Globals)
	}
}

func TestRenderMarkdown_UndeclaredArgsDeterministic(t *testing.T) {
	src := "def f():\n    \"\"\"Sum.\n\n    Args:\n        d: d\n        c: c\n        b: b\n        a: a\n    \"\"\"\n    pass\n"
	doc, err := ExtractFile("a.bzl", []byte(src), DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	var first string
	for i := 0; i < 20; i++ {
		var buf bytes.Buffer
		if err := RenderMarkdown(&buf, doc, DefaultMarkdownOptions()); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = buf.String()
			if strings.Index(first, "`a`") > strings.Index(first, "`b`") {
				t.Errorf("args not sorted:\n%s", first)
			}
		} else if buf.String() != first {
			t.Fatal("nondeterministic output")
		}
	}
}

func TestIssue218Escaping(t *testing.T) {
	for _, in := range []string{"\\`<script>alert(1)</script>`", "    ```\n<script>alert(1)</script>\n", "```code```\n<script>alert(1)</script>\n"} {
		got := escapeBlock(in)
		if strings.Contains(got, "<script>") {
			t.Errorf("unsafe output for %q: %q", in, got)
		}
	}
}

func TestIssue218Sections(t *testing.T) {
	p := ParseDocstring("Summary.\n\nArgs:\n    name: value\n        Note: inner\n\nExample:\n    ```\n    Warning: code\n    ```\n\nYield:\n    item\n")
	if p.Yields != "item" || p.Warning != "" || p.Note != "" || !strings.Contains(p.Args["name"], "Note: inner") || !strings.Contains(p.Example, "Warning: code") {
		t.Errorf("sections = %+v", p)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestIssue218RenderErrorsAndAnchors(t *testing.T) {
	doc := &ModuleDoc{File: "x.bzl", Functions: []FunctionDoc{{Name: "__init__"}}}
	if err := RenderMarkdown(failWriter{}, doc, DefaultMarkdownOptions()); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("error = %v", err)
	}
	var buf bytes.Buffer
	opts := DefaultMarkdownOptions()
	opts.Title = "__init__"
	if err := RenderMarkdown(&buf, doc, opts); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); !strings.Contains(got, "[`__init__`](#__init__-1)") || !strings.Contains(got, "### `__init__`") {
		t.Errorf("output = %s", got)
	}
}

func TestSectionsIgnoreTopLevelFence(t *testing.T) {
	p := ParseDocstring("Summary.\n\n```text\nWarning: example\n```\n\nYield: actual\n")
	if p.Warning != "" || p.Yields != "actual" || !strings.Contains(p.Description, "Warning: example") {
		t.Errorf("sections = %+v", p)
	}
}

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) { return len(p) / 2, nil }
func TestRenderMarkdownShortWrite(t *testing.T) {
	if err := RenderMarkdown(shortWriter{}, &ModuleDoc{File: "x"}, DefaultMarkdownOptions()); !errors.Is(err, io.ErrShortWrite) {
		t.Errorf("error = %v", err)
	}
}

func TestTitleSlugMatchesPlainHeading(t *testing.T) {
	doc := &ModuleDoc{File: "ignored", Functions: []FunctionDoc{{Name: "foo"}}}
	var b bytes.Buffer
	opts := DefaultMarkdownOptions()
	opts.Title = "foo!"
	if err := RenderMarkdown(&b, doc, opts); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "[`foo`](#foo-1)") {
		t.Errorf("output = %s", b.String())
	}
	if got := escapeTitle("__init__"); got != `\_\_init\_\_` {
		t.Errorf("escaped title = %q", got)
	}
}

func TestIssue218NestedFenceEscape(t *testing.T) {
	in := "- item\n  ```\n<script>alert(1)</script>\n"
	if got := escapeBlock(in); strings.Contains(got, "<script>") {
		t.Errorf("unsafe nested fence: %q", got)
	}
}

func TestFenceCloseCommonMarkWhitespace(t *testing.T) {
	if fenceClose("```\u00a0", "```") {
		t.Fatal("non-ASCII whitespace closes fence")
	}
	if !fenceClose(" ```\t ", "```") {
		t.Fatal("ASCII whitespace must close fence")
	}
}

func TestTitleSlugLineBreakNormalization(t *testing.T) {
	if got := toAnchor("foo\nbar"); got != "foo-bar" {
		t.Errorf("slug = %q", got)
	}
}

func TestIssue218ListBoundaryEscaping(t *testing.T) {
	for _, in := range []string{
		"paragraph\n- item\n  ```\n<script>alert(1)</script>\n",
		"- `text\n<script>alert(1)</script>\n`\n",
	} {
		if got := escapeBlock(in); strings.Contains(got, "<script>") {
			t.Errorf("unsafe list boundary: %q", got)
		}
	}
}

func TestIssue218HTMLBlockInterruptsSpan(t *testing.T) {
	in := "`text\n<script>alert(1)</script>\n`\n"
	if got := escapeBlock(in); strings.Contains(got, "<script>") {
		t.Errorf("unsafe block boundary: %q", got)
	}
}

func TestReturnsAndYieldsRemainDistinct(t *testing.T) {
	doc := "Summary.\n\nReturns:\n    result value\n\nYields:\n    generated values\n"
	p := ParseDocstring(doc)
	if p.Returns != "result value" || p.Yields != "generated values" {
		t.Fatalf("parsed=%+v", p)
	}
	var out bytes.Buffer
	renderParsedDocstring(&out, FunctionDoc{Parsed: p})
	for _, want := range []string{"**Returns:**", "result value", "**Yields:**", "generated values"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in %s", want, out.String())
		}
	}
}

// A line dedented to column 0 after indented content ends the section; its
// text joins the description instead of becoming an argument.
func TestParseDocstringDedentEndsSection(t *testing.T) {
	p := ParseDocstring("S.\n\nArgs:\n  a: first\n\nThis follows the section: not an argument.\nMore prose.\n\nReturns:\n  a value\n\nAfter returns.\n")
	if len(p.Args) != 1 || p.Args["a"] != "first" {
		t.Errorf("Args = %q", p.Args)
	}
	if p.Returns != "a value" {
		t.Errorf("Returns = %q", p.Returns)
	}
	want := "This follows the section: not an argument.\nMore prose.\n\nAfter returns."
	if p.Summary != "S." || p.Description != want {
		t.Errorf("Summary = %q, Description = %q, want %q", p.Summary, p.Description, want)
	}

	p = ParseDocstring("S.\n\nLonger.\n\nRaises:\n  E: bad\nTail.\n")
	if len(p.Raises) != 1 || p.Raises["E"] != "bad" || p.Description != "Longer.\n\nTail." {
		t.Errorf("Raises = %q, Description = %q", p.Raises, p.Description)
	}
}

func TestParseDocstringKeepsUnindentedSections(t *testing.T) {
	// Entries written at the header's own indentation.
	p := ParseDocstring("S.\n\nArgs:\na: first\n    more\nb: second\n\nReturns:\nvalue\n\nstill the value\n")
	if len(p.Args) != 2 || p.Args["a"] != "first\nmore" || p.Args["b"] != "second" || p.Description != "" {
		t.Errorf("Args = %q, Description = %q", p.Args, p.Description)
	}
	if p.Returns != "value\n\nstill the value" {
		t.Errorf("Returns = %q", p.Returns)
	}

	// Text on the header line, wrapped without indentation.
	p = ParseDocstring("S.\n\nDeprecated: use g\ninstead.\n")
	if p.Deprecated != "use g\ninstead." || p.Description != "" {
		t.Errorf("Deprecated = %q, Description = %q", p.Deprecated, p.Description)
	}

	// A header inside a barely indented fence is still code.
	p = ParseDocstring("S.\n\nExample:\n  ```\nWarning: code\nflush\n  ```\n")
	if p.Warning != "" || p.Description != "" || !strings.Contains(p.Example, "flush") {
		t.Errorf("Warning = %q, Description = %q, Example = %q", p.Warning, p.Description, p.Example)
	}

	// Column 0 lines inside an indented code fence are code.
	p = ParseDocstring("S.\n\nExample:\n    ```\n    x = \"\"\"\ny\n\"\"\"\n    ```\n\nTail.\n")
	if !strings.Contains(p.Example, "\ny\n") || !strings.HasSuffix(p.Example, "```") {
		t.Errorf("Example = %q", p.Example)
	}
	if p.Description != "Tail." {
		t.Errorf("Description = %q", p.Description)
	}
}

func TestExtractFile_DestructuredGlobals(t *testing.T) {
	src := "A, B = 1, 2\n" +
		"[D] = [3]\n" +
		"(E, [F, _G]) = (4, [5, 6])\n" +
		"H, I = pair()\n" +
		"s.x, d[0], J = 1, 2, 3\n" +
		"B = 7\n" +
		"(K) = 8\n"
	for _, private := range []bool{false, true} {
		doc, err := ExtractFile("a.bzl", []byte(src), Options{IncludePrivate: private})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, g := range doc.Globals {
			got = append(got, fmt.Sprintf("%s=%s:%d", g.Name, g.Value, g.Line))
		}
		want := []string{"A=1:1", "B=7:1", "D=3:2", "E=4:3", "F=5:3", "H=pair():4", "I=pair():4", "J=3:5", "K=8:7"}
		if private {
			want = slices.Insert(want, 5, "_G=6:3")
		}
		if !slices.Equal(got, want) {
			t.Errorf("private=%v: globals = %q, want %q", private, got, want)
		}
	}
}

func TestParseDocstring_ExtraArgSectionsMerge(t *testing.T) {
	for _, header := range []string{"Keyword Args", "Keyword Arguments", "Other Parameters", "Optional Args"} {
		p := ParseDocstring("S.\n\nArgs:\n  a: first\n\n" + header + ":\n  b: second\n\nTail.\n")
		want := map[string]string{"a": "first", "b": "second"}
		if !maps.Equal(p.Args, want) || p.ArgsText != "" || p.Description != "Tail." {
			t.Errorf("%s: Args = %q, ArgsText = %q, Description = %q", header, p.Args, p.ArgsText, p.Description)
		}
	}

	// The Args section wins over an extra section wherever it is written,
	// unless it says nothing. Among extra sections the later one wins. Free
	// text is kept, the Args section's first.
	p := ParseDocstring("S.\n\nKeyword Args:\n  Passed on.\n  a: extra\n  b: early\n  c: filled\n\n" +
		"Args:\n  Intro.\n  a: main\n  c:\n\nOptional Args:\n  b: late\n")
	want := map[string]string{"a": "main", "b": "late", "c": "filled"}
	if !maps.Equal(p.Args, want) || p.ArgsText != "Intro.\n\nPassed on." {
		t.Errorf("Args = %q, ArgsText = %q", p.Args, p.ArgsText)
	}
}

func TestExtractFile_UnmatchedUnpackingKeepsTarget(t *testing.T) {
	for _, tc := range []struct {
		src  string
		want []string // name|target|value
	}{
		{"x, _x = f()", []string{"x|(x, _x)|f()", "_x|(x, _x)|f()"}},
		{"a, b = d", []string{"a|(a, b)|d", "b|(a, b)|d"}},
		{"A, B = 1, 2, 3", []string{"A|(A, B)|(1, 2, 3)", "B|(A, B)|(1, 2, 3)"}},
		{"[a] = d", []string{"a|[a]|d"}},
		{"s.x, b = f()", []string{"b|(s.x, b)|f()"}},
		// The whole left side is kept, not the inner one that might match.
		{"(a, b), c, d = (1, 2)", []string{"a|((a, b), c, d)|(1, 2)", "b|((a, b), c, d)|(1, 2)", "c|((a, b), c, d)|(1, 2)", "d|((a, b), c, d)|(1, 2)"}},
		// Matched at the outer level, not at the inner one.
		{"a, (b, c) = (1, f())", []string{"a||1", "b|(b, c)|f()", "c|(b, c)|f()"}},
		{"a, b = 1, 2", []string{"a||1", "b||2"}},
		// Reassignment replaces the target, also with none.
		{"a = 1\na, b = f()", []string{"a|(a, b)|f()", "b|(a, b)|f()"}},
		{"a, b = f()\na = 1", []string{"a||1", "b|(a, b)|f()"}},
		// An augmented assignment does not redefine a global.
		{"X = 1\nX += 2", []string{"X||1"}},
	} {
		doc, err := ExtractFile("a.bzl", []byte(tc.src), Options{IncludePrivate: true})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, g := range doc.Globals {
			got = append(got, g.Name+"|"+g.Target+"|"+g.Value)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%q: globals = %q, want %q", tc.src, got, tc.want)
		}
	}
}

func TestRenderMarkdown_GlobalTarget(t *testing.T) {
	doc, err := ExtractFile("a.bzl", []byte("x, _x = f()\ny = 1\n"), DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := RenderMarkdown(&out, doc, DefaultMarkdownOptions()); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"### `x`", "\n(x, _x) = f()\n", "\ny = 1\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	data, err := json.Marshal(doc.Globals)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(data), `"Target":`); got != 1 {
		t.Errorf("target fields = %d in %s", got, data)
	}
}

// Each section decides on its own whether its content is indented and whether
// it is inside a code fence.
func TestParseDocstringSectionStateResets(t *testing.T) {
	for name, doc := range map[string]string{
		"style after unindented": "S.\n\nReturns:\nvalue\n\nNote:\n    n\n\nTail.\n",
		"unclosed code fence":    "S.\n\nExample:\n    ```\n    x\n\nNote:\n    n\n\nTail.\n",
	} {
		p := ParseDocstring(doc)
		if p.Note != "n" || p.Description != "Tail." {
			t.Errorf("%s: Note = %q, Description = %q", name, p.Note, p.Description)
		}
	}
	p := ParseDocstring("S.\n\nReturns:\n    value\n\nNote:\nfirst\n\nstill the note\n")
	if p.Note != "first\n\nstill the note" || p.Description != "" {
		t.Errorf("Note = %q, Description = %q", p.Note, p.Description)
	}
}

// A fence indented by at most three spaces is closed by the outer fence state
// alone, so it must not also open the section's code fence.
func TestParseDocstringShallowFenceInSection(t *testing.T) {
	p := ParseDocstring("S.\n\nExample:\n  x\n  ```\n  code\n  ```\n\nTail.\n")
	if p.Description != "Tail." || strings.Contains(p.Example, "Tail") {
		t.Errorf("Example = %q, Description = %q", p.Example, p.Description)
	}
}
