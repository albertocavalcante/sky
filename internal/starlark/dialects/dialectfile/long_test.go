package dialectfile

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Hostile text of the largest size must not take more than linear time. That is less
// than a second, and quadratic time is minutes. The limit leaves room for a busy
// machine and the race detector.
func TestLongInput(t *testing.T) {
	const h = "dialect(name = \"a\")\n"
	fill := func(before, repeated, after string) string {
		return h + before + strings.Repeat(repeated, (maxSize-len(h+before+after))/len(repeated)) + after
	}
	// Each item is different, so that no early error hides the work.
	list := func(before, item, after string) string {
		var b strings.Builder
		b.WriteString(before)
		for i := 0; b.Len() < maxSize-len(after)-len(item)-8; i++ {
			fmt.Fprintf(&b, item, i)
		}
		return b.String() + after
	}
	for name, text := range map[string]string{
		"one line":        fill("def f(a = [", "é,", "1]): ..."),
		"attributes":      fill("def f(a = b", ".c", "): ..."),
		"strings":         fill("def f(a = [", "'',", "]): ..."),
		"backslashes":     fill("def f(a = '''", `\é`, "'''): ..."),
		"doc lines":       fill("class c:\n  '''", " \n", "'''\n  ..."),
		"parameters":      fill("def f(", "a,", "): ..."),
		"patterns":        list("dialect(name = \"a\", files = [", "'%x',", "])"),
		"syntax":          list("dialect(name = \"a\", syntax = [", "'%x',", "])"),
		"settings":        list("dialect(", "a%x = 1,", ")"),
		"many parameters": list(h+"def f(", "a%x,", "): ..."),
		"slashes":         fill("def f(a,", "/,", "): ..."),
		"types":           list(h+"a: dict[", "t%x,", "]"),
		"union":           list(h+"a: b", "|t%x", ""),
		"classes":         list(h, "class c%x: ...\n", ""),
		"members":         list(h+"a: c\nclass c:\n", " m%x: c\n", ""),
		"used types":      list(h+"def f(", "a%x: t%[1]x,", "): ..."),
		"empty lines":     fill("", " \n", ""),
		"open string":     fill("a: '", "é", ""),
		"minus":           fill("def f(a = ", "-", "1): ..."),
		"line then error": fill("def f(a = [", "1,", "$]"),
	} {
		start := time.Now()
		if f, err := Parse("x", []byte(text)); err == nil {
			_, _ = NewSet([]*File{f}, nil)
		}
		if took := time.Since(start); took > time.Minute {
			t.Errorf("%s: %v", name, took)
		}
	}
}
