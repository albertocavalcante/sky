package docgen

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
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
		got := buildSignature(doc.Functions[0])
		if want := "def f(" + tc.want + ")"; got != want {
			t.Errorf("%s: signature = %q, want %q", tc.src, got, want)
		}
	}
}

func TestBareStarParam(t *testing.T) {
	doc := extract(t, "def f(a, *, b=1):\n    pass\n")
	if got, want := buildSignature(doc.Functions[0]), "def f(a, *, b=1)"; got != want {
		t.Errorf("signature = %q, want %q", got, want)
	}
}

func TestSignatureFenceSurvivesHostileDefault(t *testing.T) {
	doc := extract(t, "def f(c=\"q\\\"r\\n```\\ns\"):\n    pass\n")
	out := render(t, doc)
	if !strings.Contains(out, "````python\n") {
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
	if !strings.Contains(out, "````python\nX = \"```\"\n````") {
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
	for _, want := range []string{`x \| y`, "`p\\|q`", "List&lt;T>", "&lt;name>", " & ", "\\`unbalanced"} {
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
	if !strings.Contains(out, "Takes &lt;name> and `List<T>`.") {
		t.Errorf("summary:\n%s", out)
	}
	if !strings.Contains(out, "A &lt;b>value&lt;/b>.") {
		t.Errorf("returns:\n%s", out)
	}
}

func TestExampleFence(t *testing.T) {
	src := "def f():\n    \"\"\"S.\n\n    Example:\n        x = \"```\"\n    \"\"\"\n"
	out := render(t, extract(t, src))
	if !strings.Contains(out, "````python\nx = \"```\"\n````") {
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

func TestIndentedCodeBlockAfterBlankKept(t *testing.T) {
	const in = "Intro\n\n    <raw> code\n\nMore"
	if got := escapeBlock(in); got != in {
		t.Errorf("code block escaped: %q", got)
	}
}

func TestAutolinksAndURLsKept(t *testing.T) {
	tests := []struct{ in, want string }{
		{"see <https://example.com>.", "see <https://example.com>."},
		{"mail <a.b@example.com>", "mail <a.b@example.com>"},
		{"https://e.com/?a=1&b=2 ok", "https://e.com/?a=1&b=2 ok"},
		{"a & b", "a & b"},
		{"&lt; and &#60; and &amp;", "&amp;lt; and &amp;#60; and &amp;amp;"},
		{"<name> and <b>", "&lt;name> and &lt;b>"},
	}
	for _, tc := range tests {
		if got := escapeInline(tc.in, false); got != tc.want {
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
	if !strings.Contains(out, "```python\nfoo(\n    x = 1,\n)\nbar()\n```") {
		t.Errorf("example block:\n%s", out)
	}
}

func TestBackslashBeforePipeInCell(t *testing.T) {
	if got, want := escapeInline(`a\|b`, true), `a\\\|b`; got != want {
		t.Errorf("text: %q, want %q", got, want)
	}
	if got, want := escapeInline("`a\\|b`", true), "`a\\\\|b`"; got != want {
		t.Errorf("code span: %q, want %q", got, want)
	}
	if got, want := escapeInline(`a|b`, true), `a\|b`; got != want {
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
		if got := escapeInline(in, false); got != in {
			t.Errorf("escapeInline(%q) = %q, want unchanged", in, got)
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
		if got := escapeInline(in, false); got != want {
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
		{`a \<b> c`, `a \<b> c`},
		{`R\&D`, `R\&D`},
		{`\<script>alert(1)</script>`, `\<script>alert(1)&lt;/script>`},
		{`\\<script>`, `\\&lt;script>`},
		{`\\\<b>`, `\\\<b>`},
	}
	for _, tc := range tests {
		if got := escapeInline(tc.in, false); got != tc.want {
			t.Errorf("escapeInline(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestBacktickEndsBareURL(t *testing.T) {
	got := escapeInline("see https://e.com/a`b and more", false)
	if want := "see https://e.com/a\\`b and more"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := escapeInline("https://e.com/`x`", false); got != "https://e.com/`x`" {
		t.Errorf("balanced span after URL: %q", got)
	}
}

func TestIndentedCodeAfterFenceKept(t *testing.T) {
	in := "```\nx\n```\n    <raw> code"
	if got := escapeBlock(in); got != in {
		t.Errorf("got %q", got)
	}
}
