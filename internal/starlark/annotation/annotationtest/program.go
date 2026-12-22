// Package annotationtest writes random Starlark programs with type annotations.
package annotationtest

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"

	"go.starlark.net/syntax"
)

// Program is a random program and what is known about it.
type Program struct {
	Source string
	Plain  string   // Source without its annotations, and "0.0" for the "..." of casts
	Types  []string // the types in Source, as Dump writes them

	Undefined   []string // misspelt names in types, in source order
	UsedLoads   []string // loaded names that only types use
	UnusedLoads []string // loaded names that nothing uses
}

// Options chooses what programs contain.
type Options struct {
	Ellipsis bool // types with "...", which buildtools does not parse
	Comments bool // comments and line breaks inside types
	CRLF     bool
	Bazel    bool // what only Bazel accepts
}

// New returns the program for a seed.
func New(seed uint64, opts Options) Program {
	g := &generator{Rand: rand.New(rand.NewPCG(seed, 455)), opts: opts}
	return g.program()
}

type generator struct {
	*rand.Rand
	opts          Options
	source, plain strings.Builder
	prog          Program
	locals        int
}

// code writes text that is not an annotation.
func (g *generator) code(format string, args ...any) {
	text := fmt.Sprintf(format, args...)
	g.source.WriteString(text)
	g.plain.WriteString(text)
}

func (g *generator) program() Program {
	loads := []string{"LoadA", "LoadB", "LoadC", "LoadD"}
	g.code("\"\"\"Módulo: x: int = 1\"\"\"\n\nload(\":a.bzl\", \"LoadA\", \"LoadB\")\nload(\":b.bzl\", LoadC = \"Other\")\nload(\":c.bzl\", \"LoadD\")\n\nRec = record(a = field(int), b = field(list[str]))\n\n")
	for range 2 + g.IntN(4) {
		switch {
		case g.IntN(3) == 0:
			g.local("", "GLOBAL")
		case g.opts.Bazel && g.IntN(3) == 0:
			g.alias()
		default:
			g.def("")
		}
	}
	g.prog.Source, g.prog.Plain = g.source.String(), g.plain.String()
	if g.opts.CRLF {
		g.prog.Source = strings.ReplaceAll(g.prog.Source, "\n", "\r\n")
	}
	for _, name := range loads {
		if strings.Contains(strings.Join(g.prog.Types, " "), name) {
			g.prog.UsedLoads = append(g.prog.UsedLoads, name)
		} else {
			g.prog.UnusedLoads = append(g.prog.UnusedLoads, name)
		}
	}
	return g.prog
}

func (g *generator) name(prefix string) string {
	g.locals++
	return fmt.Sprintf("%s_%d", prefix, g.locals)
}

// add writes a type and its brackets, and what stands in Plain for them.
func (g *generator) add(before, after, plain string) {
	text, dump := g.typ(2)
	g.source.WriteString(before + text + after)
	g.plain.WriteString(strings.ReplaceAll(plain, "TYPE", strings.ReplaceAll(text, "...", "0.0")))
	g.prog.Types = append(g.prog.Types, dump)
}

func (g *generator) alias() {
	name := g.name("Alias")
	if g.IntN(3) == 0 {
		name += "[T, U]"
	}
	g.add("type "+name+" = ", "\n", "pass\n")
}

// writeValue writes a value.
func (g *generator) writeValue() {
	if g.opts.Bazel && g.IntN(4) == 0 {
		g.add("cast(", ", ", "cast(TYPE, ")
		g.writeValue()
		g.code(")")
		return
	}
	g.code("%s", g.value())
}

// local writes an assignment of a new name and returns it.
func (g *generator) local(indent, prefix string) string {
	name := g.name(prefix)
	if g.opts.Bazel && g.IntN(4) == 0 {
		g.code("%s%s", indent, name)
		g.add(": ", "\n", " = 0\n")
		return name
	}
	g.code("%s%s", indent, name)
	g.annotate(":", false)
	g.code(" = ")
	g.writeValue()
	g.code("\n")
	return name
}

// def writes a function and returns its name.
func (g *generator) def(indent string) string {
	fn := g.name("fn")
	g.code("%sdef %s", indent, fn)
	if g.opts.Bazel && g.IntN(4) == 0 {
		g.source.WriteString(pick(g, "[T]", "[T, U]", "[T,\n    U,  # x: int\n]"))
	}
	g.code("(")
	sep := ", "
	if g.IntN(3) == 0 {
		sep = ",\n" + indent + "        "
		g.code("\n%s        ", indent)
	}
	var params []string
	param := func(stars string) {
		name := g.name("p")
		params = append(params, name)
		g.code("%s%s", stars, name)
		g.annotate(":", true)
	}
	for range g.IntN(3) {
		param("")
		g.code("%s", sep)
	}
	for range g.IntN(3) {
		param("")
		g.code(" = ")
		g.writeValue()
		g.code("%s", sep)
	}
	if g.IntN(2) == 0 {
		param("*")
		g.code("%s", sep)
	}
	param("**")
	g.code(")")
	g.annotate(" ->", false)
	g.code(":\n")
	inner := indent + "    "
	if g.IntN(2) == 0 {
		g.code("%s\"\"\"Doc: x -> y.\"\"\"\n", inner)
	}
	for range g.IntN(3) {
		params = append(params, g.local(inner, "v"))
	}
	if g.IntN(3) == 0 {
		g.code("%sif not %s in %s:\n", inner, params[0], params[len(params)-1])
		params = append(params, g.local(inner+"    ", "v"))
	}
	if g.IntN(4) == 0 && indent == "" {
		params = append(params, g.def(inner))
	}
	g.code("%sreturn [%s]\n\n", inner, strings.Join(params, ", "))
	return fn
}

