package docgen

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestParseDocstring_AliasedSectionsDeterministic(t *testing.T) {
	doc := `Summary.

Note:
    first

Notes:
    second

Args:
    a: one

Arguments:
    b: two
`
	wantArgs := map[string]string{"b": "two"}
	for i := range 50 {
		p := ParseDocstring(doc)
		if p.Note != "second" {
			t.Fatalf("run %d: Note = %q, want %q (last alias wins)", i, p.Note, "second")
		}
		if diff := cmp.Diff(wantArgs, p.Args); diff != "" {
			t.Fatalf("run %d: Args mismatch (-want +got):\n%s", i, diff)
		}
	}
}

func TestToAnchor_KeepsUnderscores(t *testing.T) {
	if got := toAnchor("My_Func"); got != "my_func" {
		t.Errorf("toAnchor(%q) = %q, want %q", "My_Func", got, "my_func")
	}
}

func TestParseDocstring_TypedArgs(t *testing.T) {
	doc := `Summary.

Args:
    name (str): the name
    count (int, optional): how many
`
	p := ParseDocstring(doc)
	want := map[string]string{
		"name":  "the name",
		"count": "how many",
	}
	if diff := cmp.Diff(want, p.Args); diff != "" {
		t.Errorf("Args mismatch (-want +got):\n%s", diff)
	}
}

func TestParseDocstring_ExtraSections(t *testing.T) {
	doc := `Summary.

Warning:
    careful

Todo:
    fix it

See Also:
    other_fn

Deprecated:
    use new_fn
`
	p := ParseDocstring(doc)
	want := &ParsedDocstring{
		Summary:    "Summary.",
		Warning:    "careful",
		Todo:       "fix it",
		SeeAlso:    "other_fn",
		Deprecated: "use new_fn",
		Args:       map[string]string{},
		ArgTypes:   map[string]string{},
		Raises:     map[string]string{},
	}
	if diff := cmp.Diff(want, p); diff != "" {
		t.Errorf("ParseDocstring() mismatch (-want +got):\n%s", diff)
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

func TestRenderMarkdown_UndeclaredArgsDeterministic(t *testing.T) {
	src := `def f():
    """Sum.

    Args:
        d: d
        c: c
        b: b
        a: a
    """
    pass
`
	doc, err := ExtractFile("a.bzl", []byte(src), DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}

	var first string
	for i := range 20 {
		var buf bytes.Buffer
		if err := RenderMarkdown(&buf, doc, DefaultMarkdownOptions()); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = buf.String()
			if strings.Index(first, "`a`") > strings.Index(first, "`b`") {
				t.Errorf("args not sorted:\n%s", first)
			}
		} else if diff := cmp.Diff(first, buf.String()); diff != "" {
			t.Fatalf("run %d: nondeterministic output (-first +run):\n%s", i, diff)
		}
	}
}

func TestEscapeBlock_EscapesHTMLOutsideValidFencesAndSpans(t *testing.T) {
	tests := []struct {
		name string
		in   string
	}{
		{
			name: "escaped backtick before script tag",
			in:   "\\`<script>alert(1)</script>`",
		},
		{
			name: "indented four-space fence",
			in:   "    ```\n<script>alert(1)</script>\n",
		},
		{
			name: "inline triple-backtick code span before script tag",
			in:   "```code```\n<script>alert(1)</script>\n",
		},
		{
			name: "nested list fence before unindented script tag",
			in:   "- item\n  ```\n<script>alert(1)</script>\n",
		},
		{
			name: "paragraph then list nested fence",
			in:   "paragraph\n- item\n  ```\n<script>alert(1)</script>\n",
		},
		{
			name: "list item inline span interrupted by HTML block",
			in:   "- `text\n<script>alert(1)</script>\n`\n",
		},
		{
			name: "top-level inline span interrupted by HTML block",
			in:   "`text\n<script>alert(1)</script>\n`\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := escapeBlock(tc.in); strings.Contains(got, "<script>") {
				t.Errorf("escapeBlock(%q) left raw <script>: %q", tc.in, got)
			}
		})
	}
}

