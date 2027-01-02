package dialectfile

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/albertocavalcante/sky/internal/starlark/formatstyle"
)

const (
	// maxSize is the limit for the text of a file. Files that describe hosts with a
	// hundred functions have 30 KB.
	maxSize = 1 << 20

	// maxDecls is the limit for the names in a file, classes and members included.
	maxDecls = 10_000

	// maxPatterns is the limit for the file patterns of a dialect, each of which is
	// compared with every file of a project. maxPattern is the longest name of a file.
	maxPatterns = 100
	// maxRootFiles is the limit for root_files. The editor looks for each of them in
	// every directory above a file.
	maxRootFiles = 10
	// maxLoadFunctions is the limit for load_functions.
	maxLoadFunctions = 10
	maxPattern       = 255

	// maxBrackets bounds nested brackets, for which the parser calls itself.
	maxBrackets = 32
)

// update ends the message for a word that a later version of Sky may have added.
const update = "; if it is new, update Sky"

// Error is a mistake in a dialect file.
type Error struct {
	File      string
	Line, Col int
	Msg       string
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s:%d:%d: %s", e.File, e.Line, e.Col, e.Msg)
}

type parser struct {
	lex   *lexer
	tok   token
	decls int
	class string          // the class around the current line, or ""
	refs  map[string]bool // see File.refs
}

// Parse reads the text of a dialect file. The name is used in errors only, which
// are of type *Error.
func Parse(name string, src []byte) (*File, error) {
	fail := func(line int, format string, args ...any) error {
		return &Error{File: name, Line: line, Col: 1, Msg: fmt.Sprintf(format, args...)}
	}
	if len(src) > maxSize {
		return nil, fail(1, "the file is larger than %d bytes", maxSize)
	}
	if !utf8.Valid(src) {
		valid := 0
		for {
			r, size := utf8.DecodeRune(src[valid:])
			if r == utf8.RuneError && size < 2 {
				break
			}
			valid += size
		}
		return nil, fail(1+strings.Count(string(src[:valid]), "\n"), "the text is not valid UTF-8")
	}
	p := &parser{lex: newLexer(name, strings.TrimPrefix(string(src), "\ufeff")), refs: map[string]bool{}}
	if err := p.advance(); err != nil {
		return nil, err
	}
	return p.file(name)
}

func (p *parser) advance() error {
	tok, err := p.lex.next()
	if err != nil {
		return err
	}
	p.tok = tok
	return nil
}

func (p *parser) failAt(t token, format string, args ...any) error {
	return &Error{File: p.lex.file, Line: t.line, Col: t.col, Msg: fmt.Sprintf(format, args...)}
}

func (p *parser) unexpected(want string) error {
	return p.failAt(p.tok, "expected %s, found %s", want, p.tok.describe())
}

func (p *parser) at(kind tokenKind, text string) bool {
	return p.tok.kind == kind && p.tok.text == text
}

func (p *parser) op(text string) error {
	if !p.at(tokOp, text) {
		return p.unexpected(fmt.Sprintf("%q", text))
	}
	return p.advance()
}

// endLine reads the end of a statement.
func (p *parser) endLine() error {
	switch p.tok.kind {
	case tokNewline:
		return p.advance()
	case tokEOF:
		return nil
	}
	return p.unexpected("the end of the line")
}

func (p *parser) name(what string) (token, error) {
	t := p.tok
	if t.kind != tokName {
		return t, p.unexpected(what)
	}
	if slices.Contains(keywords, t.text) {
		return t, p.failAt(t, "%q is a keyword and cannot be %s", t.text, what)
	}
	return t, p.advance()
}

// keywords cannot be names in a Starlark file or in Python, whose editors open
// dialect files.
var keywords = []string{
	"False", "None", "True", "and", "as", "async", "await", "break", "class",
	"continue", "def", "del", "elif", "else", "except", "finally", "for", "from",
	"global", "if", "import", "in", "is", "lambda", "load", "nonlocal", "not", "or",
	"pass", "raise", "return", "try", "while", "with", "yield",
}