// value writes an expression with colons, commas and equals signs that belong to
// no annotation.
func (g *generator) value() string {
	return pick(g, "None", "1", `"é: int"`, "{1: 2, 3: {4: 5}}", "[1, 2, 3][1:2]", "lambda a, b = 1: a",
		"lambda: 0", "lambda a = lambda c, d: c, *b: a", "(lambda x: x)(1)", "dict(a = 1)", "[k for k in range(3)]",
		"1 if True else 2", "not None", "not (1 in [2])")
}

func pick[T any](g *generator, items ...T) T { return items[g.IntN(len(items))] }

// annotate writes an annotation behind mark, or none.
func (g *generator) annotate(mark string, inParens bool) {
	if g.IntN(4) == 0 {
		return
	}
	text, dump := g.typ(2)
	space := pick(g, " ", " ", "", "  ")
	if g.opts.Comments && g.IntN(6) == 0 {
		if inParens {
			space = " # x: int = 1\n            "
		} else {
			space = " \\\n  "
		}
	}
	g.source.WriteString(mark + space + text)
	g.prog.Types = append(g.prog.Types, dump)
}

// typ returns a type and its Dump.
func (g *generator) typ(depth int) (text, dump string) {
	if g.opts.Bazel && g.IntN(8) == 0 {
		text := pick(g, `"a: b, c"`, "{1: int}", "f(int, a = 1)", "lambda a, b = 1: a", "int if a else str", "[]", "[a for a in b]", "a[1:2].c[3][4]", "-1.5")
		x, err := syntax.ParseExpr("", text, 0)
		if err != nil {
			panic(err)
		}
		return "(" + text + ")", Dump(x)
	}
	kind := g.IntN(12)
	if depth == 0 {
		kind %= 4
	}
	gap := func() string {
		if g.opts.Comments && g.IntN(8) == 0 {
			return pick(g, " # a, b: [c = 1\n        ", "\n      ")
		}
		return ""
	}
	arg := func() (string, string) {
		text, dump := g.typ(depth - 1)
		return gap() + text + gap(), dump
	}
	switch kind {
	case 0, 1, 2:
		if g.IntN(12) == 0 {
			name := g.name("Misspelt")
			g.prog.Undefined = append(g.prog.Undefined, name)
			return name, "(Ident " + name + ")"
		}
		name := pick(g, "int", "str", "bool", "None", "Rec", "LoadA", "LoadB", "LoadC", "LoadD")
		return name, "(Ident " + name + ")"
	case 3:
		name := pick(g, "LoadA", "typing", "Rec")
		return name + ".Any", "(DotExpr (Ident " + name + ") (Ident Any))"
	case 4, 5:
		a, da := arg()
		name := pick(g, "list", "typing.Iterable", "set")
		return name + "[" + a + "]", index(name, da)
	case 6, 7:
		a, da := arg()
		b, db := arg()
		return "dict[" + a + ", " + b + "]", index("dict", "(TupleExpr "+da+" "+db+")")
	case 8:
		a, da := arg()
		b, db := arg()
		return "typing.Callable[[" + a + "], " + b + "]", index("typing.Callable", "(TupleExpr (ListExpr "+da+") "+db+")")
	case 9:
		a, da := arg()
		b, db := arg()
		return "(" + a + ", " + b + ")", "(TupleExpr " + da + " " + db + ")"
	case 10:
		if g.opts.Ellipsis {
			a, da := arg()
			return "tuple[" + a + ", ...]", index("tuple", "(TupleExpr "+da+" (Literal 0))")
		}
		fallthrough
	default:
		a, da := g.typ(0)
		b, db := g.typ(0)
		return a + pick(g, " | ", "|") + b, "(BinaryExpr| " + da + " " + db + ")"
	}
}

func index(name, arg string) string {
	first, rest, ok := strings.Cut(name, ".")
	x := "(Ident " + first + ")"
	if ok {
		x = "(DotExpr " + x + " (Ident " + rest + "))"
	}
	return "(IndexExpr " + x + " " + arg + ")"
}

// Dump writes a tree without positions, comments, parentheses and the given nodes.
func Dump(n syntax.Node, skip ...syntax.Expr) string {
	var b strings.Builder
	var closers []string
	syntax.Walk(n, func(n syntax.Node) bool {
		if n == nil {
			b.WriteString(closers[len(closers)-1])
			closers = closers[:len(closers)-1]
			return true
		}
		closer := ")"
		if stmt, ok := n.(*syntax.ExprStmt); ok && slices.Contains(skip, stmt.X) {
			return false
		}
		if _, ok := n.(*syntax.ParenExpr); ok {
			closers = append(closers, "")
			return true
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "(%s", strings.TrimPrefix(fmt.Sprintf("%T", n), "*syntax."))
		switch n := n.(type) {
		case *syntax.Ident:
			b.WriteString(" " + n.Name)
		case *syntax.Literal:
			fmt.Fprintf(&b, " %v", n.Value)
		case *syntax.BinaryExpr:
			b.WriteString(n.Op.String())
		case *syntax.UnaryExpr:
			b.WriteString(n.Op.String())
		case *syntax.AssignStmt:
			b.WriteString(n.Op.String())
		}
		closers = append(closers, closer)
		return true
	})
	return b.String()
}
