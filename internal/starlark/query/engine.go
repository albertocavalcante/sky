package query

import (
	"fmt"
	"regexp"

	"github.com/albertocavalcante/sky/internal/starlark/query/index"
)

// Result is the result of a query - a set of items.
type Result struct {
	Items []Item
}

// Item is a query result item (file, def, load, call, assign, etc.).
type Item struct {
	// Type is the kind of item: "file", "def", "load", "call", "assign".
	Type string

	// Name is the primary identifier (function name, variable name, file path, etc.).
	Name string

	// File is the file path where this item is located.
	File string

	// Line is the 1-based line number where this item starts.
	Line int

	// Offset tells apart items with the same name on one line.
	Offset int

	// Root is the queried root file for transitive loads. It says how the item was
	// found, not what it is, so the set operators do not compare it.
	Root string

	// Data is the original data (index.Def, index.Load, etc.).
	Data any
}

// key identifies this item in the set operators.
func (i Item) key() string {
	name := i.Name
	if i.Type == "load" {
		if load, ok := i.Data.(index.Load); ok && load.Module != "" {
			// loads() stores the written module string in Name while allloads()
			// stores the resolved label; both carry the same index.Load.
			name = load.Module
		}
	}
	return fmt.Sprintf("%s:%s:%s:%d:%d", i.Type, i.File, name, i.Line, i.Offset)
}

// Engine evaluates queries against an index.
type Engine struct {
	index       *index.Index
	loadGraph   *index.LoadGraph          // lazily built
	regexpCache map[string]*regexp.Regexp // compiled regexp cache
	warnings    []string                  // non-fatal hints gathered during evaluation
}

// Warnings returns the non-fatal hints produced by the most recent evaluation, for
// example that a query can never match. Callers decide how to show them.
func (e *Engine) Warnings() []string {
	seen := make(map[string]bool)
	var result []string
	for _, warning := range e.warnings {
		if !seen[warning] {
			seen[warning] = true
			result = append(result, warning)
		}
	}
	return result
}

// NewEngine creates a query engine with the given index.
func NewEngine(idx *index.Index) *Engine {
	return &Engine{
		index:       idx,
		regexpCache: make(map[string]*regexp.Regexp),
	}
}

// getLoadGraph returns the load graph, building it lazily if needed.
func (e *Engine) getLoadGraph() *index.LoadGraph {
	if e.loadGraph == nil {
		e.loadGraph = e.index.BuildLoadGraph()
	}
	return e.loadGraph
}

// cachedRegexp returns a compiled regexp for the given pattern, reusing
// a previously compiled instance when the same pattern is requested again.
func (e *Engine) cachedRegexp(pattern string) (*regexp.Regexp, error) {
	if re, ok := e.regexpCache[pattern]; ok {
		return re, nil
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	e.regexpCache[pattern] = re
	return re, nil
}

// Eval evaluates a query expression and returns results.
func (e *Engine) Eval(expr Expr) (*Result, error) {
	e.warnings = nil
	e.loadGraph = nil
	return e.eval(expr)
}

func (e *Engine) eval(expr Expr) (*Result, error) {
	switch ex := expr.(type) {
	case *LiteralExpr:
		return e.evalLiteral(ex)
	case *CallExpr:
		return e.evalCall(ex)
	case *StringExpr:
		// Quoting does not change a pattern. Functions taking a regex, function
		// name or module label read the string without evaluating it.
		return e.evalLiteral(&LiteralExpr{Pattern: ex.Value})
	case *BinaryExpr:
		return e.evalBinary(ex)
	default:
		return nil, fmt.Errorf("unknown expression type: %T", expr)
	}
}

// EvalString parses and evaluates a query string.
func (e *Engine) EvalString(query string) (*Result, error) {
	e.warnings = nil
	e.loadGraph = nil
	expr, err := Parse(query)
	if err != nil {
		return nil, fmt.Errorf("parse error: %w", err)
	}
	return e.eval(expr)
}

// evalLiteral evaluates a literal pattern expression.
// It returns files matching the pattern.
func (e *Engine) evalLiteral(expr *LiteralExpr) (*Result, error) {
	files := e.index.MatchFiles(expr.Pattern)
	items := make([]Item, len(files))
	for i, f := range files {
		items[i] = Item{
			Type: "file",
			Name: f.Path,
			File: f.Path,
			Line: 1,
			Data: f,
		}
	}
	return &Result{Items: items}, nil
}

// evalCall evaluates a function call expression.
func (e *Engine) evalCall(expr *CallExpr) (*Result, error) {
	switch expr.Func {
	case "files":
		return e.evalFiles(expr.Args)
	case "defs":
		return e.evalDefs(expr.Args)
	case "loads":
		return e.evalLoads(expr.Args)
	case "calls":
		return e.evalCalls(expr.Args)
	case "assigns":
		return e.evalAssigns(expr.Args)
	case "filter":
		return e.evalFilter(expr.Args)
	case "hasarg":
		return e.evalHasArg(expr.Args)
	case "attr":
		return e.evalAttr(expr.Args)
	case "loadedby":
		return e.evalLoadedBy(expr.Args)
	case "allloads":
		return e.evalAllLoads(expr.Args)
	default:
		return nil, fmt.Errorf("unknown function: %s", expr.Func)
	}
}

// evalBinary evaluates a binary expression (set operation).
func (e *Engine) evalBinary(expr *BinaryExpr) (*Result, error) {
	left, err := e.eval(expr.Left)
	if err != nil {
		return nil, err
	}
	right, err := e.eval(expr.Right)
	if err != nil {
		return nil, err
	}

	switch expr.Op {
	case "+":
		return Union(left, right), nil
	case "-":
		return Difference(left, right), nil
	case "^":
		return Intersection(left, right), nil
	default:
		return nil, fmt.Errorf("unknown operator: %s", expr.Op)
	}
}

// getFilesFromExpr evaluates an expression and returns the file items.
// If the expression result contains files, those are returned.
// If the expression result contains other items, their files are extracted.
func (e *Engine) getFilesFromExpr(expr Expr) ([]*index.File, error) {
	result, err := e.eval(expr)
	if err != nil {
		return nil, err
	}

	// Collect unique files
	seen := make(map[string]bool)
	var files []*index.File

	for _, item := range result.Items {
		if item.Type == "file" {
			if f, ok := item.Data.(*index.File); ok && !seen[f.Path] {
				seen[f.Path] = true
				files = append(files, f)
			}
		} else if item.File != "" && !seen[item.File] {
			// Get file from index by path
			if f := e.index.Get(item.File); f != nil {
				seen[item.File] = true
				files = append(files, f)
			}
		}
	}

	return files, nil
}