func (p *parser) file(name string) (*File, error) {
	f := &File{Path: name, refs: p.refs}
	if p.tok.kind == tokString {
		f.Doc = cleanDoc(p.tok.value)
		if err := p.advance(); err != nil {
			return nil, err
		}
		if err := p.endLine(); err != nil {
			return nil, err
		}
	}
	if !p.at(tokName, "dialect") {
		return nil, p.failAt(p.tok, `a dialect file starts with dialect(name = "..."), found %s`, p.tok.describe())
	}
	if err := p.header(f); err != nil {
		return nil, err
	}
	var err error
	if f.Decls, f.More, err = p.statements(&f.Classes); err != nil {
		return nil, err
	}
	if p.tok.kind != tokEOF {
		return nil, p.unexpected("a statement")
	}
	return f, nil
}

// settings are the arguments of dialect(...).
var settings = []string{"format", "name", "extends", "files", "implementation", "syntax", "load_suffix", "root_files", "load_functions", "format_style"}

// header reads dialect(...). It stops at a newer format before it looks at what
// that format may have added.
func (p *parser) header(f *File) error {
	start := p.tok
	f.line = start.line
	if err := p.advance(); err != nil {
		return err
	}
	if err := p.op("("); err != nil {
		return err
	}
	seen := map[string]bool{}
	for !p.at(tokOp, ")") {
		key, err := p.name("the name of a setting")
		if err != nil {
			return err
		}
		if seen[key.text] {
			return p.failAt(key, "%s is set twice", key.text)
		}
		if !slices.Contains(settings, key.text) {
			// This comes before the value, which can have a form that is new too.
			return p.failAt(key, "unknown setting %q (known: %s%s)", shorten(key.text), strings.Join(settings, ", "), update)
		}
		if err := p.op("="); err != nil {
			return err
		}
		switch key.text {
		case "format":
			if len(seen) > 0 {
				return p.failAt(key, "format must be the first setting")
			}
			err = p.format()
		case "name":
			if f.Name, err = p.text(); err == nil && !validName(f.Name) {
				err = p.failAt(key, "the name %q must be lower case letters, digits, %q and %q, and start with a letter", f.Name, "-", "_")
			}
		case "extends":
			f.Extends, err = p.text()
		case "files":
			err = p.texts(func(item token) error {
				if msg := checkFilePattern(item.value); msg != "" {
					return p.failAt(item, "file pattern %q: %s", shorten(item.value), msg)
				}
				if len(f.Patterns) == maxPatterns {
					return p.failAt(item, "more than %d file patterns", maxPatterns)
				}
				f.Patterns = append(f.Patterns, Pattern{item.value, item.line, item.col})
				return nil
			})
		case "syntax":
			err = p.texts(func(item token) error {
				if !slices.Contains(optionNames, item.value) {
					return p.failAt(item, "unknown syntax %q (known: %s%s)", shorten(item.value), strings.Join(optionNames, ", "), update)
				}
				if slices.ContainsFunc(f.Syntax, func(o Option) bool {
					return o.Name == "set" && item.value == noSet || o.Name == noSet && item.value == "set"
				}) {
					return p.failAt(item, "syntax has both %q and %q", "set", noSet)
				}
				f.Syntax = append(f.Syntax, Option{item.value, item.line, item.col})
				return nil
			})
		case "implementation":
			f.implementationLine = p.tok.line
			value := p.tok
			if f.Implementation, err = p.text(); err == nil {
				if _, ok := findImplementation(f.Implementation); !ok {
					err = p.failAt(value, "unknown implementation %q (known: %s%s)", shorten(f.Implementation), implementationNames(), update)
				}
			}
		case "load_suffix":
			value := p.tok
			if f.LoadSuffix, err = p.text(); err == nil {
				if msg := checkLoadSuffix(f.LoadSuffix); msg != "" {
					err = p.failAt(value, "load_suffix %q: %s", shorten(f.LoadSuffix), msg)
				}
			}
		case "root_files":
			err = p.texts(func(item token) error {
				if msg := checkRootFile(item.value); msg != "" {
					return p.failAt(item, "root file %q: %s", shorten(item.value), msg)
				}
				if len(f.RootFiles) == maxRootFiles {
					return p.failAt(item, "more than %d root files", maxRootFiles)
				}
				f.RootFiles = append(f.RootFiles, item.value)
				return nil
			})
		case "load_functions":
			err = p.texts(func(item token) error {
				if !isIdentifier(item.value) {
					return p.failAt(item, "load function %q: it must be the name of a global function", shorten(item.value))
				}
				if len(f.LoadFunctions) == maxLoadFunctions {
					return p.failAt(item, "more than %d load functions", maxLoadFunctions)
				}
				f.LoadFunctions = append(f.LoadFunctions, item.value)
				return nil
			})
		case "format_style":
			value := p.tok
			if f.FormatStyle, err = p.text(); err == nil {
				if _, ok := formatstyle.Find(f.FormatStyle); !ok {
					err = p.failAt(value, "unknown format_style %q (known: %s%s)", shorten(f.FormatStyle), strings.Join(formatstyle.Names(), ", "), update)
				}
			}
		}
		if err != nil {
			return err
		}
		seen[key.text] = true
		if !p.at(tokOp, ",") {
			break
		}
		if err := p.advance(); err != nil {
			return err
		}
	}
	if err := p.op(")"); err != nil {
		return err
	}
	if !seen["name"] {
		return p.failAt(start, `dialect() needs a name, such as name = "mytool"`)
	}
	if f.Extends == "" {
		f.Extends = Base
	}
	return p.endLine()
}

