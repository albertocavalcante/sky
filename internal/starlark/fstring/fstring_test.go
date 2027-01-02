package fstring_test

import (
	"maps"
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
	"github.com/albertocavalcante/sky/internal/starlark/fstring"
)

func TestRewrite(t *testing.T) {
	for src, want := range map[string]string{
		`f""`:                       `f()`,
		`f"abc"`:                    `f(   )`,
		`f"{x}"`:                    `f([x])`,
		`f"a {b} c {d}"`:            `f(  [b    ,d])`,
		`f'{x}{y}'`:                 `f([x ,y])`,
		`fr"\d{x}\"{y}"`:            `fr(  [x   ,y])`,
		`f"é{x}é"; y`:               `f( [x] ); y`,
		`f"{{}}{x}{{"`:              `f(    [x]  )`,
		`f"{x!r}{ y ! s }"`:         `f([x   , y ]    )`,
		`f"{x != y!s}"`:             `f([x != y]  )`,
		"f\"\"\"a\n{x}\r\nb\"\"\"":  "f(   \n[x]\r\n   )",
		`f"{d["k"]}{f"{x}"}"`:       `f([d["k"] ,f([x])])`,
		"f\"{x!r # c}\n}\"":         "f([x]      \n )",
		"f\"{x! # c}\n s\\\n}{y}\"": "f([x      \n   \n ,y])",
		"f\"{\n  x # }\n}\"":        "f([\n  x # }\n])",
		`f"{ {"a": 1}["a"] }"`:      `f([ {"a": 1}["a"] ])`,
		`f"{lambda x: x}"`:          `f([lambda x: x])`,
		`# f"{"`:                    `# f"{"`,
		`"f'{x}'" + 'f"'`:           `"f'{x}'" + 'f"'`,
		`rf"{x}" + bf"{x}"`:         `rf"{x}" + bf"{x}"`,
		`xf"{x}" + f`:               `xf"{x}" + f`,
		`r"\" f'{x}'"`:              `r"\" f'{x}'"`,
	} {
		file, err := fstring.Rewrite("a", []byte(src))
		if err != nil {
			t.Errorf("%s: %v", src, err)
			continue
		}
		if string(file.Src) != want {
			t.Errorf("%q: got %q, want %q", src, file.Src, want)
		}
	}
}

// parse reads src as Buck2 does, and returns the names in it with their places.
func parse(src string) (string, error) {
	file, err := fstring.Rewrite("a", []byte(src))
	if err != nil {
		return "", err
	}
	f, err := (&syntax.FileOptions{}).Parse("a", file.Src, 0)
	if err != nil {
		return "", file.Explain(err)
	}
	if err := file.Restore(f); err != nil {
		return "", err
	}
	var names []string
	syntax.Walk(f, func(n syntax.Node) bool {
		if id, ok := n.(*syntax.Ident); ok {
			names = append(names, id.NamePos.String()+" "+id.Name)
		}
		return true
	})
	return strings.Join(names, ", "), nil
}

func TestNamesInFStrings(t *testing.T) {
	for src, want := range map[string]string{
		"f\"a\\\r\n{x}\" + '\\\r\n' + f'{y}'": "a:2:2 x, a:3:8 y",
		`f"é {x} {y!r}"`:                      "a:1:6 x, a:1:10 y",
		`f"{f"{x}" + f(y)}"`:                  "a:1:7 x, a:1:13 f, a:1:15 y",
		`f"{x.y[z["k"]](a = b)}".c`:           "a:1:4 x, a:1:6 y, a:1:8 z, a:1:16 a, a:1:20 b, a:1:25 c",
		"f'''\r\n\r\n é{x}'''\ny":             "a:3:4 x, a:4:1 y",
		"f'''\r é{x}'''\ny":                   "a:2:4 x, a:3:1 y",
		`f"{[x for x in y]}"`:                 "a:1:5 x, a:1:11 x, a:1:16 y",
		`f"a" % f"{x if y else z}"`:           "a:1:16 y, a:1:11 x, a:1:23 z",
		`fr"\x{x}\u1" + fr'\'{y}\N'`:          "a:1:7 x, a:1:22 y", // no escapes in raw strings
		`f"\{x}}" + f"\\{y}" + f"\'"`:         "a:1:17 y",
	} {
		if got, err := parse(src); err != nil || got != want {
			t.Errorf("%s:\ngot  %s, %v\nwant %s", src, got, err, want)
		}
	}
}

