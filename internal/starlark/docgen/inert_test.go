package docgen

import (
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

var (
	renderers = []goldmark.Markdown{
		goldmark.New(),
		goldmark.New(goldmark.WithExtensions(extension.GFM)),
		goldmark.New(goldmark.WithExtensions(extension.Footnote)),
		goldmark.New(goldmark.WithExtensions(extension.GFM, extension.Footnote)),
	}
	runsScript = regexp.MustCompile(`^[\x00-\x20]*(?i:javascript|vbscript|data):`)
	// A list item, any other block with a sign, a link definition, indented code, a blank line.
	blocks = []*regexp.Regexp{
		regexp.MustCompile(`(?m)^[ \t]*([-*+]|[0-9]{1,9}[.)])([ \t]|$)`),
		regexp.MustCompile(`(?m)^[ \t]*[-#>|=*_+]`),
		regexp.MustCompile(`(?m)^[ \t]*\[(\\.|[^]\\[])+\]:`),
		regexp.MustCompile(`(?m)^( {4}| *\t)[ \t]*[^ \t\n]`),
		regexp.MustCompile(`(?m)^[ \t]*$`),
	}
	ownTags = regexp.MustCompile(`<br>|<pre>|</pre>|<code( class="language-[^"<>]*")?>|</code>`)
	ownHTML = regexp.MustCompile(`^(` + ownTags.String() + `)$`)
)

// liveMarkdown returns the first HTML or script link that goldmark reads in out, or "".
func liveMarkdown(out string, own *regexp.Regexp) string {
	for _, md := range renderers {
		source, found := []byte(out), ""
		link := func(target []byte) {
			// As goldmark writes it, with character references and backslashes read.
			if runsScript.Match(util.URLEscape(target, true)) {
				found = "link to " + string(target)
			}
		}
		_ = ast.Walk(parseMarkdown(md, source), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
			switch n := n.(type) {
			case *ast.HTMLBlock:
				found = "HTML block"
			case *ast.RawHTML:
				if tag := string(n.Segments.Value(source)); own == nil || !own.MatchString(tag) {
					found = "HTML " + tag
				}
			case *ast.Link:
				link(n.Destination)
			case *ast.Image:
				link(n.Destination)
			case *ast.AutoLink:
				link(n.URL(source))
			}
			if found != "" {
				return ast.WalkStop, nil
			}
			return ast.WalkContinue, nil
		})
		if found != "" {
			return found
		}
	}
	return ""
}

// parseMarkdown returns an empty document for the text on which goldmark v1.8.2 panics, which
// is a tab before a backtick at the start of a footnote.
func parseMarkdown(md goldmark.Markdown, source []byte) (doc ast.Node) {
	defer func() {
		if recover() != nil {
			doc = ast.NewDocument()
		}
	}()
	return md.Parser().Parse(text.NewReader(source))
}

// checkBlocks checks that escaping makes no block that the docstring does not have.
func checkBlocks(t *testing.T, s string) {
	t.Helper()
	undo := strings.NewReplacer("]&#40;", "](", "]&#58;", "]:") // of defuseLinks
	for _, code := range []func(string, string) string{htmlCode, plainCode} {
		out, fenced := escapeLines(s, code)
		var prose, inFence []string
		fence := ""
		for line := range strings.SplitSeq(out, "\n") {
			switch {
			case fence == "":
				prose = append(prose, line)
				fence = fenceOpen(line)
			case fenceClose(line, fence):
				fence = ""
			default:
				inFence = append(inFence, undo.Replace(line))
			}
		}
		if fence != "" || undo.Replace(strings.Join(fenced, "\n")) != strings.Join(inFence, "\n") {
			t.Fatalf("code %q, but fences around %q\n in %q\nout %q", fenced, inFence, s, out)
		}
		if len(fenced) > 0 || strings.Contains(out, "```\n```") || strings.Contains(out, "~~~\n~~~") {
			continue // the lines of code cannot be told apart in s
		}
		text := strings.ReplaceAll(s, "\r", "\n")
		for _, block := range blocks {
			if had, has := len(block.FindAllString(text, -1)), len(block.FindAllString(strings.Join(prose, "\n"), -1)); has > had {
				t.Fatalf("%d lines match %s, but there were %d\n in %q\nout %q", has, block, had, s, out)
			}
		}
	}
}

// checkInert checks a docstring in every place that has one.
func checkInert(t *testing.T, s string) {
	t.Helper()
	checkBlocks(t, s)
	line := EscapeInlineMarkdown(s)
	cell := cellBlock(s)
	for place, out := range map[string]string{
		"hover":        EscapeMarkdown(s),
		"line":         line,
		"page":         escapeBlock(s),
		"quote":        "> " + strings.ReplaceAll(escapeBlock(s), "\n", "\n> "),
		"item":         "- `E`: " + itemBlock(s),
		"cell":         "| a |\n|---|\n| " + cell + " |\n",
		"cell, value":  "| a |\n|---|\n| " + cell + " (default: " + cellText(codeSpan(`")<kbd>`)) + ") |\n",
		"after a note": "x[^1]\n\n[^1]: a\n\n" + escapeBlock(s),
	} {
		own := ownHTML
		if place == "hover" || place == "line" {
			own = nil
		}
		if live := liveMarkdown(out, own); live != "" {
			t.Fatalf("%s: %s\n in %q\nout %q", place, live, s, out)
		}
	}
	// Outside code blocks there is no "<" of the text at all, whatever a renderer does.
	if out := ownTags.ReplaceAllString(cell, "") + line; strings.Contains(out, "<") {
		t.Fatalf("< in %q\nout %q", s, out)
	}
}