func (p *parser) format() error {
	t := p.tok
	if t.kind != tokNumber || strings.Trim(t.text, "0123456789") != "" || t.text[0] == '0' {
		return p.unexpected("the number of the format, such as 1")
	}
	if t.text != "1" {
		return p.failAt(t, "the file has format %s and this version of Sky reads format %d: the file needs a newer Sky, so update Sky", shorten(t.text), Format)
	}
	return p.advance()
}

func (p *parser) text() (string, error) {
	if p.tok.kind != tokString {
		return "", p.unexpected("a string")
	}
	value := p.tok.value
	return value, p.advance()
}

// texts reads a list of different strings and gives each one to add.
func (p *parser) texts(add func(token) error) error {
	if err := p.op("["); err != nil {
		return err
	}
	seen := map[string]bool{}
	for !p.at(tokOp, "]") {
		item := p.tok
		value, err := p.text()
		if err != nil {
			return err
		}
		if seen[value] {
			return p.failAt(item, "%q is listed twice", shorten(value))
		}
		seen[value] = true
		if err := add(item); err != nil {
			return err
		}
		if !p.at(tokOp, ",") {
			break
		}
		if err := p.advance(); err != nil {
			return err
		}
	}
	return p.op("]")
}

// statements reads declarations up to the end of the block. More is true if one of
// them is "...". Classes are nil inside a class, which cannot contain another.
func (p *parser) statements(classes *[]Class) (decls []Decl, more bool, err error) {
	// A class and a value can have the same name.
	names, classNames := map[string]int{}, map[string]int{}
	add := func(seen map[string]int, name string, at token) error {
		if line, ok := seen[name]; ok {
			return p.failAt(at, "%s is already described in line %d", shorten(name), line)
		}
		if p.decls++; p.decls > maxDecls {
			return p.failAt(at, "the file describes more than %d names", maxDecls)
		}
		seen[name] = at.line
		return nil
	}
	documentable := false // the last statement was name: type
	for p.tok.kind != tokEOF && p.tok.kind != tokDedent {
		start := p.tok
		if p.at(tokName, "class") {
			if classes == nil {
				return nil, false, p.failAt(start, "a class cannot contain another: describe it at the top level, and write name: Class here")
			}
			c, err := p.classDef()
			if err == nil {
				err = add(classNames, c.Name, start)
			}
			if err != nil {
				return nil, false, err
			}
			*classes = append(*classes, c)
			documentable = false
			continue
		}
		var d Decl
		switch {
		case p.at(tokOp, "..."), start.kind == tokString && documentable:
			if start.kind == tokString {
				decls[len(decls)-1].Doc = cleanDoc(start.value)
			} else {
				more = true
			}
			documentable = false
			if err := p.advance(); err != nil {
				return nil, false, err
			}
			if err := p.endLine(); err != nil {
				return nil, false, err
			}
			continue
		case p.at(tokName, "def"):
			d, err = p.function()
		case start.kind == tokName && !slices.Contains(keywords, start.text):
			d, err = p.value()
		case start.kind == tokIndent:
			err = p.failAt(start, "this line is indented, but the line above does not start a block")
		case p.at(tokName, "import"), p.at(tokName, "from"):
			err = p.failAt(start, "leave out %q: a dialect file needs no imports, because Sky knows the types", start.text)
		case p.at(tokOp, "@"):
			err = p.decorator()
		case p.at(tokName, "pass"):
			err = p.pass()
		default:
			err = p.failAt(start, `a dialect file only describes names: expected "def", "class", "name: type" or "...", found %s`, start.describe())
		}
		if line := names[d.Name]; err == nil && line > 0 && d.Kind == Function {
			err = p.failAt(start, "%s is already described in line %d: describe a function once, with a type such as int | str where it varies", shorten(d.Name), line)
		} else if err == nil {
			err = add(names, d.Name, start)
		}
		if err != nil {
			return nil, false, err
		}
		documentable = d.Kind == Value
		decls = append(decls, d)
	}
	return decls, more, nil
}

