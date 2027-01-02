package dialectfile

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/formatstyle"
)

const (
	// maxFiles is the limit for the dialects of a project.
	maxFiles = 32

	// maxExtends is the limit for dialects that extend each other.
	maxExtends = 8
)

// Set holds the dialects of a project. The zero value and nil have none.
type Set struct {
	files    []*File // in the order of the project
	resolved map[string]*Dialect
	warnings []string
}

// Dialect is a dialect with everything that it gets from those it extends. Callers
// treat it as read-only.
type Dialect struct {
	Implementation Implementation
	Names          []Name
	More           bool // the host has names that Names does not list
	Syntax         []string
	NoSet          bool     // the host has no function set
	LoadSuffix     string   // optional suffix appended to load() paths that lack it
	RootFiles      []string // files that mark the directory that "//" means
	LoadFunctions  []string // functions whose first argument is a path as in load()
}

// Name is a global name, or a member of a class.
type Name struct {
	Decl
	Of *Type // the type of a value, if a class describes it
}

// Type is a class with the types of its members, which can lead back to the class.
type Type struct {
	Name  string
	Doc   string
	Names []Name
	More  bool
}

// NewSet checks the dialects against each other. The reserved names belong to the
// dialects that Sky has built in.
func NewSet(files []*File, reserved []string) (*Set, error) {
	if len(files) > maxFiles {
		return nil, fmt.Errorf("more than %d dialect files", maxFiles)
	}
	s := &Set{files: files, resolved: map[string]*Dialect{}}
	byName := map[string]*File{}
	owner := map[string]*File{}
	for _, f := range files {
		if slices.Contains(reserved, f.Name) {
			return nil, f.errorf("the name %q belongs to a dialect that is part of Sky", f.Name)
		}
		if other := byName[f.Name]; other != nil {
			return nil, f.errorf("dialect %q is already described in %s", f.Name, other.Path)
		}
		byName[f.Name] = f
		for _, pattern := range f.Patterns {
			if other := owner[pattern.Text]; other != nil {
				return nil, f.errorf("file pattern %q already belongs to dialect %q", pattern.Text, other.Name)
			}
			owner[pattern.Text] = f
		}
	}
	types := map[*File]map[string]*Type{}
	used := map[*File]map[string]bool{}
	for _, f := range files {
		chain, err := extends(f, byName, reserved)
		if err != nil {
			return nil, err
		}
		if s.resolved[f.Name], err = resolve(chain, types); err != nil {
			return nil, err
		}
		for _, base := range chain {
			if used[base] == nil {
				used[base] = map[string]bool{}
			}
			maps.Copy(used[base], f.refs)
		}
	}
	for _, f := range files {
		for _, c := range f.Classes {
			if !used[f][c.Name] {
				s.warnings = append(s.warnings, (&Error{File: f.Path, Line: c.line, Col: c.col, Msg: fmt.Sprintf(
					"class %s is a type that nothing uses. For a global name, add a line such as %s: %[1]s", c.Name, strings.ToLower(c.Name))}).Error())
			}
		}
	}
	return s, nil
}

// Unchecked returns a set that only knows the names of the dialects, their file
// patterns and their style, for dialects that NewSet refuses.
func Unchecked(files []*File) *Set { return &Set{files: files} }

// Warnings returns what is probably a mistake but does not stop Sky.
func (s *Set) Warnings() []string {
	if s == nil {
		return nil
	}
	return s.warnings
}

// At returns a message about a pattern of the file, with its position.
func (f *File) At(p Pattern, format string, args ...any) string {
	return (&Error{File: f.Path, Line: p.line, Col: p.col, Msg: fmt.Sprintf(format, args...)}).Error()
}

func (f *File) errorf(format string, args ...any) error {
	return &Error{File: f.Path, Line: f.line, Col: 1, Msg: fmt.Sprintf(format, args...)}
}

// extends returns a dialect and those that it extends, the nearest first.
func extends(f *File, byName map[string]*File, reserved []string) ([]*File, error) {
	chain := []*File{f}
	for last := f; last.Extends != Base; {
		next := byName[last.Extends]
		if next == nil {
			if slices.Contains(reserved, last.Extends) {
				return nil, last.errorf("a dialect file cannot extend %q, only %q or another dialect file", last.Extends, Base)
			}
			return nil, last.errorf("extends %q, which no dialect file describes (known: %s)", shorten(last.Extends),
				strings.Join(append([]string{Base}, slices.Sorted(maps.Keys(byName))...), ", "))
		}
		if slices.Contains(chain, next) {
			return nil, f.errorf("dialect %q extends itself through %q", next.Name, last.Name)
		}
		if len(chain) == maxExtends {
			return nil, f.errorf("more than %d dialects extend each other", maxExtends)
		}
		chain = append(chain, next)
		last = next
	}
	return chain, nil
}