func TestErrors(t *testing.T) {
	for src, want := range map[string]string{
		"x = f\"{y":               "a:1:7: the '{' of the f-string has no '}'",
		"x = f\"{y\"":             "a:1:7: the '{' of the f-string has no '}'",
		"x = f\"{y\n\"":           "a:1:7: the '{' of the f-string has no '}'",
		"x = f\"a":                "a:1:5: unfinished f-string",
		"x = f\"a\n\"":            "a:1:5: unfinished f-string",
		"x = f\"}\"":              "a:1:7: single '}' in an f-string, use '}}' for the character",
		"x = f\"{}\"":             "a:1:7: no expression between '{' and '}' of the f-string",
		"x = f\"{ }\"":            "a:1:7: no expression between '{' and '}' of the f-string",
		"x = f\"{y, z}\"":         "a:1:9: got ',', want '}' of the f-string",
		"x = f\"{y,}\"":           "a:1:9: got ',', want '}' of the f-string",
		"x = f\"{y z}\"":          "a:1:11: got identifier in an f-string",
		"x = f\"{y:>3}\"":         "a:1:10: got ':' in an f-string",
		"x = f\"{y=}\"":           "a:1:10: got '=' in an f-string",
		"x = f\"{*y}\"":           "a:1:8: got '*', want primary expression",
		"x = f\"{y for y in z}\"": "a:1:10: got for, want '}' of the f-string",
		"x = f\"{y)}\"":           "a:1:9: got ')', want '}' of the f-string",
		"x = f\"{(y}\"":           "a:1:7: the '{' of the f-string has no '}'",
		"x = f\"{y!}\"":           "a:1:9: want 's' or 'r' and '}' behind the '!' of the f-string",
		"x = f\"{y!a}\"":          "a:1:9: want 's' or 'r' and '}' behind the '!' of the f-string",
		"x = f\"{y!r:3}\"":        "a:1:9: want 's' or 'r' and '}' behind the '!' of the f-string",
		"x = f\"{y!r\"":           "a:1:9: want 's' or 'r' and '}' behind the '!' of the f-string",
		"x = f\"{1 +}\"":          "a:1:11: got '}' of the f-string, want primary expression",
		"x = f\"{1 +}é {2}\"":     "a:1:11: got '}' of the f-string, want primary expression",
		"x = f\"{1 + !r }{2}\"":   "a:1:12: got '!' of the f-string, want primary expression",
		"x = f\"{not}\"":          "a:1:11: got '}' of the f-string, want primary expression",
		// Buck2 reads 1 and for, and so does go.starlark.net.
		"x = f\"{1for a in []}\"":    "a:1:9: got for, want '}' of the f-string",
		"x = f\"{1e5for a in []}\"":  "a:1:11: got for, want '}' of the f-string",
		"x = f\"{lambda a}\"":        "a:1:16: got '}' of the f-string",
		"x = f\"{[1 2]}\"":           "a:1:12: got int literal in an f-string",
		"x = f\"{y for y in z}{2}\"": "a:1:10: got for, want '}' of the f-string",
		"x = f\"{f\"{1 +}\"}\"":      "a:1:14: got '}' of the f-string, want primary expression",
		"x = f\"{[1 +]}\"":           "a:1:12: got ']', want primary expression",
		"f\"a\" = 1":                 "a:1:1: can't assign to an f-string",
		"f\"a\" += 1":                "a:1:1: can't assign to an f-string",
		"x, (y, [f\"a\"]) = z":       "a:1:9: can't assign to an f-string",
		"for f\"{x}\" in y: pass":    "a:1:5: can't assign to an f-string",
		"x = [y for f\"a\" in z]":    "a:1:12: can't assign to an f-string",
		"x = f\"\\400\"":             "a:1:5: non-ASCII octal escape \\400 (use \\u0100 for the UTF-8 encoding of U+0100)",
		"x = f\"\\x{y}41\"":          "a:1:5: invalid escape sequence \\x{4",
		"x f\"{y}\"":                 "a:1:3: an f-string is not allowed here",
		"f\"{x}\" \"a\"":             "a:1:11: got string literal, want newline",
		"x.f\"{y}\"":                 "a:1:3: an f-string is not allowed here",
		"def f\"a\": pass":           "a:1:5: an f-string is not allowed here",
		"load(\"a\", fr\"b\")":       "a:1:11: an f-string is not allowed here",
		"load(\"a\", f\"b\")":        "a:1:11: an f-string is not allowed here",
	} {
		_, err := parse(src + "\n")
		if err == nil || err.Error() != want {
			t.Errorf("%s:\ngot  %v\nwant %s", src, err, want)
		}
	}
}