func TestParseDocstring_IgnoresHeadersInsideIndentedArgsAndFences(t *testing.T) {
	doc := "Summary.\n\n" +
		"Args:\n" +
		"    name: value\n" +
		"        Note: inner\n\n" +
		"Example:\n" +
		"    ```\n" +
		"    Warning: code\n" +
		"    ```\n\n" +
		"Yield:\n" +
		"    item\n"

	p := ParseDocstring(doc)
	if p.Yields != "item" {
		t.Errorf("Yields = %q, want %q", p.Yields, "item")
	}
	if p.Warning != "" {
		t.Errorf("Warning = %q, want empty", p.Warning)
	}
	if p.Note != "" {
		t.Errorf("Note = %q, want empty", p.Note)
	}
	if !strings.Contains(p.Args["name"], "Note: inner") {
		t.Errorf("Args[name] = %q, want to contain %q", p.Args["name"], "Note: inner")
	}
	if !strings.Contains(p.Example, "Warning: code") {
		t.Errorf("Example = %q, want to contain %q", p.Example, "Warning: code")
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) { return len(p) / 2, nil }

func TestRenderMarkdown_PropagatesWriteErrors(t *testing.T) {
	doc := &ModuleDoc{
		File:      "x.bzl",
		Functions: []FunctionDoc{{Name: "__init__"}},
	}

	if err := RenderMarkdown(failWriter{}, doc, DefaultMarkdownOptions()); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("failWriter error = %v, want %v", err, io.ErrClosedPipe)
	}
	if err := RenderMarkdown(shortWriter{}, &ModuleDoc{File: "x"}, DefaultMarkdownOptions()); !errors.Is(err, io.ErrShortWrite) {
		t.Errorf("shortWriter error = %v, want %v", err, io.ErrShortWrite)
	}
}

func TestRenderMarkdown_DeduplicatesTitleAndFunctionAnchors(t *testing.T) {
	doc := &ModuleDoc{
		File:      "x.bzl",
		Functions: []FunctionDoc{{Name: "__init__"}},
	}
	opts := DefaultMarkdownOptions()
	opts.Title = "__init__"

	var buf bytes.Buffer
	if err := RenderMarkdown(&buf, doc, opts); err != nil {
		t.Fatal(err)
	}
	got := buf.String()
	if !strings.Contains(got, "[`__init__`](#__init__-1)") {
		t.Errorf("missing deduplicated anchor link in:\n%s", got)
	}
	if !strings.Contains(got, "### `__init__`") {
		t.Errorf("missing function heading in:\n%s", got)
	}
}

func TestParseDocstring_IgnoresHeadersInsideTopLevelFence(t *testing.T) {
	doc := "Summary.\n\n```text\nWarning: example\n```\n\nYield: actual\n"
	p := ParseDocstring(doc)
	if p.Warning != "" {
		t.Errorf("Warning = %q, want empty", p.Warning)
	}
	if p.Yields != "actual" {
		t.Errorf("Yields = %q, want %q", p.Yields, "actual")
	}
	if !strings.Contains(p.Description, "Warning: example") {
		t.Errorf("Description = %q, want fenced block preserved", p.Description)
	}
}

func TestTitleSlugMatchesPlainHeading(t *testing.T) {
	doc := &ModuleDoc{
		File:      "ignored",
		Functions: []FunctionDoc{{Name: "foo"}},
	}
	opts := DefaultMarkdownOptions()
	opts.Title = "foo!"

	var buf bytes.Buffer
	if err := RenderMarkdown(&buf, doc, opts); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "[`foo`](#foo-1)") {
		t.Errorf("output = %s", buf.String())
	}
	if got := escapeTitle("__init__"); got != `\_\_init\_\_` {
		t.Errorf("escapeTitle(__init__) = %q, want %q", got, `\_\_init\_\_`)
	}
}