// resolve puts the names of a dialect over those of the dialects that it extends. A
// name replaces the inherited one. Types holds the classes that each file can use, and
// resolve adds those of the chain.
func resolve(chain []*File, types map[*File]map[string]*Type) (*Dialect, error) {
	im, err := resolveImplementation(chain)
	if err != nil {
		return nil, err
	}
	var inherited map[string]*Type
	for _, f := range slices.Backward(chain) {
		if types[f] == nil {
			if types[f], err = f.resolveClasses(inherited); err != nil {
				return nil, err
			}
		}
		inherited = types[f]
	}
	r := &Dialect{Implementation: im}
	seen := map[string]bool{}
	for _, f := range chain {
		names, err := f.resolveNames(f.Decls, types[f])
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			if !seen[name.Name] {
				seen[name.Name] = true
				r.Names = append(r.Names, name)
			}
		}
		for _, option := range f.Syntax {
			if slices.Contains(im.NoSyntax, option.Name) {
				return nil, &Error{File: f.Path, Line: option.line, Col: option.col, Msg: fmt.Sprintf(
					"syntax %q does not exist in the %s implementation of Starlark", option.Name, im.Name)}
			}
			r.Syntax = append(r.Syntax, option.Name)
		}
		r.More = r.More || f.More
		if r.LoadSuffix == "" && f.LoadSuffix != "" {
			r.LoadSuffix = f.LoadSuffix
		}
		if len(r.RootFiles) == 0 {
			r.RootFiles = f.RootFiles
		}
		if len(r.LoadFunctions) == 0 {
			r.LoadFunctions = f.LoadFunctions
		}
	}
	// The nearest dialect that says something about set decides.
	i := slices.IndexFunc(r.Syntax, func(o string) bool { return o == "set" || o == noSet })
	r.NoSet = i >= 0 && r.Syntax[i] == noSet
	return r, nil
}

// resolveClasses returns the types that the file can use: its own classes and the
// inherited ones that it does not describe again.
func (f *File) resolveClasses(inherited map[string]*Type) (map[string]*Type, error) {
	types := make(map[string]*Type, len(inherited)+len(f.Classes))
	maps.Copy(types, inherited)
	for _, c := range f.Classes {
		types[c.Name] = &Type{Name: c.Name, Doc: c.Doc, More: c.More}
	}
	for _, c := range f.Classes {
		names, err := f.resolveNames(c.Members, types)
		if err != nil {
			return nil, err
		}
		types[c.Name].Names = names
	}
	return types, nil
}

func unknownType(name string) string {
	advice := fmt.Sprintf("describe it with class %s, or write Any (known without a class: %s)", shorten(name), strings.Join(CoreTypes, ", "))
	switch lower := strings.ToLower(name); {
	case name == "Optional":
		advice = "write str | None and not Optional[str]"
	case name == "Union":
		advice = "write int | str and not Union[int, str]"
	case name == "Mapping":
		advice = "write dict[str, int] and not Mapping[str, int]"
	case name == "object":
		advice = "write Any, or describe a class if it has members"
	case slices.Contains(CoreTypes, lower): // List, Dict and others from typing
		advice = "write " + lower
	}
	return fmt.Sprintf("unknown type %s: %s", shorten(name), advice)
}

func (f *File) resolveNames(decls []Decl, types map[string]*Type) ([]Name, error) {
	names := make([]Name, len(decls))
	for i, d := range decls {
		for _, t := range d.types {
			if types[t.text] == nil && !slices.Contains(CoreTypes, t.text) {
				return nil, &Error{File: f.Path, Line: t.line, Col: t.col, Msg: unknownType(t.text)}
			}
		}
		names[i].Decl = d
		if d.Kind == Value {
			names[i].Of = types[d.Type]
		}
	}
	return names, nil
}

// resolveImplementation returns the interpreter of the last dialect of the chain. The
// others inherit it: the same host cannot run on another one.
func resolveImplementation(chain []*File) (Implementation, error) {
	root := chain[len(chain)-1]
	im := implementations[0]
	if root.Implementation != "" {
		im, _ = findImplementation(root.Implementation)
	}
	for _, f := range chain {
		if f.Implementation != "" && f.Implementation != im.Name {
			return im, &Error{File: f.Path, Line: f.implementationLine, Col: 1, Msg: fmt.Sprintf(
				"implementation %q differs from %q, which dialect %q has", f.Implementation, im.Name, root.Name)}
		}
	}
	return im, nil
}

// Dialect returns a dialect of the set, or nil.
func (s *Set) Dialect(name string) *Dialect {
	if s == nil {
		return nil
	}
	return s.resolved[name]
}

// Style returns the style of a dialect or, if it has none, of the nearest one that it
// extends. It works for an Unchecked set too: a mistake in the names of a dialect must
// not change how its files are formatted.
func (s *Set) Style(dialect string) formatstyle.Style {
	for range maxExtends {
		f := s.File(dialect)
		if f == nil || dialect == Base { // an Unchecked set can have a file with that name
			break
		}
		if f.FormatStyle != "" {
			style, _ := formatstyle.Find(f.FormatStyle) // Read checked the name
			return style
		}
		dialect = f.Extends
	}
	return formatstyle.Style{}
}

// Files returns the files of the set, in the order of the project.
func (s *Set) Files() []*File {
	if s == nil {
		return nil
	}
	return s.files
}

// Names returns the names of the dialects, in the order of the project.
func (s *Set) Names() []string {
	if s == nil {
		return nil
	}
	names := make([]string, len(s.files))
	for i, f := range s.files {
		names[i] = f.Name
	}
	return names
}

// ForFile returns the dialect that claims files with this name, or "". The first
// one wins.
func (s *Set) ForFile(base string) string {
	if s == nil {
		return ""
	}
	for _, f := range s.files {
		if f.Matches(base) {
			return f.Name
		}
	}
	return ""
}

// File returns the file that describes a dialect, or nil.
func (s *Set) File(dialect string) *File {
	for _, f := range s.Files() {
		if f.Name == dialect {
			return f
		}
	}
	return nil
}
