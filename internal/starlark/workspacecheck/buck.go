package workspacecheck

import (
	"bytes"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/annotation"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/escape"
	"github.com/albertocavalcante/sky/internal/starlark/fstring"
	"github.com/albertocavalcante/sky/internal/starlark/source"
	"go.starlark.net/syntax"
)

// loadSymbols is the Buck2 function that adds exports to the module being evaluated,
// even when a function of another module calls it.
const loadSymbols = "load_symbols"

// maxBuckModules limits how many modules mayAddExports looks at.
const maxBuckModules = 256

// buckModule is what the files that load a Buck2 .bzl file need to know about it.
type buckModule struct {
	valid       bool
	exports     map[string]bool
	sortedExps  []string
	signatures  map[string]builtins.Signature
	loads       []string // module strings, as written
	loadSymbols bool     // the name occurs in the file
	runs        bool     // it calls a function of its own or a loaded one while it loads
	inputs      fileStates
}

// buckRun is what one check has found out. A file can load many modules that share
// most of their own loads.
type buckRun struct {
	lookups map[string]func(module string) string // by folder
	static  map[string]bool                       // modules whose exports are all in their text
}

// CheckBuckFile reports loads in a Buck2 file of files or symbols that do not exist,
// and calls that do not fit the signature of a loaded function. It is silent about a
// load that Options.BuckLoads cannot resolve. Package checker reports private symbols.
func (c *Checker) CheckBuckFile(filename string, src []byte) []checker.Diagnostic {
	if c.buckLoads == nil {
		return nil
	}
	parsed := source.WithoutBOM(src)
	file, mark, err := parseBuckStarlark(filename, parsed)
	if err != nil {
		return nil
	}
	loads := loadStatements(file)
	if len(loads) == 0 {
		return nil // do not read the configuration
	}
	abs, err := filepath.Abs(filename)
	if err != nil {
		return nil
	}
	run := c.newCheck()
	resolve := run.buckLookup(abs)
	if resolve == nil {
		return nil
	}

	var diags []checker.Diagnostic
	imports := make(map[*syntax.Ident]builtins.Signature)
	for _, ls := range loads {
		module, ok := ls.Module.Value.(string)
		if !ok || mark != 0 && strings.IndexByte(module, mark) >= 0 {
			continue
		}
		target := resolve(module)
		if target == "" {
			continue
		}
		if !run.fileExists(target) {
			start, end := ls.Module.Span()
			diags = append(diags, checker.Diagnostic{
				Pos: start, End: end, Severity: checker.SeverityError, Code: CodeLoadUnresolvedTarget,
				Message: fmt.Sprintf("cannot resolve load %q: file does not exist", module),
			})
			continue
		}
		if filepath.Ext(target) != ".bzl" {
			continue // such as a .json file, which exports "value"
		}
		info := run.buckModule(target)
		if !info.valid || run.mayAddExports(target, info) {
			continue
		}
		for i, from := range ls.From {
			if !isPublicSymbol(from.Name) {
				continue
			}
			if info.exports[from.Name] {
				if sig, ok := info.signatures[from.Name]; ok {
					imports[ls.To[i]] = sig
				}
				continue
			}
			start, end := from.Span()
			diags = append(diags, checker.Diagnostic{
				Pos: start, End: end, Severity: checker.SeverityError, Code: CodeLoadMissingSymbol,
				Message: missingSymbolMessage(module, from.Name, info.sortedExps),
			})
		}
	}
	if len(imports) > 0 {
		diags = append(diags, checker.CheckLoadedCalls(file, imports)...)
	}
	return inSourceOrder(diags, len(parsed) != len(src))
}

// buckLookup returns the lookup for loads in the file at path.
func (c *check) buckLookup(path string) func(module string) string {
	dir := filepath.Dir(path)
	lookup, ok := c.buck.lookups[dir]
	if !ok {
		lookup = c.buckLoads(path)
		if c.buck.lookups == nil {
			c.buck.lookups = make(map[string]func(string) string)
		}
		c.buck.lookups[dir] = lookup
	}
	return lookup
}

// buckModule reads and caches the .bzl file at path.
func (c *check) buckModule(path string) *buckModule {
	path = filepath.Clean(path)
	c.mu.Lock()
	info, generation := c.buckCache[path], c.generation
	c.mu.Unlock()
	if info != nil && c.upToDate(info.inputs) {
		return info
	}
	inputs := c.record(func() { info = c.inspectBuckModule(path) })
	info.inputs = inputs
	settled := c.settled(inputs)
	c.mu.Lock()
	defer c.mu.Unlock()
	if settled && generation == c.generation {
		c.buckCache[path] = info
	}
	return info
}