var inertSeeds = []string{
	"see http://x.io/`<img src=x>`",
	`"http://x.io/\<img>`,
	"[a](`)<img src=x>`",
	"[a](b \")`\")<img src=x>`",
	"[a](b \"\n`\")<img src=x>`",
	"[a](b \"<http://x.io>`\")<img src=x>`",
	"[a](b \"<\n`\")<img src=x>`",
	"[a](\n`)<img src=x>`",
	"[a][`]<img src=x>`\n\n[`]: x",
	`[http://x\<http://a](javascript:alert(1))>`,
	"[a http://x.io](javascript:x)",
	`[http://x.io\](javascript:x)`,
	"[a]\n\n[a]:\n  javascript:alert('<')",
	"[a](\njavascript:x)",
	"http://x.io/`a b` `<img src=x>`", // live on GitHub, which goldmark does not show
	"``_http://x.io/`<img>`",
	"http://x.io/`[\n\n`<img src=x>\\`| ",
	"http://x.io/\\`[ `<img src=x>\\`",
	"z``ax@y.io`<img>``",
	"a`@b.co <img src=x>`",
	"`@b.co <img src=x>`",
	"<?a@b.co>\n\n`<img src=x>`",
	"http://x.io/`a b`\n`<kbd>x</kbd>`",
	"z`a@b.co b`\n`<kbd>x</kbd>`",
	`[a](javascript\&colon;x)`,
	"[a](javascript&colon;x)",
	"http://x.io/`[ `](javascript&colon;x) `",
	"[a](&#106;avascript:x) `[a](&#106;avascript:x)`",
	"M[^1].\n\n[^1]: a\n\n    <kbd>",
	"M[^1].\n\n[^1]: a\n\n    [a](javascript&colon;x)",
	"M[^1].\n\n[^1]: a\n\n    ```\n    x\n    ```\n    <kbd>",
	"- a[^1]\n\n[^1]: a\n\n\t<kbd>",
	"[a](b \"",
	"a ```\n``` b ````\n\n```\n<img src=x>\n```",
	"- a ```\n    ``` b ````\n      ~~~\n\n```\n<img src=x>\n```",
	"```a\r@```<img> ",
	"| a | b |\n|---|---|\n| `x | <img src=x> ` |",
	"| a | b |\n|---|---|\n| ` | ` `<img src=x>` |",
	"~~~ <img src=x>|b\n---|---\n~~~",
	"[^1]:\n~~~~~\n<img src=x>\n~~~~~",
}

func TestEscapeMarkdownFenceEdgeCases(t *testing.T) {
	t.Run("fence info string escapes angle brackets", func(t *testing.T) {
		got := EscapeMarkdown("~~~ <img src=x>|b\n---|---\n~~~")
		if strings.Contains(got, "<img") {
			t.Errorf("EscapeMarkdown left raw <img in fence info string:\n%s", got)
		}
		if !strings.Contains(got, "&lt;img") {
			t.Errorf("expected &lt;img in fence info string:\n%s", got)
		}
	})

	t.Run("link definition directly before fence is neutralized", func(t *testing.T) {
		got := EscapeMarkdown("[^1]:\n~~~~~\n<img src=x>\n~~~~~")
		if strings.HasPrefix(got, "[^1]:\n") {
			t.Errorf("EscapeMarkdown left bare link definition directly above fence:\n%s", got)
		}
		if !strings.Contains(got, "[^1]&#58;\n~~~~~\n<img src=x>\n~~~~~") {
			t.Errorf("unexpected output:\n%s", got)
		}
	})
}

func FuzzMarkdownIsInert(f *testing.F) {
	for _, seed := range inertSeeds {
		f.Add(seed)
	}
	f.Fuzz(checkInert)
}

// Whatever a docstring holds, the page has no HTML of it and no link to a script.
func TestMarkdownIsInert(t *testing.T) {
	pieces := strings.Split("http://x.io/ www.x.io ftp://x.io/ x@y.io <http://z.io> <a@b.co> `<img> <img <!-- <? \" ' ` ` `` ``` ~~~ \\ < > ] [ ]( ](a\" ) ]: ][ [a] [^1] [^1]: &colon; \\&colon; &#58; &Tab; javascript javascript:y) JavaScript\\:y) http://ok.io) | |---| - # 1. = a @ @b.co ( &lt; ! * _ : \t", " ")
	pieces = append(pieces, " ", " ", " ", "\n", "\n", "\n\n", "    ", "\r")
	r := rand.New(rand.NewPCG(1, 2))
	for range 20_000 {
		var s strings.Builder
		for range 2 + r.IntN(14) {
			s.WriteString(pieces[r.IntN(len(pieces))])
		}
		checkInert(t, s.String())
	}
}
