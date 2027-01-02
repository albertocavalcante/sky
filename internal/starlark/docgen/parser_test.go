package docgen

import (
	"bytes"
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
		p := ParseDocstring(`S.

Deprecated: use g
instead.
`)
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

func TestParseDocstring_ExtraArgSectionsMerge(t *testing.T) {
	headers := []string{"Keyword Args", "Keyword Arguments", "Other Parameters", "Optional Args"}
	for _, header := range headers {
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
