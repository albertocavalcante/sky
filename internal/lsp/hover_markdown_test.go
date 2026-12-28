package lsp

import (
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/docgen"
)

func TestFunctionHoverMarkdownRegression(t *testing.T) {
	fn := docgen.FunctionDoc{Name: "f", Params: []docgen.ParamDoc{{Name: "z", Default: strings.Repeat("a", 200), HasDefault: true}, {Name: "a", Default: "```", HasDefault: true}}, Parsed: &docgen.ParsedDocstring{Summary: "<name> List<T> <script> `code`", Args: map[string]string{"a": "A", "z": "Z", "extra": "E"}, Example: "print(\"```\")"}}
	first := formatFunctionHover(fn)
	if len(fn.Params[0].Default) != 200 {
		t.Error("formatFunctionHover changed its argument")
	}
	for i := 0; i < 50; i++ {
		if got := formatFunctionHover(fn); got != first {
			t.Fatal("nondeterministic output")
		}
	}
	for _, want := range []string{"&lt;name>", "List&lt;T>", "&lt;script>", "`code`", "````starlark", "- `z`", "- `a`", "- `extra`"} {
		if !strings.Contains(first, want) {
			t.Errorf("missing %q in %s", want, first)
		}
	}
	if strings.Index(first, "- `z`") > strings.Index(first, "- `a`") {
		t.Error("args not in signature order")
	}
	if strings.Contains(first, strings.Repeat("a", 200)) {
		t.Error("default not truncated")
	}
}

// Follow-up to #381: yields text has its own field and must stay visible on hover.
func TestFunctionHoverShowsReturnsAndYields(t *testing.T) {
	got := formatFunctionHover(docgen.FunctionDoc{Name: "f", Parsed: docgen.ParseDocstring("Sum.\n\nReturns:\n    total\n\nYields:\n    <item>\n")})
	for _, want := range []string{"**Returns:** total\n", "**Yields:** &lt;item>\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
}

func TestFunctionHoverInlineDescriptionsFlattenBlocks(t *testing.T) {
	fn := docgen.FunctionDoc{Name: "f", Params: []docgen.ParamDoc{{Name: "arg"}}, Parsed: &docgen.ParsedDocstring{Summary: "Docs", Args: map[string]string{"arg": "    <script>alert(1)</script>\ntext"}, Returns: "```\n<script>alert(1)</script>\n```\n<other>"}}
	got := formatFunctionHover(fn)
	if !strings.Contains(got, "- `arg`:     &lt;script>alert(1)&lt;/script> text") {
		t.Errorf("unsafe argument: %s", got)
	}
	if !strings.Contains(got, "**Returns:** &#96;&#96;&#96; &lt;script&gt;alert&#40;1)&lt;/script&gt; &#96;&#96;&#96; &lt;other>") {
		t.Errorf("unsafe return: %s", got)
	}
}

// #416: free text in Args: stays visible on hover.
func TestFunctionHoverShowsArgsFreeText(t *testing.T) {
	got := formatFunctionHover(docgen.FunctionDoc{Name: "f", Parsed: docgen.ParseDocstring("Sum.\n\nArgs:\n  See the <guide>.\n  a: first\n")})
	for _, want := range []string{"See the &lt;guide>.", "- `a`: first"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
}

// An unclosed fence in Args free text must not swallow the entries after it.
func TestFunctionHoverClosesFenceInArgsFreeText(t *testing.T) {
	got := formatFunctionHover(docgen.FunctionDoc{Name: "f", Parsed: docgen.ParseDocstring("Sum.\n\nArgs:\n  ```\n  text\n  a: first\n")})
	i := strings.Index(got, "- `a`")
	if i < 0 || strings.Count(got[:i], "```")%2 != 0 {
		t.Errorf("fence open before entries: %s", got)
	}
}