func (c *check) inspectBuckModule(path string) *buckModule {
	src, err := c.readFile(path)
	if err != nil {
		return &buckModule{}
	}
	file, _, err := parseBuckStarlark(path, source.WithoutBOM(src))
	if err != nil {
		return &buckModule{}
	}
	info := &buckModule{valid: true, exports: make(map[string]bool)}
	bound := make(map[string]bool)
	for _, ls := range loadStatements(file) {
		if module, ok := ls.Module.Value.(string); ok {
			info.loads = append(info.loads, module)
		}
		for _, to := range ls.To {
			bound[to.Name] = true
		}
	}
	eachGlobal(file.Stmts, func(name string) {
		bound[name] = true
		if isPublicSymbol(name) {
			info.exports[name] = true
		}
	})
	info.sortedExps = slices.Sorted(maps.Keys(info.exports))
	syntax.Walk(file, func(n syntax.Node) bool {
		if id, ok := n.(*syntax.Ident); ok && id.Name == loadSymbols {
			info.loadSymbols = true
		}
		return true
	})
	var whileLoading func(n syntax.Node) bool
	whileLoading = func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.DefStmt:
			for _, param := range n.Params { // the defaults, but not the body
				syntax.Walk(param, whileLoading)
			}
			return false
		case *syntax.CallExpr:
			info.runs = info.runs || bound[rootName(n.Fn)]
		}
		return true
	}
	syntax.Walk(file, whileLoading)
	info.signatures = checker.FunctionSignatures(file)
	return info
}

// mayAddExports reports whether the module at path can have exports that its text
// does not show, because load_symbols can run while it loads. That includes a call in
// a function from a module that it loads, which may not be known.
func (c *check) mayAddExports(path string, info *buckModule) bool {
	if info.loadSymbols {
		return true
	}
	if !info.runs || c.buck.static[path] {
		return false
	}
	seen := map[string]bool{path: true}
	queue := []string{path}
	for len(queue) > 0 {
		from := queue[0]
		queue = queue[1:]
		loads := c.buckModule(from).loads
		if len(loads) == 0 {
			continue
		}
		resolve := c.buckLookup(from)
		if resolve == nil {
			return true
		}
		for _, module := range loads {
			target := resolve(module)
			if target == "" {
				return true
			}
			if seen[target] || c.buck.static[target] || filepath.Ext(target) != ".bzl" {
				continue
			}
			next := c.buckModule(target)
			if !next.valid || next.loadSymbols || len(seen) >= maxBuckModules {
				return true
			}
			seen[target] = true
			queue = append(queue, target)
		}
	}
	if c.buck.static == nil {
		c.buck.static = make(map[string]bool)
	}
	maps.Copy(c.buck.static, seen) // none of them can reach load_symbols
	return false
}

// rootName returns a for a, a.b and a.b().c, or "" if expr starts with no name.
func rootName(expr syntax.Expr) string {
	for {
		switch e := expr.(type) {
		case *syntax.Ident:
			return e.Name
		case *syntax.DotExpr:
			expr = e.X
		case *syntax.CallExpr:
			expr = e.Fn
		case *syntax.IndexExpr:
			expr = e.X
		case *syntax.ParenExpr:
			expr = e.X
		default:
			return ""
		}
	}
}

// eachGlobal calls visit for each name that stmts bind at the top level of a Buck2
// .bzl file, apart from loads, which are not exported. Unlike Bazel, Buck2 allows
// "if" and "for" there:
// https://github.com/facebook/buck2/blob/2027-01-01/app/buck2_interpreter/src/file_type.rs#L51-L65
func eachGlobal(stmts []syntax.Stmt, visit func(name string)) {
	for _, stmt := range stmts {
		switch s := stmt.(type) {
		case *syntax.DefStmt:
			visit(s.Name.Name)
		case *syntax.AssignStmt:
			if s.Op == syntax.EQ {
				eachAssignedIdent(s.LHS, visit)
			}
		case *syntax.IfStmt:
			eachGlobal(s.True, visit)
			eachGlobal(s.False, visit)
		case *syntax.ForStmt:
			eachAssignedIdent(s.Vars, visit)
			eachGlobal(s.Body, visit)
		}
	}
}

func loadStatements(file *syntax.File) []*syntax.LoadStmt {
	var loads []*syntax.LoadStmt
	for _, stmt := range file.Stmts {
		if ls, ok := stmt.(*syntax.LoadStmt); ok {
			loads = append(loads, ls)
		}
	}
	return loads
}

// parseBuckStarlark parses a Buck2 file, which can have f-strings and annotations. If
// mark is not 0, strings that contain it do not have their real value.
func parseBuckStarlark(filename string, src []byte) (file *syntax.File, mark byte, err error) {
	opts := &syntax.FileOptions{Set: true, TopLevelControl: true, GlobalReassign: true, Recursion: true}
	rewritten, err := fstring.Rewrite(filename, src)
	if err != nil {
		return nil, 0, err
	}
	parsed, err := annotation.Parse(opts, filename, rewritten.Src, 0, annotation.Buck2)
	if err != nil {
		var masked []byte
		if masked, mark = escape.Mask(rewritten.Src, escape.Buck2); bytes.Equal(masked, rewritten.Src) {
			return nil, 0, err
		}
		if parsed, err = annotation.Parse(opts, filename, masked, 0, annotation.Buck2); err != nil {
			return nil, 0, err
		}
	}
	if err := rewritten.Restore(parsed.File); err != nil {
		return nil, 0, err
	}
	return parsed.File, mark, nil
}