// decorator returns the error for a decorator, which says what to write instead.
func (p *parser) decorator() error {
	at, name := p.tok, ""
	for p.at(tokOp, "@") || p.at(tokOp, ".") || p.tok.kind == tokName {
		if p.tok.kind == tokName {
			name = p.tok.text
		}
		if err := p.advance(); err != nil {
			return err
		}
	}
	switch name {
	case "":
		return p.failAt(at, "a dialect file has no decorators")
	case "overload":
		return p.failAt(at, "leave out @overload and describe the function once, with a type such as int | str where it varies")
	case "property":
		return p.failAt(at, "write a property as a value, such as size: int, without @property and def")
	}
	return p.failAt(at, "leave out @%s: a dialect file has no decorators", shorten(name))
}

func (p *parser) pass() error { return p.failAt(p.tok, `write "..." and not "pass"`) }

// value reads name: type.
func (p *parser) value() (Decl, error) {
	t, err := p.name("a name")
	if err != nil {
		return Decl{}, err
	}
	if !p.at(tokOp, ":") {
		return Decl{}, p.failAt(t, "expected %s: type, but %s follows the name", shorten(t.text), p.tok.describe())
	}
	if err := p.advance(); err != nil {
		return Decl{}, err
	}
	d := Decl{Kind: Value, Name: t.text}
	var b strings.Builder
	if err := p.valueType(&b, &d.types); err != nil {
		return d, err
	}
	d.Type = b.String()
	return d, p.endLine()
}

// valueType reads the type of a value. Members are looked up through it, so unlike the
// types of parameters it is checked: names collects those that must be types.
func (p *parser) valueType(b *strings.Builder, names *[]token) error {
	for {
		t := p.tok
		switch {
		case t.kind == tokString:
			return p.failAt(t, "write the type without quotes: classes can come in any order")
		case t.kind != tokName:
			return p.unexpected("a type")
		case t.text != "None":
			if _, err := p.name("a type"); err != nil {
				return err
			}
			*names = append(*names, t)
			p.refer(t.text)
		default:
			if err := p.advance(); err != nil {
				return err
			}
		}
		b.WriteString(t.text)
		if p.at(tokOp, ".") {
			return p.failAt(p.tok, "a type is a single name, such as Any and not typing.Any")
		}
		if p.at(tokOp, "[") {
			if err := p.typeArguments(b, names); err != nil {
				return err
			}
		}
		if !p.at(tokOp, "|") {
			return nil
		}
		b.WriteString(" | ")
		if err := p.advance(); err != nil {
			return err
		}
	}
}

// typeArguments reads the list after list, dict or Callable, whose first argument is
// itself a list or "...".
func (p *parser) typeArguments(b *strings.Builder, names *[]token) error {
	if err := p.op("["); err != nil {
		return err
	}
	b.WriteString("[")
	for n := 0; !p.at(tokOp, "]"); n++ {
		if n > 0 {
			b.WriteString(", ")
		}
		var err error
		switch {
		case p.at(tokOp, "..."):
			b.WriteString("...")
			err = p.advance()
		case p.at(tokOp, "["):
			err = p.typeArguments(b, names)
		default:
			err = p.valueType(b, names)
		}
		if err != nil {
			return err
		}
		if !p.at(tokOp, ",") {
			break
		}
		if err := p.advance(); err != nil {
			return err
		}
	}
	if !p.at(tokOp, "]") {
		return p.unexpected(`"," or "]"`)
	}
	b.WriteString("]")
	return p.advance()
}