// An error in an f-string never names a bracket or a comma of the code that replaces it.
func TestErrorsNameOnlyTheSource(t *testing.T) {
	tokens := strings.Fields("a 1 1for .a = == + != * ** : ; . , ( ) [ ] { } 's' f'{b}' for in if else not not lambda lambda a: !r ! # | - return def load")
	mark := regexp.MustCompile(`'([][(){},!])'`)
	random := rand.New(rand.NewPCG(1, 2))
	found := map[string]bool{}
	for range 200000 {
		var src strings.Builder
		src.WriteString(`x = f"`)
		for range 1 + random.IntN(2) {
			src.WriteString([]string{"", "text "}[random.IntN(2)] + "{")
			for range 1 + random.IntN(6) {
				src.WriteString(tokens[random.IntN(len(tokens))] + []string{"", " "}[random.IntN(2)])
			}
			src.WriteString("}")
		}
		src.WriteString(`"`)
		_, err := parse(src.String())
		e, ok := err.(syntax.Error)
		if !ok {
			continue
		}
		found[e.Msg] = true
		got, want, _ := strings.Cut(e.Msg, ", want ")
		if m := mark.FindStringSubmatch(got); m != nil && strings.HasPrefix(got, "got ") && !strings.Contains(src.String()[max(0, e.Pos.Col-2):e.Pos.Col], m[1]) {
			t.Fatalf("%s: %v: the source has something else there", &src, err)
		}
		if m := mark.FindStringSubmatch(want); m != nil && !strings.HasSuffix(want, "of the f-string") && m[1] != "}" {
			t.Fatalf("%s: %v: the source needs none", &src, err)
		}
	}
	if len(found) < 40 {
		t.Errorf("only %d messages: %q", len(found), slices.Sorted(maps.Keys(found)))
	}
}

// printer writes random code and notes the place of each name.
type printer struct {
	*rand.Rand
	src       strings.Builder
	line, col int
	names     []string
}

func (p *printer) print(text string) {
	p.src.WriteString(text)
	for _, r := range text {
		p.col++
		if r == '\n' {
			p.line, p.col = p.line+1, 1
		}
	}
}

func (p *printer) pick(texts ...string) { p.print(texts[p.IntN(len(texts))]) }

func (p *printer) name() {
	name := []string{"x", "f", "fr", "é", "name"}[p.IntN(5)]
	file := "a"
	pos := syntax.MakePosition(&file, int32(p.line), int32(p.col))
	p.names = append(p.names, pos.String()+" "+name)
	p.print(name)
}

func (p *printer) expr(depth int) {
	if depth == 0 {
		p.name()
		return
	}
	switch p.IntN(9) {
	case 0:
		p.name()
	case 1:
		p.pick(`"f'{q}'"`, `'"'`, `r"\"{"`, `b"}"`, `"""a"}"""`, "1", "'\\\n'", `"!"`)
	case 2:
		p.name()
		p.print("(")
		p.expr(depth - 1)
		p.print(", ")
		p.expr(depth - 1)
		p.print(")")
	case 3:
		p.print("[")
		p.expr(depth - 1)
		p.pick("]", ", ]", ",\n]", "  # f\"{ }\n]")
	case 4:
		p.print("{")
		p.expr(depth - 1)
		p.print(": ")
		p.expr(depth - 1)
		p.print("}")
	case 5:
		p.print("(")
		p.expr(depth - 1)
		p.pick(" != ", "!=", " + ", " if 1 else ")
		p.expr(depth - 1)
		p.print(")")
	default:
		p.fstring(depth)
	}
}

