package query

import (
	"fmt"
	"slices"

	"github.com/albertocavalcante/sky/internal/starlark/query/index"
)

// evalFiles evaluates files(pattern) - returns files matching pattern.
func (e *Engine) evalFiles(args []Expr) (*Result, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("files() requires exactly 1 argument, got %d", len(args))
	}

	// Get the pattern from the argument
	pattern, err := e.getPattern(args[0])
	if err != nil {
		return nil, fmt.Errorf("files(): %w", err)
	}

	files := e.index.MatchFiles(pattern)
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

// evalDefs evaluates defs(expr) - returns function definitions in files.
func (e *Engine) evalDefs(args []Expr) (*Result, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("defs() requires exactly 1 argument, got %d", len(args))
	}

	files, err := e.getFilesFromExpr(args[0])
	if err != nil {
		return nil, fmt.Errorf("defs(): %w", err)
	}

	var items []Item
	for _, f := range files {
		for _, def := range f.Defs {
			items = append(items, Item{
				Type: "def",
				Name: def.Name,
				File: def.File,
				Line: def.Line,
				Data: def,
			})
		}
	}
	return &Result{Items: items}, nil
}

// evalLoads evaluates loads(expr) - returns load statements in files.
func (e *Engine) evalLoads(args []Expr) (*Result, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("loads() requires exactly 1 argument, got %d", len(args))
	}

	files, err := e.getFilesFromExpr(args[0])
	if err != nil {
		return nil, fmt.Errorf("loads(): %w", err)
	}

	var items []Item
	for _, f := range files {
		for _, load := range f.Loads {
			items = append(items, Item{
				Type:   "load",
				Name:   load.Module,
				File:   load.File,
				Line:   load.Line,
				Offset: load.Offset,
				Data:   load,
			})
		}
	}
	return &Result{Items: items}, nil
}

// evalCalls evaluates calls(fn, expr) - returns calls to function fn in files.
// If fn is "*", returns all calls.
func (e *Engine) evalCalls(args []Expr) (*Result, error) {
	if len(args) != 2 {
		return nil, fmt.Errorf("calls() requires exactly 2 arguments, got %d", len(args))
	}

	// Get function name pattern from first argument
	fnPattern, err := e.getFunctionPattern(args[0])
	if err != nil {
		return nil, fmt.Errorf("calls(): %w", err)
	}

	if fnPattern == "load" {
		e.warnings = append(e.warnings, "load is a statement, not a call; use loads(...)")
	}

	files, err := e.getFilesFromExpr(args[1])
	if err != nil {
		return nil, fmt.Errorf("calls(): %w", err)
	}

	var items []Item
	for _, f := range files {
		for _, call := range f.Calls {
			if fnPattern == "*" || call.Function == fnPattern {
				items = append(items, Item{
					Type:   "call",
					Name:   call.Function,
					File:   call.File,
					Line:   call.Line,
					Offset: call.Offset,
					Data:   call,
				})
			}
		}
	}
	return &Result{Items: items}, nil
}

// evalAssigns evaluates assigns(expr) - returns top-level assignments in files.
func (e *Engine) evalAssigns(args []Expr) (*Result, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("assigns() requires exactly 1 argument, got %d", len(args))
	}

	files, err := e.getFilesFromExpr(args[0])
	if err != nil {
		return nil, fmt.Errorf("assigns(): %w", err)
	}

	var items []Item
	for _, f := range files {
		for _, assign := range f.Assigns {
			items = append(items, Item{
				Type:   "assign",
				Name:   assign.Name,
				File:   assign.File,
				Line:   assign.Line,
				Offset: assign.Offset,
				Data:   assign,
			})
		}
	}
	return &Result{Items: items}, nil
}

// evalFilter evaluates filter(pattern, expr) - filters results by regex pattern on name.
func (e *Engine) evalFilter(args []Expr) (*Result, error) {
	if len(args) != 2 {
		return nil, fmt.Errorf("filter() requires exactly 2 arguments, got %d", len(args))
	}

	// Get pattern from first argument (must be a string)
	patternStr, ok := args[0].(*StringExpr)
	if !ok {
		return nil, fmt.Errorf("filter() first argument must be a string pattern")
	}

	re, err := e.cachedRegexp(patternStr.Value)
	if err != nil {
		return nil, fmt.Errorf("filter(): invalid regex pattern: %w", err)
	}

	// Evaluate the second argument
	result, err := e.eval(args[1])
	if err != nil {
		return nil, fmt.Errorf("filter(): %w", err)
	}

	// Filter items by name
	var items []Item
	for _, item := range result.Items {
		if re.MatchString(item.Name) {
			items = append(items, item)
		}
	}
	return &Result{Items: items}, nil
}

// evalHasArg evaluates hasarg(name, expr) - returns the calls that pass a keyword
// argument. The names in **kwargs are not known.
func (e *Engine) evalHasArg(args []Expr) (*Result, error) {
	if len(args) != 2 {
		return nil, fmt.Errorf("hasarg() requires exactly 2 arguments, got %d", len(args))
	}
	return e.callsWithArg("hasarg", args[0], args[1], func(index.Arg) bool { return true })
}

