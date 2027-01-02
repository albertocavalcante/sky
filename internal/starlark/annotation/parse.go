package annotation

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	cst "github.com/albertocavalcante/starlark-cst-go/syntax"
	"go.starlark.net/syntax"
)

// Rules says whose annotations a file may have.
type Rules int

const (
	// Buck2 accepts only what is a type, and looks up the names in it.
	Buck2 Rules = iota
	// Bazel, with its default flags, accepts any expression as a type, and
	// ignores it. It also has declarations such as "x: int", "type X = int",
	// "def f[T](x: T)" and "cast(int, x)".
	Bazel
)

// File is a parsed file that may have annotations.
type File struct {
	// File is the tree without annotations, plus an expression statement for each
	// type. With the rules of Buck2 it stands in front of the statement that has
	// the type, so that the resolver binds the names in it correctly. With those
	// of Bazel it stands at the end of the file, where it only shows which names
	// types use.
	*syntax.File

	// Types are the types in the tree, in source order.
	Types []syntax.Expr

	// Invalid are the annotations that parse but that the rules refuse, such as a
	// string as the type for Buck2.
	Invalid []syntax.Error
}

// First returns the position of the first annotation in src, if there is one.
func First(filename string, src []byte) (syntax.Position, bool) {
	annotations := find(src, Bazel) // which has all of the syntax
	if len(annotations) == 0 {
		return syntax.Position{}, false
	}
	return PositionAt(filename, src, annotations[0].mark), true
}

// PositionAt returns the position of an offset in src, as go.starlark.net counts it.
func PositionAt(filename string, src []byte, offset int) syntax.Position {
	return (&locator{filename: filename, src: src, line: 1, col: 1}).at(offset)
}

// Parse is like opts.Parse for a source that may have annotations.
func Parse(opts *syntax.FileOptions, filename string, src []byte, mode syntax.Mode, rules Rules) (*File, error) {
	f, err := parse(opts, filename, src, mode, rules)
	if err == nil && rules == Bazel && bytes.Contains(src, []byte("cast")) {
		f.casts()
	}
	return f, err
}

func parse(opts *syntax.FileOptions, filename string, src []byte, mode syntax.Mode, rules Rules) (*File, error) {
	// A source with annotations does not parse, so any other keeps its cost.
	tree, err := opts.Parse(filename, src, mode)
	if err == nil {
		return &File{File: tree}, nil
	}
	annotations := find(src, rules)
	code := erase(src, annotations)
	var dots map[place]bool
	if rules == Bazel {
		code = castDots(code)
	} else {
		code, dots = valueDots(filename, code)
	}
	if bytes.Equal(code, src) {
		return nil, err
	}
	tree, treeErr := opts.Parse(filename, code, mode)
	restoreDots(tree, dots)
	f := &File{File: tree}
	owners := make(map[place][]owned)
	loc := &locator{filename: filename, src: src, line: 1, col: 1}
	var owner syntax.Position
	for i, a := range annotations {
		// The annotations of a def share their owner, and come in source order.
		if i == 0 || annotations[i-1].owner != a.owner {
			owner = loc.at(a.owner)
		}
		mark, start := loc.at(a.mark), loc.at(a.start)
		if before(treeErr, mark) {
			return nil, treeErr
		}
		if a.site == generic {
			continue
		}
		typ, err := parseType(opts, filename, src, a, start)
		if err != nil {
			return nil, err
		}
		if rules == Bazel {
			// Any expression will do.
		} else if err, bad := checkType(typ); bad {
			f.Invalid = append(f.Invalid, err)
		} else if offset, what := literal(a); what != "" {
			f.Invalid = append(f.Invalid, syntax.Error{Pos: loc.at(offset), Msg: what + notAllowed})
		}
		f.Types = append(f.Types, typ)
		key := place{owner.Line, owner.Col}
		owners[key] = append(owners[key], owned{typ: typ, mark: mark, end: loc.at(a.end), site: a.site})
	}
	if treeErr != nil {
		return nil, treeErr
	}
	if tree.Stmts, err = f.insert(tree.Stmts, owners, rules, true); err == nil && rules == Bazel {
		for _, typ := range f.Types {
			tree.Stmts = append(tree.Stmts, &syntax.ExprStmt{X: typ})
		}
	}
	return f, err
}