func (p *printer) fstring(depth int) {
	p.pick("f", "fr")
	quote := []string{`"`, `'`, `"""`, `'''`}[p.IntN(4)]
	p.print(quote)
	for range p.IntN(5) {
		if p.IntN(2) == 0 {
			p.pick("a", "é ", "{{", "}}", "#", `\\`, `\n`, `\"`, `\'`, `\d`, `\{`, "!", ":", "f ", "\\\n")
			if len(quote) == 3 {
				p.pick("\n", "", "\n\n ")
			}
			continue
		}
		p.print("{")
		p.pick(" ", "\n") // "{{" is no field
		p.expr(depth - 1)
		p.pick("", " ", " # }\n", " if 1 else 2", "!=1")
		p.pick("", "", "!r", "! s\n", "!r # }\n", "! # \"\n s")
		p.print("}")
	}
	p.print(quote)
}

func TestRandomFStrings(t *testing.T) {
	found, formatted := 0, 0
	for seed := range uint64(20000) {
		p := &printer{Rand: rand.New(rand.NewPCG(seed, 2)), line: 1, col: 1}
		for range 1 + p.IntN(3) {
			p.name()
			p.print("(")
			p.expr(4)
			p.print(")\n")
		}
		src := p.src.String()
		got, err := parse(src)
		if err != nil {
			t.Fatalf("seed %d: %v in\n%s", seed, err, src)
		}
		if want := strings.Join(p.names, ", "); got != want {
			t.Fatalf("seed %d:\n%s\ngot  %s\nwant %s", seed, src, got, want)
		}
		found += len(fstring.Find([]byte(src)))
		if seed%10 != 0 {
			continue
		}
		// The formatter refuses the file or keeps every f-string.
		out, err := formatter.CST.Format([]byte(src), "a.bzl", filekind.KindBzl)
		if err != nil {
			continue
		}
		formatted++
		if a, b := texts(src), texts(string(out)); !slices.Equal(a, b) {
			t.Fatalf("seed %d:\n%s\nbecame\n%s", seed, src, out)
		}
	}
	if found < 10000 || formatted < 500 {
		t.Errorf("only %d f-strings, %d files formatted", found, formatted)
	}
}

func texts(src string) (texts []string) {
	for _, l := range fstring.Find([]byte(src)) {
		texts = append(texts, src[l.Start:l.End])
	}
	return texts
}

// Rewrite never panics, and each error has a place in the file.
func FuzzRewrite(f *testing.F) {
	for _, src := range []string{`f"{x!r}"`, `f"{f'{x}'}"`, "f'''{\n#}\n}'''", `f"\`, `f"{x!`, `fr"\"{`, `f"{(}"`} {
		f.Add(src)
	}
	f.Fuzz(func(t *testing.T, src string) {
		file, err := fstring.Rewrite("a", []byte(src))
		if err != nil {
			if e, ok := err.(syntax.Error); !ok || !e.Pos.IsValid() || e.Msg == "" {
				t.Fatalf("%q: %#v", src, err)
			}
			return
		}
		if strings.Count(string(file.Src), "\n") != strings.Count(src, "\n") {
			t.Fatalf("%q became %q", src, file.Src)
		}
	})
}

func TestRewriteNestingDepthAndBoundaries(t *testing.T) {
	// Deeply nested f-strings must return a syntax.Error rather than overflowing the stack.
	deep := strings.Repeat(`f"{`, 80) + "x" + strings.Repeat(`}"`, 80)
	_, err := fstring.Rewrite("deep.bzl", []byte(deep))
	if err == nil {
		t.Fatal("expected nesting depth error for 80-deep f-string")
	}
	if e, ok := err.(syntax.Error); !ok || !e.Pos.IsValid() {
		t.Fatalf("expected valid syntax.Error, got %#v", err)
	}

	// Legitimate nested f-strings still work.
	nested := strings.Repeat(`f"{`, 10) + "x" + strings.Repeat(`}"`, 10)
	if _, err := fstring.Rewrite("ok.bzl", []byte(nested)); err != nil {
		t.Fatalf("10-deep nested f-string failed: %v", err)
	}

	// Multiline regular string before an f-string, and fr-string not at byte offset 0.
	src := "a = \"\"\"line1\nline2\"\"\"\nb = fr\"\\x{x}\"\n"
	if got, err := parse(src); err != nil || !strings.Contains(got, "x") {
		t.Fatalf("multiline + non-zero offset fr-string: got=%q err=%v", got, err)
	}
}