// refer notes that the file uses a type. A class does not count its own name.
func (p *parser) refer(name string) {
	if name != p.class {
		p.refs[name] = true
	}
}

// classDef reads a class, which describes a type and no global name.
func (p *parser) classDef() (Class, error) {
	if err := p.advance(); err != nil {
		return Class{}, err
	}
	t, err := p.name("the name of a class")
	if err != nil {
		return Class{}, err
	}
	c := Class{Name: t.text, line: t.line, col: t.col}
	if slices.Contains(CoreTypes, c.Name) {
		return c, p.failAt(t, "%s is already a type of Starlark", c.Name)
	}
	if p.at(tokOp, "(") {
		return c, p.failAt(p.tok, `a class cannot have a base class: list the inherited members too, or add "..."`)
	}
	p.class = c.Name
	defer func() { p.class = "" }()
	if err := p.op(":"); err != nil {
		return c, err
	}
	empty := p.failAt(t, `class %s has no members: write "..." if you do not know them`, shorten(c.Name))
	if p.tok.kind != tokNewline {
		c.Doc, c.More, err = p.shortBody()
		if err == nil && !c.More {
			err = empty
		}
		return c, err
	}
	if err := p.openBlock(); err != nil {
		return c, err
	}
	if p.tok.kind == tokString {
		c.Doc = cleanDoc(p.tok.value)
		if err := p.advance(); err != nil {
			return c, err
		}
		if err := p.endLine(); err != nil {
			return c, err
		}
	}
	if c.Members, c.More, err = p.statements(nil); err != nil {
		return c, err
	}
	if len(c.Members) == 0 && !c.More {
		return c, empty
	}
	return c, p.closeBlock()
}

func (p *parser) openBlock() error {
	if err := p.advance(); err != nil { // the end of the line
		return err
	}
	if p.tok.kind != tokIndent {
		return p.unexpected("an indented line")
	}
	return p.advance()
}

func (p *parser) closeBlock() error {
	if p.tok.kind != tokDedent {
		return p.unexpected("the end of the block")
	}
	return p.advance()
}

// shortBody reads a docstring or "..." after a colon.
func (p *parser) shortBody() (doc string, dots bool, err error) {
	switch {
	case p.tok.kind == tokString:
		doc = cleanDoc(p.tok.value)
	case p.at(tokOp, "..."):
		dots = true
	case p.at(tokName, "pass"):
		return "", false, p.pass()
	default:
		return "", false, p.unexpected(`a docstring or "..."`)
	}
	if err := p.advance(); err != nil {
		return "", false, err
	}
	return doc, dots, p.endLine()
}

// function reads a def with a docstring, "..." or both as its body.
func (p *parser) function() (Decl, error) {
	if err := p.advance(); err != nil {
		return Decl{}, err
	}
	t, err := p.name("the name of a function")
	if err != nil {
		return Decl{}, err
	}
	if t.text == "__init__" && p.class != "" {
		return Decl{}, p.failAt(t, "describe how to create a %s as a function beside the class: def %[1]s(...) -> %[1]s: ...", p.class)
	}
	d := Decl{Kind: Function, Name: t.text}
	if d.Params, err = p.params(); err != nil {
		return d, err
	}
	if p.at(tokOp, "->") {
		if err := p.advance(); err != nil {
			return d, err
		}
		if d.Type, err = p.expression(true); err != nil {
			return d, err
		}
	}
	if err := p.op(":"); err != nil {
		return d, err
	}
	if p.tok.kind != tokNewline {
		d.Doc, _, err = p.shortBody()
		return d, err
	}
	if err := p.openBlock(); err != nil {
		return d, err
	}
	if p.tok.kind != tokString && !p.at(tokOp, "...") && !p.at(tokName, "pass") {
		return d, p.failAt(p.tok, `a function has only a docstring or "...", because Sky never runs the file; found %s`, p.tok.describe())
	}
	if d.Doc, _, err = p.shortBody(); err != nil {
		return d, err
	}
	if d.Doc != "" && (p.at(tokOp, "...") || p.at(tokName, "pass")) {
		if _, _, err := p.shortBody(); err != nil {
			return d, err
		}
	}
	if p.tok.kind != tokDedent {
		return d, p.failAt(p.tok, `a function has only a docstring or "...", because Sky never runs the file; found %s`, p.tok.describe())
	}
	return d, p.closeBlock()
}