func TestFenceClose_CommonMarkWhitespace(t *testing.T) {
	if fenceClose("```\u00a0", "```") {
		t.Fatal("non-ASCII whitespace must not close fence")
	}
	if !fenceClose(" ```\t ", "```") {
		t.Fatal("ASCII whitespace must close fence")
	}
}

func TestToAnchor_NormalizesLineBreaks(t *testing.T) {
	if got := toAnchor("foo\nbar"); got != "foo-bar" {
		t.Errorf("toAnchor = %q, want %q", got, "foo-bar")
	}
}

func TestReturnsAndYieldsRemainDistinct(t *testing.T) {
	doc := `Summary.

Returns:
    result value

Yields:
    generated values
`
	p := ParseDocstring(doc)
	if p.Returns != "result value" || p.Yields != "generated values" {
		t.Fatalf("parsed = %+v", p)
	}

	var out bytes.Buffer
	renderParsedDocstring(&out, FunctionDoc{Parsed: p})
	for _, want := range []string{"**Returns:**", "result value", "**Yields:**", "generated values"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
}

// A line dedented to column 0 after indented content ends the section; its
// text joins the description instead of becoming an argument.
func TestParseDocstring_DedentEndsSection(t *testing.T) {
	doc := `S.

Args:
  a: first

This follows the section: not an argument.
More prose.

Returns:
  a value

After returns.
`
	p := ParseDocstring(doc)
	if diff := cmp.Diff(map[string]string{"a": "first"}, p.Args); diff != "" {
		t.Errorf("Args mismatch (-want +got):\n%s", diff)
	}
	if p.Returns != "a value" {
		t.Errorf("Returns = %q, want %q", p.Returns, "a value")
	}
	wantDesc := "This follows the section: not an argument.\nMore prose.\n\nAfter returns."
	if p.Summary != "S." || p.Description != wantDesc {
		t.Errorf("Summary = %q, Description = %q, want %q", p.Summary, p.Description, wantDesc)
	}

	p = ParseDocstring(`S.

Longer.

Raises:
  E: bad
Tail.
`)
	if diff := cmp.Diff(map[string]string{"E": "bad"}, p.Raises); diff != "" {
		t.Errorf("Raises mismatch (-want +got):\n%s", diff)
	}
	if p.Description != "Longer.\n\nTail." {
		t.Errorf("Description = %q, want %q", p.Description, "Longer.\n\nTail.")
	}
}

func TestParseDocstring_KeepsUnindentedSections(t *testing.T) {
	t.Run("entries at header indentation", func(t *testing.T) {
		p := ParseDocstring(`S.

Args:
a: first
    more
b: second

Returns:
value

still the value
`)
		wantArgs := map[string]string{
			"a": "first\nmore",
			"b": "second",
		}
		if diff := cmp.Diff(wantArgs, p.Args); diff != "" {
			t.Errorf("Args mismatch (-want +got):\n%s", diff)
		}
		if p.Description != "" {
			t.Errorf("Description = %q, want empty", p.Description)
		}
		if p.Returns != "value\n\nstill the value" {
			t.Errorf("Returns = %q, want %q", p.Returns, "value\n\nstill the value")
		}
	})

	t.Run("text wrapped from header line without indentation", func(t *testing.T) {
		p := ParseDocstring("S.\n\nDeprecated: use g\ninstead.\n")
		if p.Deprecated != "use g\ninstead." || p.Description != "" {
			t.Errorf("Deprecated = %q, Description = %q", p.Deprecated, p.Description)
		}
	})

	t.Run("header inside barely indented fence stays code", func(t *testing.T) {
		p := ParseDocstring("S.\n\nExample:\n  ```\nWarning: code\nflush\n  ```\n")
		if p.Warning != "" || p.Description != "" || !strings.Contains(p.Example, "flush") {
			t.Errorf("Warning = %q, Description = %q, Example = %q", p.Warning, p.Description, p.Example)
		}
	})

	t.Run("column-0 lines inside indented code fence stay code", func(t *testing.T) {
		p := ParseDocstring("S.\n\nExample:\n    ```\n    x = \"\"\"\ny\n\"\"\"\n    ```\n\nTail.\n")
		if !strings.Contains(p.Example, "\ny\n") || !strings.HasSuffix(p.Example, "```") {
			t.Errorf("Example = %q", p.Example)
		}
		if p.Description != "Tail." {
			t.Errorf("Description = %q, want %q", p.Description, "Tail.")
		}
	})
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
		want := []string{"A=1:1", "B=7:1", "D=3:2", "E=4:3", "F=5:3", "H=pair():4", "I=pair():4", "J=3:5", "K=8:7"}
		if private {
			want = slices.Insert(want, 5, "_G=6:3")
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("private=%v globals mismatch (-want +got):\n%s", private, diff)
		}
	}
}

