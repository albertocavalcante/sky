package docgen

import (
	"strings"
	"testing"
)

// layout has argument docs whose line breaks carry meaning.
const layout = `def a(mode, b, c, d):
    """Doc.

    Args:
      mode: One of:

        - ` + "`a`" + `: first
          continued
        - ` + "`b`" + `: second
            - nested

        Example:

        ` + "```" + `
        a(
            mode = "a|<b>",
        )

        key: value
        ` + "```" + `
      b: the b.
          deeper:
              deepest
          back
      c: starts
        below.

        Second paragraph.
      d: soft
        wrapped line.
    """
`

// The text of an argument is what Bazel's extractor gives for the same file.
func TestArgumentTextKeepsItsLines(t *testing.T) {
	doc, err := ExtractFile("a.bzl", []byte(layout), Options{})
	if err != nil {
		t.Fatal(err)
	}
	args := doc.Functions[0].Parsed.Args
	want := map[string]string{
		"mode": "One of:\n\n- `a`: first\n  continued\n- `b`: second\n    - nested\n\nExample:\n\n```\na(\n    mode = \"a|<b>\",\n)\n\nkey: value\n```",
		"b":    "the b.\ndeeper:\n    deepest\nback",
		"c":    "starts\nbelow.\n\nSecond paragraph.",
		"d":    "soft\nwrapped line.",
	}
	if len(args) != len(want) {
		t.Errorf("%d entries: %q", len(args), args)
	}
	for name, text := range want {
		if args[name] != text {
			t.Errorf("%s:\ngot  %q\nwant %q", name, args[name], text)
		}
	}
}

func TestArgumentLayoutInMarkdownTable(t *testing.T) {
	doc, err := ExtractFile("a.bzl", []byte(layout), Options{})
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	renderParsedDocstring(&out, doc.Functions[0])
	for _, row := range []string{
		"| `mode` | One of:<br><br>- `a`: first continued<br>- `b`: second<br>&#32;&#32;&#32;&#32;- nested<br><br>Example:" +
			"<pre><code>a(&#10;    mode = &quot;a&#124;&lt;b&gt;&quot;,&#10;)&#10;&#10;key: value</code></pre> |\n",
		"| `b` | the b. deeper:<br>&#32;&#32;&#32;&#32;deepest<br>back |\n",
		"| `c` | starts below.<br><br>Second paragraph. |\n",
		"| `d` | soft wrapped line. |\n",
	} {
		row = strings.ReplaceAll(row, "&#32;", "&nbsp;")
		if !strings.Contains(out.String(), row) {
			t.Errorf("no row %q in:\n%s", row, out.String())
		}
	}
}

func TestRaisesKeepsItsLines(t *testing.T) {
	const src = "def f():\n    \"\"\"Doc.\n\n    Raises:\n      E: when:\n\n        - one | two\n        - <three>\n    \"\"\"\n"
	doc, err := ExtractFile("a.bzl", []byte(src), Options{})
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	renderParsedDocstring(&out, doc.Functions[0])
	const want = "- `E`: when:\n\n  - one | two\n  - &lt;three>\n"
	if !strings.Contains(out.String(), want) {
		t.Errorf("no %q in:\n%s", want, out.String())
	}
}

// A fence that never closes must not take the entries after it, nor the text
// after the table.
func TestUnclosedFenceInArgument(t *testing.T) {
	p := ParseDocstring("Doc.\n\nArgs:\n  a: see\n    ```\n    x\n  b: next\n")
	if p.Args["b"] != "next" || p.Args["a"] != "see\n```\nx" {
		t.Errorf("%q", p.Args)
	}
	if got := cellBlock(p.Args["a"]); got != "see<pre><code>x</code></pre>" {
		t.Errorf("%q", got)
	}
}

// The fence of the next argument must not close the one that was left open.
func TestUnclosedFenceLosesNoArgument(t *testing.T) {
	for _, docstring := range []string{
		"Args:\n  a: see\n    ```\n    x\n  b: ```\n    y\n    ```\n  c: last\n",
		"Args:\n  a: see\n    ```\n    x\n  b: see\n    ```\n    y\n    ```\n  c: last\n",
		"Args:\n  a: ```\n  b: ```\n  c: last\n",
		"Args:\n  a: ~~~\n  b:\n  ~~~\n  c: last\n",
	} {
		p := ParseDocstring("Doc.\n\n" + docstring)
		if len(p.Args) != 3 || p.Args["c"] != "last" {
			t.Errorf("%q: %q", docstring, p.Args)
		}
	}
}

// Markdown ignores one space in front of a line, and so does the table.
func TestStraySpaceInArgument(t *testing.T) {
	if got := cellBlock("a.\n\n b\n c."); got != "a.<br><br>b c." {
		t.Errorf("%q", got)
	}
}