// params reads a list of parameters. In a class a first parameter self is left out,
// because Python stubs have it and no caller passes it.
func (p *parser) params() ([]Param, error) {
	if err := p.op("("); err != nil {
		return nil, err
	}
	var params []Param
	seen := map[string]bool{}
	var self, slash, star, kwargs, optional bool
	for !p.at(tokOp, ")") {
		start := p.tok
		if kwargs {
			return nil, p.failAt(start, "no parameter can follow **%s", shorten(params[len(params)-1].Name))
		}
		if p.at(tokOp, "/") {
			switch {
			case slash:
				return nil, p.failAt(start, `only one "/" is allowed`)
			case star:
				return nil, p.failAt(start, `"/" must come before "*"`)
			case len(params) == 0 && !self:
				return nil, p.failAt(start, `"/" needs a parameter before it`)
			}
			slash = true
			for i := range params {
				params[i].PositionalOnly = true
			}
			if err := p.advance(); err != nil {
				return nil, err
			}
			if !p.at(tokOp, ",") {
				break
			}
			if err := p.advance(); err != nil {
				return nil, err
			}
			continue
		}
		param := Param{KeywordOnly: star}
		if p.at(tokOp, "*") || p.at(tokOp, "**") {
			param = Param{Variadic: start.text == "*", KWArgs: start.text == "**"}
			if param.Variadic && star {
				return nil, p.failAt(start, `only one "*" is allowed`)
			}
			star, kwargs = true, param.KWArgs
			if err := p.advance(); err != nil {
				return nil, err
			}
			if param.Variadic && p.at(tokOp, ",") {
				// The parameters after a bare star are passed by name.
				if err := p.advance(); err != nil {
					return nil, err
				}
				if p.tok.kind != tokName {
					return nil, p.unexpected(`a parameter after "*"`)
				}
				continue
			}
		}
		t, err := p.name("the name of a parameter")
		if err != nil {
			return nil, err
		}
		param.Name = t.text
		if seen[t.text] {
			return nil, p.failAt(t, "parameter %s is listed twice", shorten(t.text))
		}
		seen[t.text] = true
		if p.at(tokOp, ":") {
			if err := p.advance(); err != nil {
				return nil, err
			}
			if param.Type, err = p.expression(true); err != nil {
				return nil, err
			}
		}
		switch {
		case param.Variadic || param.KWArgs:
		case p.at(tokOp, "="):
			if err := p.advance(); err != nil {
				return nil, err
			}
			if param.Default, err = p.expression(false); err != nil {
				return nil, err
			}
			optional = true
		case optional && !star:
			return nil, p.failAt(t, "parameter %s needs a default, because one before it has one", shorten(t.text))
		default:
			param.Required = true
		}
		if p.class != "" && len(seen) == 1 && param.Required && !star && t.text == "self" {
			self = true
		} else {
			params = append(params, param)
		}
		if !p.at(tokOp, ",") {
			break
		}
		if err := p.advance(); err != nil {
			return nil, err
		}
	}
	if !p.at(tokOp, ")") {
		return nil, p.unexpected(`"," or ")"`)
	}
	return params, p.advance()
}

// expression reads a type or a default value and returns its text on one line. The
// text is only shown, so nothing is looked up or computed. The names in a type count
// as uses of classes.
func (p *parser) expression(isType bool) (string, error) {
	var b strings.Builder
	err := p.binary(&b, isType)
	return b.String(), err
}

