package docgen

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// #416: text in Args:/Raises: that is not a "name:" entry was dropped.
const freeTextSrc = `def f(a):
    """Sum.

    Args:
      See the guide for details.
      a: first

    Raises:
      Only when the input is <bad>.
      ValueError: on bad input
    """
    pass
`

func TestParseDocstringKeepsFreeText(t *testing.T) {
	p := ParseDocstring("Sum.\n\nArgs:\n  See the guide for details.\n  a: first\n  b: second\n\nRaises:\n  Only on bad input.\n  ValueError: bad\n")
	if p.ArgsText != "See the guide for details." {
		t.Errorf("ArgsText = %q", p.ArgsText)
	}
	if p.RaisesText != "Only on bad input." {
		t.Errorf("RaisesText = %q", p.RaisesText)
	}
	if p.Args["a"] != "first" || p.Args["b"] != "second" || len(p.Args) != 2 {
		t.Errorf("Args = %v", p.Args)
	}
	if len(p.Raises) != 1 || p.Raises["ValueError"] != "bad" {
		t.Errorf("Raises = %v", p.Raises)
	}
}

func TestParseDocstringFreeTextOnly(t *testing.T) {
	p := ParseDocstring("Sum.\n\nArgs:\n  Nothing special here.\n")
	if p.ArgsText != "Nothing special here." || len(p.Args) != 0 {
		t.Errorf("ArgsText = %q, Args = %v", p.ArgsText, p.Args)
	}
	if !p.HasDocumentation() {
		t.Error("HasDocumentation false")
	}
	if got := ParseDocstring("Sum.\n\nArgs:\n  a: x\n").ArgsText; got != "" {
		t.Errorf("ArgsText = %q, want empty", got)
	}
}

func TestMarkdownShowsArgsAndRaisesFreeText(t *testing.T) {
	doc, err := ExtractFile("d.bzl", []byte(freeTextSrc), Options{})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := RenderMarkdown(&buf, doc, DefaultMarkdownOptions()); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"See the guide for details.", "Only when the input is &lt;bad>.", "| `a` | first |", "ValueError"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestJSONEmptyListsAreNotNull(t *testing.T) {
	doc, err := ExtractFile("e.bzl", []byte("def f():\n    pass\n"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(doc)
	if !strings.Contains(string(b), `"Globals":[]`) || !strings.Contains(string(b), `"Params":[]`) {
		t.Errorf("null list in %s", b)
	}
	doc, err = ExtractFile("e.bzl", []byte(`"""Only a docstring."""`), Options{})
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(doc)
	if !strings.Contains(string(b), `"Functions":[]`) || !strings.Contains(string(b), `"Globals":[]`) {
		t.Errorf("null list in %s", b)
	}
}

func TestFreeTextKeepsParagraphs(t *testing.T) {
	p := ParseDocstring("Sum.\n\nArgs:\n  First paragraph.\n\n  Second paragraph.\n  a: x\n\nRaises:\n  One.\n\n  Two.\n")
	if p.ArgsText != "First paragraph.\n\nSecond paragraph." {
		t.Errorf("ArgsText = %q", p.ArgsText)
	}
	if p.RaisesText != "One.\n\nTwo." {
		t.Errorf("RaisesText = %q", p.RaisesText)
	}
}

func TestUnclosedFenceInFreeTextDoesNotSwallowTable(t *testing.T) {
	for _, open := range []string{"```", "````", "~~~"} {
		src := "def f(a):\n    \"\"\"Sum.\n\n    Description.\n    " + open + "python\n\n    Args:\n      " + open + "\n      text\n      a: first\n\n    Raises:\n      " + open + "\n      oops\n    \"\"\"\n    pass\n"
		doc, err := ExtractFile("d.bzl", []byte(src), Options{})
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := RenderMarkdown(&buf, doc, DefaultMarkdownOptions()); err != nil {
			t.Fatal(err)
		}
		out := buf.String()
		if i := strings.Index(out, "| Name |"); i < 0 || unclosed(out[:i]) {
			t.Errorf("%s: fence open before table:\n%s", open, out)
		}
		if unclosed(out) {
			t.Errorf("%s: fence open at end:\n%s", open, out)
		}
	}
}

// unclosed reports whether s ends inside a fenced block.
func unclosed(s string) bool {
	fence := ""
	for _, line := range strings.Split(s, "\n") {
		if fence != "" {
			if fenceClose(line, fence) {
				fence = ""
			}
		} else {
			fence = fenceOpen(line)
		}
	}
	return fence != ""
}
