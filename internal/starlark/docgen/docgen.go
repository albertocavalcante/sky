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
}

// ParamDoc represents a function parameter.
type ParamDoc struct {
	// Name is the parameter name.
	Name string

	// Default is the default value (if any), as source text.
	Default string

	// HasDefault indicates if the parameter has a default value.
	HasDefault bool
}

// GlobalDoc represents a global variable assignment.
type GlobalDoc struct {
	// Name is the variable name.
	Name string

	// Value is the assigned value as source text (truncated if long).
	Value string

	// Line is the line number.
	Line int

	// IsPrivate indicates if the name starts with _.
	IsPrivate bool
}

// Options configures the documentation extraction.
type Options struct {
	// IncludePrivate includes private symbols (starting with _).
	IncludePrivate bool
}

// DefaultOptions returns sensible defaults.
func DefaultOptions() Options {
	return Options{
		IncludePrivate: false,
	}
}

// ExtractFile extracts documentation from a Starlark file.
func ExtractFile(filename string, src []byte, opts Options) (*ModuleDoc, error) {
	// Parse the file
	f, err := syntax.Parse(filename, source.WithoutBOM(src), syntax.RetainComments)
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
	for _, stmt := range f.Stmts {
		switch s := stmt.(type) {
		case *syntax.DefStmt:
			funcDoc := extractFunctionDoc(s)
			if opts.IncludePrivate || !funcDoc.IsPrivate {
				doc.Functions = append(doc.Functions, funcDoc)
			}

		case *syntax.AssignStmt:
			// Only simple assignments (x = value); augmented assignments
			// (x += value) are not new definitions.
			if ident, ok := s.LHS.(*syntax.Ident); ok && s.Op == syntax.EQ {
				// A reassignment updates the existing entry instead of
				// emitting a duplicate global.
				if i, seen := globalIdx[ident.Name]; seen {
					doc.Globals[i].Value = truncateValue(s.RHS)
					continue
				}
				globalDoc := GlobalDoc{
					Name:      ident.Name,
					Value:     truncateValue(s.RHS),
					Line:      int(s.OpPos.Line),
					IsPrivate: strings.HasPrefix(ident.Name, "_"),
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

// extractFunctionDoc extracts documentation from a function definition.
func extractFunctionDoc(def *syntax.DefStmt) FunctionDoc {
	doc := FunctionDoc{
		Name:      def.Name.Name,
		Line:      int(def.Def.Line),
		IsPrivate: strings.HasPrefix(def.Name.Name, "_"),
		Params:    []ParamDoc{},
	}

	// Extract parameters
	for _, param := range def.Params {
		paramDoc := extractParamDoc(param)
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