func (p *parser) binary(b *strings.Builder, isType bool) error {
	for {
		for p.at(tokOp, "-") || p.at(tokOp, "+") {
			b.WriteString(p.tok.text)
			if err := p.advance(); err != nil {
				return err
			}
		}
		if err := p.operand(b, isType); err != nil {
			return err
		}
		if p.tok.kind != tokOp || !slices.Contains([]string{"|", "+", "-", "*", "/", "//"}, p.tok.text) {
			return nil
		}
		b.WriteString(" " + p.tok.text + " ")
		if err := p.advance(); err != nil {
			return err
		}
	}
}

func (p *parser) operand(b *strings.Builder, isType bool) error {
	t := p.tok
	if isType && t.kind == tokName {
		p.refer(t.text)
	} else if isType && t.kind == tokString {
		p.refer(t.value) // a type can be in quotes
	}
	switch {
	case t.kind == tokName:
		if slices.Contains(keywords, t.text) && !slices.Contains([]string{"None", "True", "False"}, t.text) {
			return p.failAt(t, `only simple values and types are allowed here, not %q (write "..." for a default that is hard to express)`, t.text)
		}
		fallthrough
	case t.kind == tokNumber:
		b.WriteString(t.text)
		if err := p.advance(); err != nil {
			return err
		}
	case t.kind == tokString:
		text := t.text
		if strings.ContainsAny(text, "\n\r") {
			text = strings.Join(strings.Fields(text), " ")
		}
		b.WriteString(text)
		if err := p.advance(); err != nil {
			return err
		}
	case p.at(tokOp, "..."):
		b.WriteString("...")
		return p.advance()
	case p.at(tokOp, "("), p.at(tokOp, "["), p.at(tokOp, "{"):
		if err := p.group(b, isType); err != nil {
			return err
		}
	default:
		return p.unexpected("a type or a value")
	}
	for {
		switch {
		case p.at(tokOp, "."):
			if err := p.advance(); err != nil {
				return err
			}
			if p.tok.kind != tokName {
				return p.unexpected("a name")
			}
			b.WriteString("." + p.tok.text)
			if err := p.advance(); err != nil {
				return err
			}
		case p.at(tokOp, "("), p.at(tokOp, "["):
			if err := p.group(b, isType); err != nil {
				return err
			}
		default:
			return nil
		}
	}
}

// group reads the values between two brackets.
func (p *parser) group(b *strings.Builder, isType bool) error {
	open := p.tok.text
	closing := map[string]string{"(": ")", "[": "]", "{": "}"}[open]
	b.WriteString(open)
	if err := p.advance(); err != nil {
		return err
	}
	for n := 0; !p.at(tokOp, closing); n++ {
		if err := p.binary(b, isType); err != nil {
			return err
		}
		if open == "{" && p.at(tokOp, ":") || open == "(" && p.at(tokOp, "=") {
			b.WriteString(map[string]string{":": ": ", "=": "="}[p.tok.text])
			if err := p.advance(); err != nil {
				return err
			}
			if err := p.binary(b, isType); err != nil {
				return err
			}
		}
		if !p.at(tokOp, ",") {
			break
		}
		if err := p.advance(); err != nil {
			return err
		}
		switch {
		case !p.at(tokOp, closing):
			b.WriteString(", ")
		case open == "(" && n == 0:
			b.WriteString(",") // a tuple with one item
		}
	}
	if !p.at(tokOp, closing) {
		return p.unexpected(fmt.Sprintf(`"," or %q`, closing))
	}
	b.WriteString(closing)
	return p.advance()
}

// shorten makes a text of the file fit into a message.
func shorten(text string) string {
	if len(text) > 100 {
		return strings.ToValidUTF8(text[:100], "") + "..."
	}
	return text
}

// cleanDoc removes the indentation of a docstring, as Python does.
func cleanDoc(text string) string {
	lines := strings.Split(text, "\n")
	indent := -1
	for _, line := range lines[1:] {
		if trimmed := strings.TrimLeft(line, " \t"); trimmed != "" && (indent < 0 || len(line)-len(trimmed) < indent) {
			indent = len(line) - len(trimmed)
		}
	}
	for i, line := range lines {
		if i == 0 {
			line = strings.TrimLeft(line, " \t")
		} else {
			line = line[min(max(indent, 0), len(line)):]
		}
		lines[i] = strings.TrimRight(line, " \t")
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}
