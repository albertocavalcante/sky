// Package dialectfile reads files that describe a dialect of Starlark: the names
// that a host adds, the files it uses and the syntax it allows. A new host needs
// such a file and no change to Sky.
//
// The file is written like a Python stub:
//
//	dialect(name = "deploy", files = ["*.deploy"])
//
//	def service(name: str, port: int = 80):
//	    """Start a service."""
//
//	class Env:
//	    """The machine that runs the file."""
//	    region: str
//
//	env: Env
//
// A class describes a type. A namespace such as env is a value of that type.
//
// It is data. Nothing in it is run or looked up, and it cannot name another file,
// because an editor reads it from projects that nobody has checked.
//
// The package has its own small reader, because no Starlark parser that Sky links has a
// class statement. go.starlark.net stops at the keyword and at name: type, also with its
// options for types. buildtools stops there too and would add its size to skycheck. The
// CST parser goes on after an error and returns error nodes without a message.
package dialectfile

import (
	"path"
	"slices"
	"strings"
)

// Format is the version of the file format that this package reads.
const Format = 1

// Base is the dialect that others extend unless they say so: the core of Starlark.
const Base = "starlark"

// File is a dialect file as written.
type File struct {
	Path     string
	Name     string
	Extends  string // the name of a dialect, never a path
	Patterns []Pattern
	Syntax   []Option // what the host switches on
	// Implementation is the name of the interpreter, or "" if the file does not say.
	Implementation string
	// LoadSuffix is appended by the host to load() module paths that do not already end with it.
	LoadSuffix string
	// RootFiles are the names of files that mark a directory as the one that "//" means.
	RootFiles []string
	// LoadFunctions are the names of functions whose first argument is a path as in load().
	LoadFunctions []string
	// FormatStyle is the name of the formatter to match, or "" for the style of Sky.
	FormatStyle string
	Doc         string
	Decls       []Decl
	Classes     []Class
	More        bool // the host has names that the file does not list

	line               int // of the header
	implementationLine int
	refs               map[string]bool // the names in types, except a class in itself
}

// Pattern is a pattern for the names of files.
type Pattern struct {
	Text      string
	line, col int
}

// Option is an entry of the setting syntax. The names are those of the options of
// go.starlark.net (https://pkg.go.dev/go.starlark.net/syntax#FileOptions), and noSet.
// Only set is in the Starlark spec. The others are extensions, and a host has them only
// if its dialect file says so.
type Option struct {
	Name      string
	line, col int
}

// noSet says that the host has no function set. It has a word of its own, because the
// default of go.starlark.net changed: a host that does not mention set can be either.
const noSet = "no_set"

var optionNames = []string{"set", noSet, "while", "top_level_control", "global_reassign", "load_binds_globally", "recursion"}

// Kind is the kind of thing a name stands for.
type Kind int

// The kinds of declarations.
const (
	Value Kind = iota
	Function
)

// Decl describes a global name, or a member of a class.
type Decl struct {
	Kind   Kind
	Name   string
	Doc    string
	Type   string  // of a value, or what a function returns
	Params []Param // of a function

	types []token // the names in the type of a value
}

// Param is a parameter of a function.
type Param struct {
	Name     string
	Type     string
	Default  string
	Required bool
	Variadic bool // *args
	KWArgs   bool // **kwargs

	PositionalOnly bool // it comes before "/"
	KeywordOnly    bool // it comes after "*"
}

// Class describes a type. It is not a global name.
type Class struct {
	Name    string
	Doc     string
	Members []Decl
	More    bool // the type has members that are not listed

	line, col int
}

// CoreTypes are the types that a file can use without describing them.
var CoreTypes = []string{
	"Any", "Callable", "Iterable", "None", "Sequence", "bool", "bytes", "dict",
	"float", "int", "list", "range", "set", "str", "tuple",
}

// validName reports whether a dialect can have this name. A name has no "." or "/",
// so that --dialect can tell it from a path.
func validName(name string) bool {
	return name != "" && len(name) <= 64 && name[0] >= 'a' && name[0] <= 'z' &&
		strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789-_") == ""
}

// checkLoadSuffix returns what is wrong with a load_suffix value, or "".
func checkLoadSuffix(suffix string) string {
	if suffix == "" || !strings.HasPrefix(suffix, ".") || len(suffix) == 1 {
		return `it must start with "." followed by a file extension, such as ".ext"`
	}
	if len(suffix) > maxPattern {
		return "no file has such a long suffix"
	}
	if strings.ContainsAny(suffix, `/\`) {
		return "it is a file suffix, so it cannot contain a directory"
	}
	if strings.ContainsFunc(suffix, func(r rune) bool { return r < ' ' }) {
		return "it contains a control character"
	}
	return ""
}

func isIdentifier(name string) bool {
	return name != "" && (name[0] < '0' || name[0] > '9') &&
		strings.Trim(name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_") == ""
}

// checkRootFile returns what is wrong with a name in root_files, or "".
func checkRootFile(name string) string {
	switch {
	case name == "" || name == "." || name == "..":
		return "it must be the name of a file"
	case len(name) > maxPattern:
		return "no file has such a long name"
	case strings.ContainsAny(name, `/\`):
		return "it is the name of a file, so it cannot contain a directory"
	case strings.ContainsAny(name, "*?["):
		return "it is the exact name of a file and not a pattern"
	case strings.ContainsFunc(name, func(r rune) bool { return r < ' ' }):
		return "it contains a control character"
	}
	return ""
}

// checkFilePattern returns what is wrong with a pattern for file names, or "".
func checkFilePattern(pattern string) string {
	if len(pattern) > maxPattern {
		return "no file has such a long name"
	}
	if strings.ContainsAny(pattern, `/\`) {
		return "it is compared with the name of a file, so it cannot contain a directory"
	}
	if strings.ContainsFunc(pattern, func(r rune) bool { return r < ' ' }) {
		return "it contains a control character"
	}
	if _, err := path.Match(pattern, ""); err != nil {
		return "it is not a valid pattern"
	}
	if strings.Trim(withoutClasses(pattern), "*?.") == "" {
		return "it needs a part of the name, such as *.deploy"
	}
	return ""
}

// withoutClasses returns a valid pattern without its [classes]. With only a class,
// such as [a-z]*, a pattern would claim files that are not Starlark, and skyfmt -w
// would rewrite them.
func withoutClasses(pattern string) string {
	var b strings.Builder
	for {
		before, class, found := strings.Cut(pattern, "[")
		b.WriteString(before)
		if !found {
			return b.String()
		}
		_, pattern, _ = strings.Cut(class, "]")
	}
}

// Matches reports whether the dialect claims files with this name.
func (f *File) Matches(base string) bool {
	return slices.ContainsFunc(f.Patterns, func(pattern Pattern) bool {
		ok, _ := path.Match(pattern.Text, base)
		return ok
	})
}