// evalAttr evaluates attr(name, pattern, expr) - returns the calls that pass a
// keyword argument with a string, number or name that matches the pattern.
func (e *Engine) evalAttr(args []Expr) (*Result, error) {
	if len(args) != 3 {
		return nil, fmt.Errorf("attr() requires exactly 3 arguments, got %d", len(args))
	}
	pattern, err := e.getPattern(args[1])
	if err != nil {
		return nil, fmt.Errorf("attr(): %w", err)
	}
	re, err := e.cachedRegexp(pattern)
	if err != nil {
		return nil, fmt.Errorf("attr(): invalid regex pattern: %w", err)
	}
	return e.callsWithArg("attr", args[0], args[2], func(arg index.Arg) bool {
		return slices.ContainsFunc(arg.Values, re.MatchString)
	})
}

// callsWithArg returns the calls in expr that pass a keyword argument of the given
// name that match accepts. fn is the query function, for errors.
func (e *Engine) callsWithArg(fn string, nameExpr, expr Expr, match func(index.Arg) bool) (*Result, error) {
	name, err := e.getPattern(nameExpr)
	if err != nil {
		return nil, fmt.Errorf("%s(): %w", fn, err)
	}
	if name == "" {
		return nil, fmt.Errorf("%s() needs the name of an argument", fn)
	}
	result, err := e.eval(expr)
	if err != nil {
		return nil, fmt.Errorf("%s(): %w", fn, err)
	}

	var items []Item
	for _, item := range result.Items {
		call, ok := item.Data.(index.Call)
		if !ok {
			return nil, fmt.Errorf("%s() searches calls, but its query found results of type %s; use calls(...), such as calls(\"*\", //...)", fn, item.Type)
		}
		if slices.ContainsFunc(call.Args, func(arg index.Arg) bool { return arg.Name == name && match(arg) }) {
			items = append(items, item)
		}
	}
	return &Result{Items: items}, nil
}

// getPattern extracts a pattern string from an expression.
func (e *Engine) getPattern(expr Expr) (string, error) {
	switch ex := expr.(type) {
	case *LiteralExpr:
		return ex.Pattern, nil
	case *StringExpr:
		return ex.Value, nil
	default:
		return "", fmt.Errorf("expected pattern or string, got %T", expr)
	}
}

// getFunctionPattern extracts a function name pattern from an expression.
func (e *Engine) getFunctionPattern(expr Expr) (string, error) {
	switch ex := expr.(type) {
	case *LiteralExpr:
		return ex.Pattern, nil
	case *StringExpr:
		return ex.Value, nil
	default:
		return "", fmt.Errorf("expected function name or pattern, got %T", expr)
	}
}

// evalLoadedBy evaluates loadedby(module) - returns files that load the specified module.
// Example: loadedby("//lib:utils.star") -> files that have `load("//lib:utils.star", ...)`
func (e *Engine) evalLoadedBy(args []Expr) (*Result, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("loadedby() requires exactly 1 argument, got %d", len(args))
	}

	// Get the module from the argument (must be a string)
	module, err := e.getModuleArg(args[0])
	if err != nil {
		return nil, fmt.Errorf("loadedby(): %w", err)
	}

	// Get the load graph
	graph := e.getLoadGraph()

	// Find files that load this module
	filePaths := graph.LoadedBy(module)

	// Convert to items
	var items []Item
	for _, path := range filePaths {
		f := e.index.Get(path)
		if f != nil {
			items = append(items, Item{
				Type: "file",
				Name: f.Path,
				File: f.Path,
				Line: 1,
				Data: f,
			})
		}
	}

	return &Result{Items: items}, nil
}

// evalAllLoads evaluates allloads(expr) - returns all transitive loads for files matching expr.
// Example: allloads(//cmd/sky/...) -> all modules loaded directly or indirectly
func (e *Engine) evalAllLoads(args []Expr) (*Result, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("allloads() requires exactly 1 argument, got %d", len(args))
	}

	// Get files from the expression
	files, err := e.getFilesFromExpr(args[0])
	if err != nil {
		return nil, fmt.Errorf("allloads(): %w", err)
	}

	// Get the load graph
	graph := e.getLoadGraph()

	// One item per (root file, loaded module). Uniqueness needs no extra set:
	// getFilesFromExpr yields each file once and graph.AllLoadEdges yields each
	// module once per file. Two files loading the same module are therefore
	// both reported, and the path-ordered files keep the output stable.
	var items []Item

	for _, f := range files {
		for _, edge := range graph.AllLoadEdges(f.Path) {
			items = append(items, Item{
				Type:   "load",
				Name:   edge.Module,
				File:   edge.Load.File,
				Line:   edge.Load.Line,
				Offset: edge.Load.Offset,
				Root:   f.Path,
				Data:   edge.Load,
			})
		}
	}

	return &Result{Items: items}, nil
}

// getModuleArg extracts a module string from an expression.
func (e *Engine) getModuleArg(expr Expr) (string, error) {
	switch ex := expr.(type) {
	case *StringExpr:
		return ex.Value, nil
	case *LiteralExpr:
		return ex.Pattern, nil
	default:
		return "", fmt.Errorf("expected module string, got %T", expr)
	}
}
