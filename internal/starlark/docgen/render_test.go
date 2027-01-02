package docgen

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"
)

func extract(t *testing.T, src string) *ModuleDoc {
	t.Helper()
	doc, err := ExtractFile("a.bzl", []byte(src), DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func render(t *testing.T, doc *ModuleDoc) string {
	t.Helper()
	var buf bytes.Buffer
	if err := RenderMarkdown(&buf, doc, DefaultMarkdownOptions()); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestDefaultsRenderedFaithfully(t *testing.T) {
	tests := []struct{ src, want string }{
		{"a=-1", "a=-1"},
		{"a=+2", "a=+2"},
		{"a=not x", "a=not x"},
		{"a=(1, 2)", "a=(1, 2)"},
		{"a=(1,)", "a=(1,)"},
		{"a=()", "a=()"},
		{"a=[1, -2, 'x']", `a=[1, -2, "x"]`},
		{"a={'k': [1], 2: None}", `a={"k": [1], 2: None}`},
		{"a=None", "a=None"},
		{"a=True", "a=True"},
		{"a=False", "a=False"},
		{"a=1.5e3", "a=1.5e3"},
		{"a=0x10", "a=0x10"},
		{"a=f(1, k=2, *x, **y)", "a=f(1, k=2, *x, **y)"},
		{"a=m.f(1)", "a=m.f(1)"},
		{"a=1 + 2 * 3", "a=1 + 2 * 3"},
		{"a=(1 + 2) * 3", "a=(1 + 2) * 3"},
		{"a=x.y[0]", "a=x.y[0]"},
		{"a=x[1:2]", "a=x[1:2]"},
		{"a=1 if x else 2", "a=1 if x else 2"},
		{"a=lambda x: x", "a=lambda x: x"},
		{"a=[x for x in y if x]", "a=[x for x in y if x]"},
		{`a="q\"r\ns"`, `a="q\"r\ns"`},
		{"a=\"`\"", "a=\"`\""},
		{`a=b"ab"`, `a=b"ab"`},
	}
	for _, tc := range tests {
		doc := extract(t, "def f("+tc.src+"):\n    pass\n")
		got := Signature(doc.Functions[0])
		if want := "def f(" + tc.want + ")"; got != want {
			t.Errorf("%s: signature = %q, want %q", tc.src, got, want)
		}
	}
}

func TestBareStarParam(t *testing.T) {
	doc := extract(t, "def f(a, *, b=1):\n    pass\n")
	if got, want := Signature(doc.Functions[0]), "def f(a, *, b=1)"; got != want {
		t.Errorf("signature = %q, want %q", got, want)
	}
}

func TestSignatureFenceSurvivesHostileDefault(t *testing.T) {
	doc := extract(t, "def f(c=\"q\\\"r\\n```\\ns\"):\n    pass\n")
	out := render(t, doc)
	if !strings.Contains(out, "````starlark\n") {
		t.Errorf("fence not lengthened:\n%s", out)
	}
	// The default must stay on the signature line.
	if !strings.Contains(out, `def f(c="q\"r\n`+"```"+`\ns")`) {
		t.Errorf("default not escaped on one line:\n%s", out)
	}
}

func TestTruncateValueRuneBoundary(t *testing.T) {
	src := "X = \"" + strings.Repeat("é", 60) + "\"\n"
	doc := extract(t, src)
	v := doc.Globals[0].Value
	if !utf8.ValidString(v) {
		t.Fatalf("invalid UTF-8: %q", v)
	}
	if n := utf8.RuneCountInString(v); n > 50 {
		t.Errorf("value has %d runes, want <= 50", n)
	}
	if !strings.HasSuffix(v, "...") {
		t.Errorf("no ellipsis: %q", v)
	}
	short := extract(t, "Y = [1, 2]\n").Globals[0].Value
	if short != "[1, 2]" {
		t.Errorf("short value = %q", short)
	}
}

func TestGlobalValueFence(t *testing.T) {
	doc := extract(t, "X = \"```\"\n")
	out := render(t, doc)
	if !strings.Contains(out, "````starlark\nX = \"```\"\n````") {
		t.Errorf("global fence:\n%s", out)
	}
}

func TestDocstringDedent(t *testing.T) {
	src := "def f(a):\n    \"\"\"Summary.\n\n    Second paragraph\n    over two lines.\n\n    Args:\n        a: the a\n    \"\"\"\n    pass\n"
	doc := extract(t, src)
	fn := doc.Functions[0]
	if strings.Contains(fn.Docstring, "\n    Second") || strings.HasPrefix(fn.Docstring, " ") {
		t.Errorf("docstring not dedented: %q", fn.Docstring)
	}
	if want := "Second paragraph\nover two lines."; fn.Parsed.Description != want {
		t.Errorf("Description = %q, want %q", fn.Parsed.Description, want)
	}
	out := render(t, doc)
	if strings.Contains(out, "\n    Second") {
		t.Errorf("second paragraph rendered indented (code block):\n%s", out)
	}
}

func TestDedentPEP257(t *testing.T) {
	tests := []struct{ in, want string }{
		{"", ""},
		{"  x  ", "x"},
		{"a\n    b\n      c\n    d", "a\nb\n  c\nd"},
		{"\n    a\n    b\n", "a\nb"},
		{"a\n\n    b\n   \n    c", "a\n\nb\n\nc"},
		{"a\r\n    b", "a\nb"},
		{"a\n\tb\n\t\tc", "a\nb\n        c"},
	}
	for _, tc := range tests {
		if got := dedentDocstring(tc.in); got != tc.want {
			t.Errorf("dedentDocstring(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestStarArgsDocumentedWithoutStars(t *testing.T) {
	src := "def f(a, *args, **kwargs):\n    \"\"\"S.\n\n    Args:\n        a: first\n        args: extra positional\n        kwargs: extra keywords\n    \"\"\"\n"
	out := render(t, extract(t, src))
	if strings.Contains(out, "No description") {
		t.Errorf("starred params lost their description:\n%s", out)
	}
	if !strings.Contains(out, "| `*args` | extra positional |") || !strings.Contains(out, "| `**kwargs` | extra keywords |") {
		t.Errorf("missing rows:\n%s", out)
	}
	// And documented with the stars, and not duplicated as "extra" rows.
	src2 := strings.NewReplacer("args: extra", "*args: extra", "kwargs: extra", "**kwargs: extra").Replace(src)
	out2 := render(t, extract(t, src2))
	if strings.Contains(out2, "No description") || strings.Count(out2, "extra positional") != 1 {
		t.Errorf("starred docs:\n%s", out2)
	}
}

func TestTableCellEscaping(t *testing.T) {
	src := "def f(a, b=1 | 2):\n    \"\"\"S.\n\n    Args:\n        a: either x | y,\n            or `p|q` and List<T> or <name> & `unbalanced\n        b: ok\n    \"\"\"\n"
	out := render(t, extract(t, src))
	var rows []string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "| `") {
			rows = append(rows, l)
		}
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d:\n%s", len(rows), out)
	}
	for _, r := range rows {
		cells := strings.Count(strings.ReplaceAll(r, `\|`, ""), "|")
		if cells != 3 {
			t.Errorf("row has %d unescaped pipes, want 3: %s", cells, r)
		}
	}
	for _, want := range []string{`x \| y`, "`p\\|q`", "List&lt;T>", "&lt;name>", " & ", "&#96;unbalanced"} {
		if !strings.Contains(rows[0], want) {
			t.Errorf("row missing %q: %s", want, rows[0])
		}
	}
	if strings.Contains(rows[0], "<name>") || strings.Contains(rows[0], "List<T>") {
		t.Errorf("raw HTML left in row: %s", rows[0])
	}
	if !strings.Contains(rows[1], `(default: `+"`1 \\| 2`"+`)`) {
		t.Errorf("default cell: %s", rows[1])
	}
}

func TestProseEscapesHTMLButKeepsCode(t *testing.T) {
	src := "def f():\n    \"\"\"Takes <name> and `List<T>`.\n\n    Returns:\n        A <b>value</b>.\n    \"\"\"\n"
	out := render(t, extract(t, src))
	if !strings.Contains(out, "Takes &lt;name> and <code>List&lt;T&gt;</code>.") {
		t.Errorf("summary:\n%s", out)
	}
	if !strings.Contains(out, "A &lt;b>value&lt;/b>.") {
		t.Errorf("returns:\n%s", out)
	}
}

func TestExampleFence(t *testing.T) {
	src := "def f():\n    \"\"\"S.\n\n    Example:\n        x = \"```\"\n    \"\"\"\n"
	out := render(t, extract(t, src))
	if !strings.Contains(out, "````starlark\nx = \"```\"\n````") {
		t.Errorf("example fence:\n%s", out)
	}
}

func TestRenderDeterministic(t *testing.T) {
	src := "\"\"\"Mod.\"\"\"\nZ = 1\nA = 2\ndef zed(): pass\ndef alpha(): pass\ndef mid(): pass\n"
	doc := extract(t, src)
	first := render(t, doc)
	var firstJSON []byte
	for i := 0; i < 30; i++ {
		d := extract(t, src)
		if got := render(t, d); got != first {
			t.Fatalf("run %d differs", i)
		}
		b, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			firstJSON = b
		} else if !bytes.Equal(b, firstJSON) {
			t.Fatalf("run %d JSON differs", i)
		}
	}
	if strings.Index(first, "### `alpha`") > strings.Index(first, "### `zed`") {
		t.Errorf("functions not sorted:\n%s", first)
	}
	if strings.Index(first, "### `Z`") > strings.Index(first, "### `A`") {
		t.Errorf("globals not in source order:\n%s", first)
	}
}

func TestIndentedContinuationLinesAreEscaped(t *testing.T) {
	const evil = "<script>alert(2)</script> continued"
	for _, section := range []string{"Returns", "Note", "Deprecated", "Warning", "Todo", "See Also"} {
		src := "def f():\n    \"\"\"S.\n\n    " + section + ":\n        Value\n            " + evil + "\n    \"\"\"\n"
		out := render(t, extract(t, src))
		if strings.Contains(out, "<script>") {
			t.Errorf("%s: live HTML:\n%s", section, out)
		}
	}
	// Description paragraph, list item continuation, and Args continuation.
	srcs := []string{
		"def f():\n    \"\"\"S.\n\n    Text\n        " + evil + "\n    \"\"\"\n",
		"def f():\n    \"\"\"S.\n\n    - item\n        " + evil + "\n    \"\"\"\n",
		"def f():\n    \"\"\"S.\n\n    - item\n\n        " + evil + "\n    \"\"\"\n",
		"def f(a):\n    \"\"\"S.\n\n    Args:\n        a: first\n            " + evil + "\n    \"\"\"\n",
		"def f():\n    \"\"\"S.\n\n    Text\n\t" + evil + "\n    \"\"\"\n",
	}
	for _, src := range srcs {
		if out := render(t, extract(t, src)); strings.Contains(out, "<script>") {
			t.Errorf("live HTML for %q:\n%s", src, out)
		}
	}
}

func TestBlocksStay(t *testing.T) {
	for in, want := range map[string]string{
		"Intro\n\n    code &\n\nMore":             "Intro\n\n    code &\n\nMore",
		"Intro\n\n    <raw> code\n\nMore":         "Intro\n\n```\n<raw> code\n```\n\nMore",
		"\t<raw>\n\n     ```\n    x\n  \n\nMore":  "````\n<raw>\n\n ```\nx\n````\n  \n\nMore",
		"```\nx\n```\n    <raw> code":             "```\nx\n```\n```\n<raw> code\n```",
		"a ```\n``` b ````\n\n```\n<b>\n```":      "a ```\n&#96;&#96;&#96; b &#96;&#96;&#96;&#96;\n\n```\n<b>\n```",
		"[a `<]` b]: x":                           "[a <code>&lt;]</code> b]: x",       // no link definition
		"`a<|b` | c\n---|---":                     "<code>a&lt;|b</code> | c\n---|---", // no table
		"- a ```\n      ``` b ````":               "- a ```\n      &#96;&#96;&#96; b &#96;&#96;&#96;&#96;",
		"- a ``` <b>\n  ```\n  <c>\n  ```":        "- a &#96;&#96;&#96; &lt;b>\n  &#96;&#96;&#96;\n  &lt;c>\n  &#96;&#96;&#96;",
		"`[x](y) <`":                              "<code>[x]&#40;y) &lt;</code>", // no link
		"~~~\r~~~\r<kbd>":                         "~~~\n~~~\n&lt;kbd>",
		"x[^1]\n\n[^1]: a\n\n    b &lt;\nno code": "x[^1]\n\n[^1]: a\n\n```\nb &lt;\n```\nno code",
	} {
		if got := escapeBlock(in); got != want {
			t.Errorf("escapeBlock(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFencedCode(t *testing.T) {
	for in, want := range map[string]string{
		"```py\n<raw>\n```\n<b>":        "```py\n<raw>\n```\n&lt;b>",
		"````\n```\n<raw>\n````\n<b>":   "````\n```\n<raw>\n````\n&lt;b>",
		"```\nx\n```~\n<raw>\n```\n<b>": "````\nx\n```~\n<raw>\n````\n&lt;b>",
		" ~~~py\n ~~~~~`\n<raw>":        " ~~~~~~~py\n ~~~~~`\n<raw>\n~~~~~~~",
	} {
		if got := escapeBlock(in); got != want {
			t.Errorf("escapeBlock(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAutolinksAndURLsKept(t *testing.T) {
	tests := []struct{ in, want string }{
		{"see <https://example.com>.", "see https://example.com."},
		{"mail <a.b@example.com>", "mail a.b@example.com"},
		{"https://e.com/?a=1&b=2 ok", "https://e.com/?a=1&b=2 ok"},
		{"a & b", "a & b"},
		{"&lt; and &#60; and &amp;", "&amp;lt; and &amp;#60; and &amp;amp;"},
		{"<name> and <b>", "&lt;name> and &lt;b>"},
	}
	for _, tc := range tests {
		if got := escapeInline(tc.in, false, htmlCode); got != tc.want {
			t.Errorf("escapeInline(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSectionBodiesDedented(t *testing.T) {
	src := "def f():\n    \"\"\"S.\n\n    Example:\n        foo(\n            x = 1,\n        )\n        bar()\n    \"\"\"\n"
	doc := extract(t, src)
	if want := "foo(\n    x = 1,\n)\nbar()"; doc.Functions[0].Parsed.Example != want {
		t.Errorf("Example = %q, want %q", doc.Functions[0].Parsed.Example, want)
	}
	out := render(t, doc)
	if !strings.Contains(out, "```starlark\nfoo(\n    x = 1,\n)\nbar()\n```") {
		t.Errorf("example block:\n%s", out)
	}
}

func TestBackslashBeforePipeInCell(t *testing.T) {
	if got, want := escapeInline(`a\|b`, true, htmlCode), `a\\\|b`; got != want {
		t.Errorf("text: %q, want %q", got, want)
	}
	if got, want := escapeInline("`a\\|b`", true, htmlCode), "`a\\\\|b`"; got != want {
		t.Errorf("code span: %q, want %q", got, want)
	}
	if got, want := escapeInline(`a|b`, true, htmlCode), `a\|b`; got != want {
		t.Errorf("plain: %q, want %q", got, want)
	}
}

func TestDuplicateFunctionAnchors(t *testing.T) {
	out := render(t, extract(t, "def f(): pass\ndef f(): pass\ndef g(): pass\n"))
	for _, want := range []string{"- [`f`](#f)\n", "- [`f`](#f-1)\n", "- [`g`](#g)\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
}

func TestAutolinkAllowList(t *testing.T) {
	kept := []string{"<https://example.com>", "<HTTP://example.com/a?b=1&c=2>", "<mailto:a@b.co>", "<MailTo:a@b.co>", "<a.b@example.com>"}
	for _, in := range kept {
		if got := escapeInline(in, false, htmlCode); got != strings.Trim(in, "<>") {
			t.Errorf("escapeInline(%q) = %q, want the address", in, got)
		}
	}
	escaped := map[string]string{
		"<javascript:alert(1)>":      "&lt;javascript:alert(1)>",
		"<JAVASCRIPT:alert(1)>":      "&lt;JAVASCRIPT:alert(1)>",
		"<JavaScript:alert(1)>":      "&lt;JavaScript:alert(1)>",
		"<data:text/html,x>":         "&lt;data:text/html,x>",
		"<vbscript:x>":               "&lt;vbscript:x>",
		"<ftp://example.com>":        "&lt;ftp://example.com>",
		"<xhttps://example.com>":     "&lt;xhttps://example.com>",
		"<javascript:x@example.com>": "&lt;javascript:x@example.com>",
	}
	for in, want := range escaped {
		if got := escapeInline(in, false, htmlCode); got != want {
			t.Errorf("escapeInline(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFunctionNamedLikeFixedHeading(t *testing.T) {
	out := render(t, extract(t, "X = 1\ndef contents(): pass\ndef functions(): pass\ndef variables(): pass\n"))
	for _, want := range []string{"- [`contents`](#contents-1)\n", "- [`functions`](#functions-2)\n", "- [`variables`](#variables-1)\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	// Without globals there is no Variables heading before the functions.
	out = render(t, extract(t, "def variables(): pass\n"))
	if !strings.Contains(out, "- [`variables`](#variables)\n") {
		t.Errorf("no-globals anchor:\n%s", out)
	}
}

func TestBackslashEscapedMarkupStaysInert(t *testing.T) {
	tests := []struct{ in, want string }{
		{`a \<b> c`, `a &lt;b> c`},
		{`R\&D`, `R&amp;D`},
		{`\<script>alert(1)</script>`, `&lt;script>alert(1)&lt;/script>`},
		{`\\<script>`, `\\&lt;script>`},
		{`\\\<b>`, `\\&lt;b>`},
	}
	for _, tc := range tests {
		if got := escapeInline(tc.in, false, htmlCode); got != tc.want {
			t.Errorf("escapeInline(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestBacktickEndsBareURL(t *testing.T) {
	got := escapeInline("see https://e.com/a`b and more", false, htmlCode)
	if want := "see https://e.com/a&#96;b and more"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Renderers see code spans in different places, so none has a "<" as it is.
func TestCodeSpanWithHTML(t *testing.T) {
	for in, want := range map[string][2]string{ // on the page and in an editor
		"`List<T>`":            {"<code>List&lt;T&gt;</code>", "&#96;List&lt;T&gt;&#96;"},
		"[a](b) ` *a* <\nb> `": {"<code>&#42;a&#42; &lt; b&gt;</code>", "&#96; &#42;a&#42; &lt; b&gt; &#96;"},
		"``&lt; ` ``":          {"<code>&amp;lt; &#96; </code>", "&#96;&#96;&amp;lt; &#96; &#96;&#96;"},
		"`a & b`, `[x](y)`":    {"`a & b`, `[x](y)`", "`a & b`, `[x](y)`"},
		`http://x.io/\<kbd>`:   {"http://x.io/&lt;kbd>", "http://x.io/&lt;kbd>"},
	} {
		if page, hover := escapeInline(in, true, htmlCode), EscapeInlineMarkdown(in); !strings.HasSuffix(page, want[0]) || !strings.HasSuffix(hover, want[1]) {
			t.Errorf("%q\n got %q, %q\nwant %q", in, page, hover, want)
		}
	}
	out := render(t, extract(t, "def f(a = \"<b>\", c = 1):\n    \"\"\"S.\n\n    Args:\n        a: b\n        c: d\n    \"\"\"\n"))
	if want := "(default: <code>&quot;&lt;b&gt;&quot;</code>)"; !strings.Contains(out, want) || !strings.Contains(out, "(default: `1`)") {
		t.Errorf("no %q:\n%s", want, out)
	}
}

func TestScriptLinksAreText(t *testing.T) {
	for _, in := range []string{
		"[a](javascript:alert(1))", "[a]( JavaScript:alert(1))", "![a](data:text/html,x)", "[a](vbscript:x)",
		"[a](\u00a0javascript:x)", "[a](\ufeff\u2028 data:x)", "[a](\x01\u200bjavascript:x)",
		`[a](javascript\:alert(1))`, "[a](\n> javascript:alert(1))", "[a]: javascript:alert(1)", "- [a]:\n  javascript:alert('<')",
	} {
		want := strings.NewReplacer("](", "]&#40;", "]:", "]&#58;", "'<'", "'&lt;'").Replace(in)
		if got := escapeBlock(in); got != want {
			t.Errorf("escapeBlock(%q) = %q, want %q", in, got, want)
		}
	}
	for _, in := range []string{
		"[a](http://x.io)", "[a](mailto:a@b.co)", "[a](#top)", "[a](b.md)", "[a]: https://x.io", "- [a]:", "dict[str, int]", "x[a]: data",
	} {
		if got := escapeBlock(in); got != in {
			t.Errorf("escapeBlock(%q) = %q, want it unchanged", in, got)
		}
	}
}

// The examples of #537 on the page, in a table cell and in prose.
func TestURLsAndLinksOnThePage(t *testing.T) {
	const text = "see http://x.io/`<kbd>x</kbd>` or [click](javascript:alert(1)) or [this](https://x.io)"
	out := render(t, extract(t, "def f(a):\n    \"\"\""+text+"\n\n    Args:\n        a: "+text+"\n    \"\"\"\n"))
	const want = "see http://x.io/<code>&lt;kbd&gt;x&lt;/kbd&gt;</code> or [click]&#40;javascript:alert(1)) or [this](https://x.io)"
	if got := strings.Count(out, want); got != strings.Count(out, "see ") || got < 2 {
		t.Errorf("%d times %q:\n%s", got, want, out)
	}
}

func TestToAnchor_KeepsUnderscores(t *testing.T) {
	if got := toAnchor("My_Func"); got != "my_func" {
		t.Errorf("toAnchor(%q) = %q, want %q", "My_Func", got, "my_func")
	}
}

func TestToAnchor_NormalizesLineBreaks(t *testing.T) {
	if got := toAnchor("foo\nbar"); got != "foo-bar" {
		t.Errorf("toAnchor = %q, want %q", got, "foo-bar")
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
	doc := extract(t, src)

	var first string
	for i := range 20 {
		got := render(t, doc)
		if i == 0 {
			first = got
			if strings.Index(first, "`a`") > strings.Index(first, "`b`") {
				t.Errorf("args not sorted:\n%s", first)
			}
			continue
		}
		if diff := cmp.Diff(first, got); diff != "" {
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

func TestRenderMarkdown_GlobalTarget(t *testing.T) {
	src := `x, _x = f()
y = 1
`
	doc := extract(t, src)
	out := render(t, doc)
	for _, want := range []string{"### `x`", "\n(x, _x) = f()\n", "\ny = 1\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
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

func TestCellBlock_NormalizesCRAndWhitespaceInfo(t *testing.T) {
	// CRLF fenced block must close cleanly and never emit raw \r inside a table cell.
	got := cellBlock("```\r\ncode\r\n```\r\nafter")
	if strings.ContainsAny(got, "\r\n") {
		t.Errorf("cellBlock(CRLF fence) emitted line break: %q", got)
	}
	if want := "<pre><code>code</code></pre>after"; got != want {
		t.Errorf("cellBlock(CRLF fence) = %q, want %q", got, want)
	}

	// Bare CR inside a fence info string or code body must not leak into the cell.
	for _, in := range []string{"```py\r<img src=x>\r```", "~~~py\r<img src=x>\r~~~"} {
		gotBare := cellBlock(in)
		if strings.ContainsAny(gotBare, "\r\n") {
			t.Errorf("cellBlock(%q) emitted line break: %q", in, gotBare)
		}
		if strings.Contains(gotBare, "<img") {
			t.Errorf("cellBlock(%q) leaked raw HTML: %q", in, gotBare)
		}
	}

	// Tab in fence info string must terminate the language identifier.
	if gotTab := preOpen("python\textra"); gotTab != `<pre><code class="language-python">` {
		t.Errorf("preOpen(tab) = %q, want language-python", gotTab)
	}
}

func TestDocgenBoundaries(t *testing.T) {
	// truncateValue exact maxValueRunes boundary (50 runes not truncated, 51 truncated).
	s48 := "\"" + strings.Repeat("a", 48) + "\"" // 50 runes including quotes
	doc50 := extract(t, "X = "+s48+"\n")
	if doc50.Globals[0].Value != s48 {
		t.Errorf("50-rune value truncated: %q", doc50.Globals[0].Value)
	}
	s49 := "\"" + strings.Repeat("a", 49) + "\"" // 51 runes including quotes
	doc51 := extract(t, "X = "+s49+"\n")
	if !strings.HasSuffix(doc51.Globals[0].Value, "...") || utf8.RuneCountInString(doc51.Globals[0].Value) != maxValueRunes {
		t.Errorf("51-rune value = %q, want 50 runes ending in ...", doc51.Globals[0].Value)
	}

	// Lambda with default parameter rendered cleanly.
	lam := extract(t, "def f(fn = lambda x=1, y=2: x + y):\n    pass\n")
	if got := Signature(lam.Functions[0]); got != "def f(fn=lambda x=1, y=2: x + y)" {
		t.Errorf("lambda default signature = %q", got)
	}

	// expandLeadingTabs with spaces before a tab.
	if got := expandLeadingTabs("  \tx"); got != "        x" {
		t.Errorf("expandLeadingTabs(\"  \\tx\") = %q, want 8 spaces + x", got)
	}

	// fenceOpen and fenceClose 3-space vs 4-space CommonMark indentation limit.
	if fenceOpen("   ```") != "```" || fenceOpen("    ```") != "" {
		t.Error("fenceOpen 3-space vs 4-space boundary failed")
	}
	if !fenceClose("   ```", "```") || fenceClose("    ```", "```") {
		t.Error("fenceClose 3-space vs 4-space boundary failed")
	}

	// escapeInline backslash and CRLF handling in cell mode.
	if got := escapeInline(`a\<b\`+"`"+`c\&d\\e\`, true, htmlCode); got != `a&lt;b&#96;c&amp;d\\e\` {
		t.Errorf("escapeInline backslashes = %q", got)
	}
	if got := escapeInline("a\r\nb", true, htmlCode); got != "a b" {
		t.Errorf("escapeInline(CRLF, cell) = %q, want %q", got, "a b")
	}
}