// casts adds the types in calls such as "cast(int, x)", which stay in the tree.
func (f *File) casts() {
	syntax.Walk(f.File, func(n syntax.Node) bool {
		if call, ok := n.(*syntax.CallExpr); ok && len(call.Args) == 2 {
			if fn, ok := call.Fn.(*syntax.Ident); ok && fn.Name == "cast" {
				f.Types = append(f.Types, call.Args[0])
				// Whoever prints the tree shows the "..." that castDots replaced.
				syntax.Walk(call.Args[0], func(n syntax.Node) bool {
					if lit, ok := n.(*syntax.Literal); ok && lit.Raw == ellipsis {
						lit.Raw = "..."
					}
					return true
				})
			}
		}
		return true
	})
}

// castDots replaces each "..." in the type of a cast.
func castDots(src []byte) []byte {
	if !bytes.Contains(src, []byte("cast")) || !bytes.Contains(src, []byte("...")) {
		return src
	}
	src = bytes.Clone(src)
	tokens, _ := lexer.Lex(src)
	f := finder{tokens: tokens, src: src}
	for ; f.kind(0) != cst.KindEOF; f.next++ {
		if f.word(0) == "cast" && f.kind(1) == cst.KindLParen {
			f.next += 2
			first := f.next
			f.skip(cst.KindComma)
			replaceDots(src, 0, tokens[first:f.next])
		}
	}
	return src
}

// valueDots replaces each "..." in src, and returns where they are. In a .bzl file of
// Buck2 it is an expression, which a type outside of an annotation needs, as in
// "T = tuple[str, ...]". Bazel allows it only in types.
func valueDots(filename string, src []byte) ([]byte, map[place]bool) {
	if !bytes.Contains(src, []byte("...")) {
		return src, nil
	}
	out := bytes.Clone(src)
	tokens, _ := lexer.Lex(src)
	replaceDots(out, 0, tokens)
	dots := make(map[place]bool)
	loc := &locator{filename: filename, src: src, line: 1, col: 1}
	for _, token := range tokens {
		if token.Kind == cst.KindEllipsis {
			pos := loc.at(token.Span.Start)
			dots[place{pos.Line, pos.Col}] = true
		}
	}
	return out, dots
}

// restoreDots gives the literals at dots the text "..." again. They have no value.
func restoreDots(tree *syntax.File, dots map[place]bool) {
	if tree == nil || len(dots) == 0 {
		return
	}
	syntax.Walk(tree, func(n syntax.Node) bool {
		if lit, ok := n.(*syntax.Literal); ok && dots[place{lit.TokenPos.Line, lit.TokenPos.Col}] {
			lit.Raw, lit.Value = "...", nil
		}
		return true
	})
}

// before reports whether err is a syntax error in front of pos.
func before(err error, pos syntax.Position) bool {
	serr, ok := err.(syntax.Error)
	return err != nil && (!ok || serr.Pos.Line < pos.Line || serr.Pos.Line == pos.Line && serr.Pos.Col < pos.Col)
}

type place struct{ line, col int32 }

type owned struct {
	typ       syntax.Expr
	mark, end syntax.Position
	site      site
}

// insert puts the types in front of their statements.
func (f *File) insert(stmts []syntax.Stmt, owners map[place][]owned, rules Rules, top bool) (out []syntax.Stmt, err error) {
	into := func(body *[]syntax.Stmt) {
		if err == nil {
			*body, err = f.insert(*body, owners, rules, false)
		}
	}
	for _, stmt := range stmts {
		start, _ := stmt.Span()
		for _, o := range owners[place{start.Line, start.Col}] {
			if o.site == alias && !top {
				f.Invalid = append(f.Invalid, syntax.Error{Pos: start, Msg: "a type statement is not allowed in a function or block"})
			}
			if o.site == assignment {
				assign, ok := stmt.(*syntax.AssignStmt)
				if x, isExpr := stmt.(*syntax.ExprStmt); isExpr && rules == Bazel {
					// A declaration binds its name, as an assignment does.
					assign = &syntax.AssignStmt{OpPos: o.mark, Op: syntax.EQ, LHS: x.X, RHS: &syntax.Literal{Token: syntax.INT, TokenPos: o.mark, Raw: "0", Value: int64(0)}}
					stmt = assign
				} else if !ok {
					return nil, syntax.Error{Pos: o.end, Msg: "want '=' and a value after a type annotation"}
				}
				if what := annotatedTarget(assign, rules); what != "" {
					f.Invalid = append(f.Invalid, syntax.Error{Pos: o.mark, Msg: "a type annotation is not allowed on " + what})
				}
			}
			if rules == Buck2 {
				out = append(out, &syntax.ExprStmt{X: o.typ})
			}
		}
		out = append(out, stmt)
		switch stmt := stmt.(type) {
		case *syntax.DefStmt:
			into(&stmt.Body)
		case *syntax.IfStmt:
			into(&stmt.True)
			into(&stmt.False)
		case *syntax.ForStmt:
			into(&stmt.Body)
		case *syntax.WhileStmt:
			into(&stmt.Body)
		}
	}
	return out, err
}