func TestParseDocstring_ExtraArgSectionsMerge(t *testing.T) {
	for _, header := range []string{"Keyword Args", "Keyword Arguments", "Other Parameters", "Optional Args"} {
		t.Run(header, func(t *testing.T) {
			doc := "S.\n\nArgs:\n  a: first\n\n" + header + ":\n  b: second\n\nTail.\n"
			p := ParseDocstring(doc)
			want := map[string]string{"a": "first", "b": "second"}
			if diff := cmp.Diff(want, p.Args); diff != "" {
				t.Errorf("Args mismatch (-want +got):\n%s", diff)
			}
			if p.ArgsText != "" || p.Description != "Tail." {
				t.Errorf("ArgsText = %q, Description = %q, want empty / %q", p.ArgsText, p.Description, "Tail.")
			}
		})
	}

	// The Args section wins over an extra section wherever it is written,
	// unless it says nothing. Among extra sections the later one wins. Free
	// text is kept, the Args section's first.
	doc := `S.

Keyword Args:
  Passed on.
  a: extra
  b: early
  c: filled

Args:
  Intro.
  a: main
  c:

Optional Args:
  b: late
`
	p := ParseDocstring(doc)
	want := map[string]string{
		"a": "main",
		"b": "late",
		"c": "filled",
	}
	if diff := cmp.Diff(want, p.Args); diff != "" {
		t.Errorf("Args mismatch (-want +got):\n%s", diff)
	}
	if p.ArgsText != "Intro.\n\nPassed on." {
		t.Errorf("ArgsText = %q, want %q", p.ArgsText, "Intro.\n\nPassed on.")
	}
}

func TestExtractFile_UnmatchedUnpackingKeepsTarget(t *testing.T) {
	tests := []struct {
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
func TestParseDocstring_SectionStateResets(t *testing.T) {
	tests := []struct {
		name string
		doc  string
	}{
		{
			name: "indented section after unindented section",
			doc: `S.

Returns:
value

Note:
    n

Tail.
`,
		},
		{
			name: "section after unclosed code fence",
			doc:  "S.\n\nExample:\n    ```\n    x\n\nNote:\n    n\n\nTail.\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := ParseDocstring(tc.doc)
			if p.Note != "n" || p.Description != "Tail." {
				t.Errorf("Note = %q, Description = %q, want %q / %q", p.Note, p.Description, "n", "Tail.")
			}
		})
	}

	p := ParseDocstring(`S.

Returns:
    value

Note:
first

still the note
`)
	if p.Note != "first\n\nstill the note" || p.Description != "" {
		t.Errorf("Note = %q, Description = %q", p.Note, p.Description)
	}
}

// A fence indented by at most three spaces is closed by the outer fence state
// alone, so it must not also open the section's code fence.
func TestParseDocstring_ShallowFenceInSection(t *testing.T) {
	p := ParseDocstring("S.\n\nExample:\n  x\n  ```\n  code\n  ```\n\nTail.\n")
	if p.Description != "Tail." || strings.Contains(p.Example, "Tail") {
		t.Errorf("Example = %q, Description = %q", p.Example, p.Description)
	}
}
