// Package docgen extracts documentation from Starlark files.
//
// It parses Starlark source files and extracts docstrings from
// functions, following Python-style conventions (first string
// literal in function body).
package docgen

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/annotation"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/source"
)

// ModuleDoc represents documentation for a Starlark module (file).
type ModuleDoc struct {
	// File is the source file path.
	File string

	// Docstring is the module-level docstring (if any).
	Docstring string

	// Functions contains documentation for all functions.
	Functions []FunctionDoc

	// Globals contains documentation for global variables.
	Globals []GlobalDoc
}

// FunctionDoc represents documentation for a single function.
type FunctionDoc struct {
	// Name is the function name.
	Name string

	// Docstring is the raw docstring.
	Docstring string

	// Parsed contains the parsed docstring sections.
	Parsed *ParsedDocstring

	// Params contains the function parameters.
	Params []ParamDoc

	// Line is the line number where the function is defined.
	Line int

	// IsPrivate indicates if the function name starts with _.
	IsPrivate bool

	// TypeParams and ReturnType are annotations as the source writes them, such
	// as "[T]" and "list[T]". Annotations are an extension, not in the Starlark
	// spec, so these fields are left out of JSON without one.
	TypeParams string `json:",omitempty"`
	ReturnType string `json:",omitempty"`
}

// ParamDoc represents a function parameter.
type ParamDoc struct {
	// Name is the parameter name.
	Name string

	// Default is the default value (if any), as source text.
	Default string

	// HasDefault indicates if the parameter has a default value.
	HasDefault bool

	// Type is the type annotation, an extension, if the parameter has one.
	Type string `json:",omitempty"`
}

// GlobalDoc represents a global variable assignment.
type GlobalDoc struct {
	// Name is the variable name.
	Name string

	// Value is the assigned value as source text (truncated if long).
	Value string

	// Target is the left side of an unpacking assignment whose values cannot be
	// matched to names one by one, so that Target = Value. It is empty when
	// Value belongs to Name alone.
	Target string `json:",omitempty"`

	// Type is the type annotation, an extension, if the variable has one.
	Type string `json:",omitempty"`

	// Line is the line number.
	Line int

	// IsPrivate indicates if the name starts with _.
	IsPrivate bool
}

// Options configures the documentation extraction.
type Options struct {
	// IncludePrivate includes private symbols (starting with _).
	IncludePrivate bool

	// Types says which type annotations the file may have, which its dialect
	// decides. They are an extension, not in the Starlark spec. The zero value
	// is standard Starlark, which has none.
	Types builtins.TypeSyntax
}

// DefaultOptions returns sensible defaults.
func DefaultOptions() Options {
	return Options{
		IncludePrivate: false,
	}
}

// ExtractFile extracts documentation from a Starlark file.
func ExtractFile(filename string, src []byte, opts Options) (*ModuleDoc, error) {
	f, written, err := parse(filename, source.WithoutBOM(src), opts.Types)
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", filename, err)
	}

	doc := &ModuleDoc{
		File: filename,
		// Non-nil so empty lists encode as [] in JSON, not null.
		Functions: []FunctionDoc{},
		Globals:   []GlobalDoc{},
	}

	// Extract module docstring (first statement if it's a string)
	if len(f.Stmts) > 0 {
		if docstring := extractExprDocstring(f.Stmts[0]); docstring != "" {
			doc.Docstring = docstring
		}
	}

	// Extract functions and globals
	globalIdx := make(map[string]int)
	declared := make(map[string]string) // the types of declarations
	for _, stmt := range f.Stmts {
		switch s := stmt.(type) {
		case *syntax.DefStmt:
			funcDoc := extractFunctionDoc(s, written)
			if opts.IncludePrivate || !funcDoc.IsPrivate {
				doc.Functions = append(doc.Functions, funcDoc)
			}

		case *syntax.AssignStmt:
			// Augmented assignments (x += value) are not new definitions.
			if s.Op != syntax.EQ {
				continue
			}
			start, _ := s.Span()
			typ := written.Variable(start)
			if written.Declaration(start) {
				// "x: int" has no value to document.
				for _, a := range assignments(s.LHS, s.RHS) {
					declared[a.name] = typ
				}
				continue
			}
			for _, a := range assignments(s.LHS, s.RHS) {
				// A reassignment updates the existing entry instead of
				// emitting a duplicate global.
				if i, seen := globalIdx[a.name]; seen {
					doc.Globals[i].Value = truncateValue(a.value)
					doc.Globals[i].Target = a.target
					doc.Globals[i].Type = cmp.Or(typ, doc.Globals[i].Type)
					continue
				}
				globalDoc := GlobalDoc{
					Name:      a.name,
					Value:     truncateValue(a.value),
					Target:    a.target,
					Type:      cmp.Or(typ, declared[a.name]),
					Line:      int(s.OpPos.Line),
					IsPrivate: strings.HasPrefix(a.name, "_"),
				}
				if opts.IncludePrivate || !globalDoc.IsPrivate {
					globalIdx[globalDoc.Name] = len(doc.Globals)
					doc.Globals = append(doc.Globals, globalDoc)
				}
			}
		}
	}

	// Sort functions by name; a redefined function keeps source order.
	slices.SortStableFunc(doc.Functions, func(a, b FunctionDoc) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Line, b.Line))
	})

	return doc, nil
}