// annotatedTarget says why an assignment cannot have an annotation, or returns "".
func annotatedTarget(stmt *syntax.AssignStmt, rules Rules) string {
	if stmt.Op != syntax.EQ {
		return "an augmented assignment"
	}
	switch unparen(stmt.LHS).(type) {
	case *syntax.TupleExpr, *syntax.ListExpr:
		return "an assignment to several targets"
	case *syntax.Ident:
		return ""
	}
	if rules == Bazel {
		return "anything but a single name"
	}
	return ""
}

// locator turns ascending offsets into positions, as the scanner of
// go.starlark.net counts them.
type locator struct {
	filename  string
	src       []byte
	offset    int
	line, col int32
}

func (l *locator) at(offset int) syntax.Position {
	limit := min(offset, len(l.src))
	for l.offset < limit {
		r, size := utf8.DecodeRune(l.src[l.offset:])
		if size == 0 {
			break
		}
		l.offset += size
		switch {
		case r == '\r' && l.offset < len(l.src) && l.src[l.offset] == '\n':
			// The "\n" ends the line.
		case r == '\n' || r == '\r':
			l.line++
			l.col = 1
		default:
			l.col++
		}
	}
	return syntax.MakePosition(&l.filename, l.line, l.col)
}

// ellipsis stands for "...", which go.starlark.net does not know. It is as long,
// and no other number is valid in a type of Buck2.
const ellipsis = "0.0"

// replaceDots replaces each "..." of tokens in text, which starts at an offset.
// It leaves dots that touch a name, a number, a string or another dot: together
// they could be a valid number, and go.starlark.net rejects the dots.
func replaceDots(text []byte, offset int, tokens []lexer.Token) {
	for _, token := range tokens {
		start, end := token.Span.Start-offset, token.Span.End-offset
		if token.Kind != cst.KindEllipsis || start > 0 && joinsNumber(text[start-1]) || end < len(text) && joinsNumber(text[end]) {
			continue
		}
		copy(text[start:], ellipsis)
	}
}

func joinsNumber(c byte) bool {
	return c >= utf8.RuneSelf || c == '_' || c == '.' || c == '"' || c == '\'' ||
		'0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}

// CheckType returns an error if the type in text is not an expression that may
// be a type with the rules of Bazel. text is the source of a [Span]. Escapes
// in strings do not matter, as hosts differ in those they accept.
func CheckType(text []byte) error {
	tokens, _ := lexer.Lex(text)
	plain := bytes.Clone(text)
	for _, token := range tokens {
		if token.Kind == cst.KindString || token.Kind == cst.KindBytes {
			str := plain[token.Span.Start:token.Span.End]
			for i := 0; i+1 < len(str); i++ {
				if str[i] == '\\' {
					str[i], str[i+1] = ' ', ' '
				}
			}
		}
	}
	name := ""
	_, err := parseType(&syntax.FileOptions{}, name, plain, annotation{end: len(text), tokens: tokens}, syntax.MakePosition(&name, 1, 1))
	return err
}

// parseType parses the type of a, which starts at pos.
func parseType(opts *syntax.FileOptions, filename string, src []byte, a annotation, pos syntax.Position) (syntax.Expr, error) {
	// The parentheses allow a type with line breaks.
	text := make([]byte, 0, a.end-a.start+2)
	text = append(append(append(text, '('), src[a.start:a.end]...), ')')
	replaceDots(text[1:], a.start, a.tokens)
	expr, err := opts.ParseExpr(filename, syntax.FilePortion{Content: text, FirstLine: pos.Line, FirstCol: pos.Col - 1}, 0)
	if err != nil {
		if serr, ok := err.(syntax.Error); ok {
			serr.Msg = "invalid type annotation: " + strings.TrimSuffix(serr.Msg, ", want ')'")
			err = serr
		}
		return nil, err
	}
	paren, ok := expr.(*syntax.ParenExpr)
	if !ok { // find does not return a type such as "a)(b"
		return nil, syntax.Error{Pos: pos, Msg: "invalid type annotation"}
	}
	if tuple, ok := paren.X.(*syntax.TupleExpr); ok && len(tuple.List) > 0 { // not "()"
		return nil, syntax.Error{Pos: pos, Msg: "invalid type annotation: a tuple of types needs parentheses"}
	}
	return paren.X, nil
}