// parse parses a file that may have the annotations of types.
func parse(filename string, src []byte, types builtins.TypeSyntax) (*syntax.File, annotation.Written, error) {
	rules := annotation.Buck2
	switch types {
	case builtins.NoTypes:
		f, err := syntax.Parse(filename, src, syntax.RetainComments)
		return f, annotation.Written{}, err
	case builtins.IgnoredTypes:
		rules = annotation.Bazel
	}
	f, err := annotation.Parse(syntax.LegacyFileOptions(), filename, src, syntax.RetainComments, rules)
	if err != nil {
		return nil, annotation.Written{}, err
	}
	if len(f.Invalid) > 0 {
		return nil, annotation.Written{}, f.Invalid[0]
	}
	return f.File, annotation.Read(filename, src, rules), nil
}

// assignment is one name bound by an assignment statement.
type assignment struct {
	name  string
	value syntax.Expr
	// target is set when value belongs to a whole left side, not to name.
	target string
}

// assignments returns the names bound by lhs = rhs in source order. A name in a
// tuple or list gets the matching element of rhs. When rhs is not a tuple or
// list of the same length, every name in it gets all of rhs and the left side
// as its target. Index and attribute targets bind no name.
func assignments(lhs, rhs syntax.Expr) []assignment {
	switch l := lhs.(type) {
	case *syntax.Ident:
		return []assignment{{name: l.Name, value: rhs}}
	case *syntax.ParenExpr:
		return assignments(l.X, rhs)
	}
	targets := elements(lhs)
	values := elements(rhs)
	var result []assignment
	if len(values) == len(targets) {
		for i, target := range targets {
			result = append(result, assignments(target, values[i])...)
		}
		return result
	}
	whole := exprToString(lhs)
	for _, target := range targets {
		for _, a := range assignments(target, rhs) {
			result = append(result, assignment{name: a.name, value: rhs, target: whole})
		}
	}
	return result
}

// elements returns the items of a tuple or list expression, or nil.
func elements(expr syntax.Expr) []syntax.Expr {
	switch e := expr.(type) {
	case *syntax.ParenExpr:
		return elements(e.X)
	case *syntax.TupleExpr:
		return e.List
	case *syntax.ListExpr:
		return e.List
	}
	return nil
}

// extractFunctionDoc extracts documentation from a function definition.
func extractFunctionDoc(def *syntax.DefStmt, written annotation.Written) FunctionDoc {
	doc := FunctionDoc{
		Name:      def.Name.Name,
		Line:      int(def.Def.Line),
		IsPrivate: strings.HasPrefix(def.Name.Name, "_"),
		Params:    []ParamDoc{},

		TypeParams: written.TypeParameters(def.Def),
		ReturnType: written.Result(def.Def),
	}

	// Extract parameters
	for _, param := range def.Params {
		paramDoc := extractParamDoc(param)
		if name := paramName(param); name != nil {
			paramDoc.Type = written.Parameter(name.NamePos)
		}
		doc.Params = append(doc.Params, paramDoc)
	}

	// Extract docstring (first statement in body if it's a string)
	if len(def.Body) > 0 {
		doc.Docstring = extractExprDocstring(def.Body[0])
	}

	// Parse the docstring
	if doc.Docstring != "" {
		doc.Parsed = ParseDocstring(doc.Docstring)
	}

	return doc
}

// paramName returns the name of a parameter, or nil for a bare "*".
func paramName(expr syntax.Expr) *syntax.Ident {
	switch p := expr.(type) {
	case *syntax.BinaryExpr:
		expr = p.X
	case *syntax.UnaryExpr:
		expr = p.X
	}
	name, _ := expr.(*syntax.Ident)
	return name
}

// extractParamDoc extracts parameter information.
func extractParamDoc(expr syntax.Expr) ParamDoc {
	switch p := expr.(type) {
	case *syntax.Ident:
		return ParamDoc{Name: p.Name}

	case *syntax.BinaryExpr:
		// name = default
		if p.Op == syntax.EQ {
			if ident, ok := p.X.(*syntax.Ident); ok {
				return ParamDoc{
					Name:       ident.Name,
					Default:    exprToString(p.Y),
					HasDefault: true,
				}
			}
		}

	case *syntax.UnaryExpr:
		// *args or **kwargs, or a bare * that starts keyword-only parameters.
		if p.X == nil && p.Op == syntax.STAR {
			return ParamDoc{Name: "*"}
		}
		if ident, ok := p.X.(*syntax.Ident); ok {
			prefix := ""
			if p.Op == syntax.STAR {
				prefix = "*"
			} else if p.Op == syntax.STARSTAR {
				prefix = "**"
			}
			return ParamDoc{Name: prefix + ident.Name}
		}
	}

	return ParamDoc{Name: "?"}
}

// extractExprDocstring extracts a docstring from an expression statement.
func extractExprDocstring(stmt syntax.Stmt) string {
	exprStmt, ok := stmt.(*syntax.ExprStmt)
	if !ok {
		return ""
	}

	lit, ok := exprStmt.X.(*syntax.Literal)
	if !ok || lit.Token != syntax.STRING {
		return ""
	}

	// The value is already unquoted by the parser
	if s, ok := lit.Value.(string); ok {
		return dedentDocstring(s)
	}

	return ""
}
