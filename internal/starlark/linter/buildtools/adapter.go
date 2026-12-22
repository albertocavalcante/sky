// Package buildtools provides adapters for buildtools/warn lint rules.
package buildtools

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/bazelbuild/buildtools/build"
	"github.com/bazelbuild/buildtools/warn"

	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"github.com/albertocavalcante/sky/internal/starlark/printer"
)

// AllRules returns all buildtools lint rules wrapped as linter.Rule
// instances, sorted by name.
func AllRules() []*linter.Rule {
	return wrapRules(func(string) bool { return true })
}

func wrapRules(keep func(string) bool) []*linter.Rule {
	names := slices.Concat(
		slices.Collect(maps.Keys(warn.FileWarningMap)),
		slices.Collect(maps.Keys(warn.MultiFileWarningMap)),
		slices.Collect(maps.Keys(warn.RuleWarningMap)),
	)
	slices.Sort(names)
	cache := &treeCache{}
	var rules []*linter.Rule
	for _, name := range slices.Compact(names) {
		if keep(name) {
			rules = append(rules, newRule(name, cache))
		}
	}
	return rules
}

// buildtoolsCheck returns the buildtools check named name as a function of
// the file.
func buildtoolsCheck(name string, readFile func(string) ([]byte, error)) func(*build.File) []*warn.LinterFinding {
	if fn, ok := warn.FileWarningMap[name]; ok {
		if name == "uninitialized" {
			fn = lambdasRunLater(fn)
		}
		return annotated(name, fn)
	}
	if fn, ok := warn.MultiFileWarningMap[name]; ok {
		return func(f *build.File) []*warn.LinterFinding {
			// Read dependencies from the filesystem.
			if readFile == nil {
				return nil
			}
			if insertsLoad(name) {
				return mappedExternalFindings(f, readFile, fn)
			}
			fileReader := warn.NewFileReader(readFile)
			if name == "unnamed-macro" {
				return unnamedMacroFindings(f, fileReader, fn)
			}
			return fn(f, fileReader)
		}
	}
	fn := warn.RuleWarningMap[name]
	return func(f *build.File) []*warn.LinterFinding {
		var findings []*warn.LinterFinding
		for _, call := range ruleCalls(f) {
			if finding := fn(call, f.Pkg); finding != nil {
				findings = append(findings, finding)
			}
		}
		return findings
	}
}

// insertsLoad reports whether a rule's fix loads a symbol, and rewrites
// native.<symbol> to <symbol>.
func insertsLoad(name string) bool {
	return strings.HasPrefix(name, "native-") || name == "http-archive" || name == "git-repository"
}

// ruleCalls returns the rule calls that buildtools checks with rule-level
// warnings: top-level calls and calls in top-level comprehensions, in BUILD
// files only (see ruleWarningWrapper in buildtools).
func ruleCalls(f *build.File) []*build.CallExpr {
	if f.Type != build.TypeBuild {
		return nil
	}
	var calls []*build.CallExpr
	for _, stmt := range f.Stmt {
		switch stmt := stmt.(type) {
		case *build.CallExpr:
			calls = append(calls, stmt)
		case *build.Comprehension:
			if call, ok := stmt.Body.(*build.CallExpr); ok {
				calls = append(calls, call)
			}
		}
	}
	return calls
}

// Rules not in this reviewed portable subset depend on Bazel semantics or
// conventions. In particular native migrations cannot safely be applied to Buck2, Please, or generic Starlark.
var portableWarnings = map[string]bool{
	"confusing-name":            true,
	"function-docstring":        true,
	"function-docstring-args":   true,
	"function-docstring-header": true,
	"function-docstring-return": true,
	"load":                      true,
	"module-docstring":          true,
	"name-conventions":          true,
	"no-effect":                 true,
	"redefined-variable":        true,
	"uninitialized":             true,
	"unreachable":               true,
	"unsorted-dict-items":       true, // deliberately opt-in; dict order is observable
	"unused-variable":           true,
}

// exceptDialects has the portable rules that do not fit a dialect. A global that is
// set twice is an error in the Starlark spec and in Bazel's .bzl files, but Buck2
// allows it, as an extension: see builtins.Environment.RebindGlobals.
var exceptDialects = map[string][]string{"redefined-variable": {"buck2"}}

func newRule(name string, cache *treeCache) *linter.Rule {
	var dialects []string
	if !portableWarnings[name] {
		dialects = []string{"bazel"}
	}
	return &linter.Rule{
		Name:              name,
		Doc:               getWarningDoc(name),
		URL:               getWarningURL(name),
		Category:          categorizeWarning(name),
		Severity:          linter.SeverityWarning,
		AutoFix:           warningAutoFix[name],
		DisabledByDefault: !slices.Contains(warn.DefaultWarnings, name),
		Dialects:          dialects,
		ExceptDialects:    exceptDialects[name],
		Run: func(pass *linter.Pass) (any, error) {
			findings, err := runWarning(cache, pass.File, pass.Content, name, buildtoolsCheck(name, pass.ReadFile))
			if err != nil {
				return nil, err
			}
			for _, f := range findings {
				// A generic host may execute side effects while loading a
				// module, so removing an unused load is not semantics-safe.
				if name == "load" && pass.Dialect != "bazel" {
					f.Replacement = nil
				}
				if (insertsLoad(name) || name == "load") && pass.DialectUnsure && f.Replacement != nil {
					f.Replacement, f.FixWithheld = nil, true
				}
				pass.Report(f)
			}
			return nil, nil
		},
	}
}

// runWarning runs one buildtools check and converts its findings. Like
// buildifier, it drops findings disabled by a "# buildifier: disable=<name>"
// comment.
//
// The check runs on a private parse of content, never on the shared tree
// (pristine): buildtools checks edit the tree they are given while
// detecting findings. Load insertion adds a nil placeholder statement, and
// attr-cfg shifts a call's arguments in place.
func runWarning(cache *treeCache, pristine *build.File, content []byte, name string, check func(*build.File) []*warn.LinterFinding) ([]linter.Finding, error) {
	scratch, err := cache.get(pristine, content)
	if err != nil {
		return nil, fmt.Errorf("parsing for %s: %w", name, err)
	}
	defer cache.put(scratch)
	tree := scratch.file
	orig := slices.Clone(tree.Stmt)
	// buildtools attr-cfg removes an argument through a shallow copy of the
	// call, mutating the original backing slice. Save its slots so the fix
	// verifier sees the unmodified tree.
	var callArgs map[*build.CallExpr][]build.Expr
	if name == "attr-cfg" {
		callArgs = make(map[*build.CallExpr][]build.Expr)
		build.Walk(tree, func(expr build.Expr, _ []build.Expr) {
			if call, ok := expr.(*build.CallExpr); ok {
				callArgs[call] = slices.Clone(call.List)
			}
		})
	}
	found := check(tree)
	if callArgs != nil {
		// Detach replacement argument lists before restoring the originals;
		// their slices may share the same backing array.
		for _, finding := range found {
			if finding == nil {
				continue
			}
			for _, replacement := range finding.Replacement {
				if call, ok := replacement.New.(*build.CallExpr); ok {
					call.List = slices.Clone(call.List)
				}
			}
		}
		for call, args := range callArgs {
			copy(call.List, args)
		}
	}

	// Buildtools treats keyword argument names, the names that a load takes
	// from the other file, and lambda parameters as uses of a global. A shared
	// load insertion may contain both false and real names, so withhold the
	// entire insertion when any of its findings is false.
	var falseUses map[int]bool
	if insertsLoad(name) || name == "package-name" || name == "repository-name" {
		falseUses = nonUses(pristine)
	}
	sharedFixUnsafe := false
	if insertsLoad(name) {
		for _, f := range found {
			if f != nil && falseUses[f.Start.Byte] {
				sharedFixUnsafe = true
			}
		}
	}
	facts := newFileFacts(pristine, content, name)
	bindingsSafe := true
	if insertsLoad(name) {
		bindingsSafe = nativeFixSafe(pristine, found)
	} else if module := fixModule[name]; module != "" && len(found) > 0 {
		bindingsSafe = !rebinds(pristine, map[string]bool{module: true}, "")
	}
	var fixes *fixSynthesizer
	var findings []linter.Finding
	for _, lf := range found {
		if lf == nil || facts.disabledAt(lf.Start.Line) || falseUses[lf.Start.Byte] {
			continue
		}
		finding := convertFinding(lf, name)
		if name == "integer-division" {
			finding.Message = integerDivisionMessage
		}
		if len(lf.Replacement) > 0 && !sharedFixUnsafe && bindingsSafe && safeWarningFix(pristine, content, name, lf) {
			if fixes == nil {
				fixes = newFixSynthesizer(tree, facts, orig, tree.Stmt)
			}
			finding.Replacement = fixes.replacement(lf.Replacement)
		}
		findings = append(findings, finding)
	}
	return findings, nil
}

// integerDivisionMessage replaces upstream's claim that "/" is deprecated.
const integerDivisionMessage = `"/" is float division, also between two integers. Use "//" if the result must be an integer.`

// nonUses returns the start offsets of the identifiers that name a keyword
// argument, the symbol a load takes from the other file, or a lambda parameter.
func nonUses(tree *build.File) map[int]bool {
	starts := make(map[int]bool)
	add := func(id *build.Ident) {
		start, _ := id.Span()
		starts[start.Byte] = true
	}
	build.Walk(tree, func(expr build.Expr, stack []build.Expr) {
		switch x := expr.(type) {
		case *build.Ident:
			if isLambdaParam(x, stack) {
				add(x)
			}
		case *build.LoadStmt:
			for _, from := range x.From {
				add(from)
			}
		case *build.CallExpr:
			for _, arg := range x.List {
				if a, ok := arg.(*build.AssignExpr); ok && a.Op == "=" {
					if id, ok := a.LHS.(*build.Ident); ok {
						add(id)
					}
				}
			}
		}
	})
	return starts
}

// isLambdaParam reports whether id, with the given ancestors, declares or uses
// a parameter of a lambda around it. A parameter's default value is evaluated
// outside of its lambda.
func isLambdaParam(id *build.Ident, stack []build.Expr) bool {
	path := append(slices.Clip(stack), id)
	for i, expr := range path {
		lambda, ok := expr.(*build.LambdaExpr)
		if !ok || !slices.ContainsFunc(lambda.Params, func(param build.Expr) bool {
			name, _ := build.GetParamName(param)
			return name == id.Name
		}) {
			continue
		}
		param, ok := path[i+1].(*build.AssignExpr)
		if !ok || path[i+2] == param.LHS {
			return true
		}
	}
	return false
}

// nativeFixSafe checks once per warning pass, not once per finding. Only
// native members reported by this rule can be rewritten by its shared fix.
func nativeFixSafe(tree *build.File, findings []*warn.LinterFinding) bool {
	starts := make(map[int]bool, len(findings))
	module := ""
	for _, finding := range findings {
		if finding != nil {
			starts[finding.Start.Byte] = true
			if start, end, ok := loadLabel(finding.Message); ok {
				module = finding.Message[start:end]
			}
		}
	}
	natives := make(map[string]bool)
	build.Walk(tree, func(expr build.Expr, _ []build.Expr) {
		dot, ok := expr.(*build.DotExpr)
		if !ok {
			return
		}
		x, ok := dot.X.(*build.Ident)
		if !ok || x.Name != "native" {
			return
		}
		start, _ := dot.Span()
		if starts[start.Byte] {
			natives[dot.Name] = true
		}
	})
	return len(natives) == 0 ||
		!rebinds(tree, map[string]bool{"native": true}, "") && !rebinds(tree, natives, module)
}

// fixModule is the built-in name that a rule's fix relies on: it adds a use
// of the name, or changes a call to it.
var fixModule = map[string]string{
	"attr-cfg":         "attr",
	"attr-non-empty":   "attr",
	"attr-single-file": "attr",
	"output-group":     "OutputGroupInfo",
	"package-name":     "native",
	"repository-name":  "native",
}

// rebinds reports whether the file binds one of the names in any scope, so
// that the name may mean something else there. Loading a name from module, as
// the fix itself does, gives it the meaning that the fix relies on.
func rebinds(tree *build.File, names map[string]bool, module string) bool {
	found := false
	var bind func(target build.Expr)
	bind = func(target build.Expr) {
		switch x := target.(type) {
		case *build.Ident:
			found = found || names[x.Name]
		case *build.TypedIdent:
			bind(x.Ident)
		case *build.ParenExpr:
			bind(x.X)
		case *build.TupleExpr:
			for _, item := range x.List {
				bind(item)
			}
		case *build.ListExpr:
			for _, item := range x.List {
				bind(item)
			}
		}
	}
	params := func(list []build.Expr) {
		for _, param := range list {
			name, _ := build.GetParamName(param)
			found = found || names[name]
		}
	}
	build.Walk(tree, func(expr build.Expr, stack []build.Expr) {
		switch x := expr.(type) {
		case *build.LoadStmt:
			for i, to := range x.To {
				same := module != "" && x.Module.Value == module && x.From[i].Name == to.Name
				found = found || names[to.Name] && !same
			}
		case *build.DefStmt:
			found = found || names[x.Name]
			params(x.Params)
		case *build.LambdaExpr:
			params(x.Params)
		case *build.AssignExpr:
			// In a call, this is a keyword argument.
			if _, ok := stack[len(stack)-1].(*build.CallExpr); !ok {
				bind(x.LHS)
			}
		case *build.ForStmt:
			bind(x.Vars)
		case *build.ForClause:
			bind(x.Vars)
		}
	})
	return found
}

// safeWarningFix withholds upstream rewrites whose preconditions are not proven.
func safeWarningFix(tree *build.File, content []byte, name string, finding *warn.LinterFinding) bool {
	switch name {
	case "ctx-actions":
		call, ok := (*finding.Replacement[0].Old).(*build.CallExpr)
		return ok && ctxActionsFixSafe(call)
	case "integer-division":
		// "/" is float division in Bazel too, so "//" gives another value.
		return false
	case "package-on-top":
		// The fix moves package() above these statements. It must stay below
		// the names it uses, and below a macro named package.
		for _, r := range finding.Replacement {
			switch r.New.(type) {
			case *build.LoadStmt, *build.DefStmt, *build.ForStmt, *build.IfStmt:
				return false
			}
		}
	case "depset-iteration", "list-append", "keyword-positional-params":
		// The upstream checks do not prove receiver type or callee binding.
		return false
	case "skylark-comment", "skylark-docstring":
		// Upstream computes subsequent offsets against already expanded text and
		// does not reliably recognize repository paths. Preserve such text.
		text := strings.ToLower(string(content))
		return strings.Count(text, "skylark") == 1 && !strings.Contains(text, "/")
	case "attr-non-empty", "attr-single-file":
		// The fix of single_file also depends on allow_files.
		if call, ok := (*finding.Replacement[0].Old).(*build.CallExpr); ok && hasArg(call, "**") {
			return false
		}
		// Only literal booleans have the semantics assumed by buildtools.
		safe := false
		build.Walk(tree, func(expr build.Expr, _ []build.Expr) {
			arg, ok := expr.(*build.AssignExpr)
			if !ok {
				return
			}
			start, _ := arg.Span()
			if start.Byte != finding.Start.Byte {
				return
			}
			id, ok := arg.RHS.(*build.Ident)
			safe = ok && (id.Name == "True" || id.Name == "False")
		})
		return safe
	}
	return true
}

// ctxActionsFixSafe reports whether the arguments of a deprecated ctx call show
// which new API replaces it and how its arguments map. *args and **kwargs can
// hide the arguments that decide.
func ctxActionsFixSafe(call *build.CallExpr) bool {
	switch call.X.(*build.DotExpr).Name {
	case "new_file":
		if hasArg(call, "*") || hasArg(call, "**") {
			return false
		}
		if len(call.List) != 2 {
			return true
		}
		// The fix takes them as a sibling file and a name. The first can also
		// be a root directory, which has no replacement.
		sibling, name := call.List[0], call.List[1]
		if dot, ok := sibling.(*build.DotExpr); ok && (dot.Name == "bin_dir" || dot.Name == "genfiles_dir") {
			return false
		}
		return keywordOr(sibling, "sibling_file") && keywordOr(name, "filename")
	case "action":
		return !hasArg(call, "**") || hasArg(call, "command") || hasArg(call, "executable")
	case "file_action", "template_action":
		return !hasArg(call, "**") || hasArg(call, "executable")
	}
	return true
}

// hasArg reports whether a call has a keyword argument of the given name, or
// an argument unpacked with "*" or "**".
func hasArg(call *build.CallExpr, name string) bool {
	return slices.ContainsFunc(call.List, func(arg build.Expr) bool {
		if unary, ok := arg.(*build.UnaryExpr); ok {
			return unary.Op == name
		}
		_, ok := arg.(*build.AssignExpr)
		return ok && keywordOr(arg, name)
	})
}

// keywordOr reports whether arg is positional or has the given keyword.
func keywordOr(arg build.Expr, name string) bool {
	assign, ok := arg.(*build.AssignExpr)
	if !ok {
		return true
	}
	id, ok := assign.LHS.(*build.Ident)
	return ok && id.Name == name
}

// treeCache hands each check a private parse of the file. A check that
// leaves its tree as parsed passes it on to the next check, which saves a
// parse per check. Every expression slot of the tree and its formatted text
// are recorded when it is parsed; a check that changed a slot (attr-cfg
// does) or anything that formatting shows causes a fresh parse for the next
// check. Fixes do not rely on this: the statements a fix replaces
// are compared with the shared tree's.
//
// A nil cache parses for every check. The cache is safe for concurrent use:
// a check takes the tree out of the cache, so checks running at the same
// time never share one.
type treeCache struct {
	mu    sync.Mutex
	entry *scratchTree
}

type scratchTree struct {
	file      *build.File
	content   []byte
	stmts     []build.Expr // the statement list as parsed
	slots     []slotValue
	formatted []byte // the tree formatted as parsed
}

// stats counts the adapter's expensive operations, so tests can check that
// the work grows linearly without relying on wall-clock time.
var stats struct {
	parses atomic.Int64 // parses of a file for a check
	fixes  atomic.Int64 // fix computations (findings that share an edit list share one)
}

type slotValue struct {
	slot  *build.Expr
	value build.Expr
}

func (c *treeCache) get(pristine *build.File, content []byte) (*scratchTree, error) {
	var e *scratchTree
	if c != nil {
		c.mu.Lock()
		e, c.entry = c.entry, nil
		c.mu.Unlock()
	}
	if e == nil || e.file.Type != pristine.Type || e.file.Path != pristine.Path || !bytes.Equal(e.content, content) {
		tree, err := parseAs(pristine.Type, pristine.Path, content)
		if err != nil {
			return nil, err
		}
		stats.parses.Add(1)
		e = &scratchTree{file: tree, content: bytes.Clone(content), stmts: tree.Stmt}
		build.WalkPointers(tree, func(x *build.Expr, _ []build.Expr) {
			e.slots = append(e.slots, slotValue{x, *x})
		})
		e.formatted = printer.FormatWithoutRewriting(tree)
	}
	e.file.Pkg, e.file.Label, e.file.WorkspaceRoot = pristine.Pkg, pristine.Label, pristine.WorkspaceRoot
	return e, nil
}

// put keeps e for the next check if the last check left it as parsed. The
// nil placeholder statements of load insertion live in a new statement list
// and are dropped by restoring the parsed one.
func (c *treeCache) put(e *scratchTree) {
	if c == nil {
		return
	}
	e.file.Stmt = e.stmts
	for _, s := range e.slots {
		if *s.slot != s.value {
			return
		}
	}
	// An edit that leaves every slot in place (a name, a string value, a
	// comment or a load symbol changed in place) shows in the formatted text.
	if !bytes.Equal(printer.FormatWithoutRewriting(e.file), e.formatted) {
		return
	}
	c.mu.Lock()
	c.entry = e
	c.mu.Unlock()
}

// fileFacts holds what one rule's findings need to know about the file,
// computed once per rule and only when needed.
type fileFacts struct {
	pristine *build.File
	content  []byte
	rule     string

	disabled   [][2]int // line ranges where a buildifier comment disables rule
	suppressor *linter.SuppressionParser
	natives    map[string]bool
}

func newFileFacts(pristine *build.File, content []byte, rule string) *fileFacts {
	return &fileFacts{
		pristine: pristine,
		content:  content,
		rule:     rule,
		disabled: disabledLines(pristine, content, rule),
	}
}

// disabledLines returns the line ranges of the nodes whose comments disable
// rule, with the same matching and extent as warn.DisabledWarning, which
// buildifier calls once per finding.
func disabledLines(f *build.File, content []byte, rule string) [][2]int {
	if !bytes.Contains(bytes.ToLower(content), []byte("disable=")) {
		return nil
	}
	var ranges [][2]int
	build.Walk(f, func(expr build.Expr, _ []build.Expr) {
		if expr == nil || !warn.HasDisablingComment(expr, rule) {
			return
		}
		start, end := expr.Span()
		comments := expr.Comment()
		if len(comments.Before) > 0 {
			start, _ = comments.Before[0].Span()
		}
		if len(comments.After) > 0 {
			_, end = comments.After[len(comments.After)-1].Span()
		}
		ranges = append(ranges, [2]int{start.Line, end.Line})
	})
	return ranges
}

func (f *fileFacts) disabledAt(line int) bool {
	for _, r := range f.disabled {
		if r[0] <= line && line <= r[1] {
			return true
		}
	}
	return false
}

// suppressedIn reports whether the rule is suppressed on any line in
// [from, to], by a buildifier comment or a skylint suppression comment.
func (f *fileFacts) suppressedIn(from, to int) bool {
	if f.suppressor == nil {
		f.suppressor = linter.NewSuppressionParserForFile(f.content, f.pristine)
	}
	for line := from; line <= to; line++ {
		if f.disabledAt(line) || f.suppressor.IsSuppressed(linter.Finding{Line: line, Rule: f.rule}) {
			return true
		}
	}
	return false
}

// nativeRefs returns the names used as native.<name> in the file. The
// native-* fixes rewrite native.<name> to <name>, which then needs a load.
func (f *fileFacts) nativeRefs() map[string]bool {
	if f.natives == nil {
		f.natives = make(map[string]bool)
		build.Walk(f.pristine, func(expr build.Expr, _ []build.Expr) {
			if dot, ok := expr.(*build.DotExpr); ok {
				if x, ok := dot.X.(*build.Ident); ok && x.Name == "native" {
					f.natives[dot.Name] = true
				}
			}
		})
	}
	return f.natives
}

// rewritesComments reports whether the rule's fixes reword comments
// (skylark-comment replaces "Skylark" with "Starlark"), so the comment
// check only requires that no comment disappears.
func (f *fileFacts) rewritesComments() bool {
	return f.rule == "skylark-comment"
}

// convertFinding converts a buildtools LinterFinding to a linter.Finding,
// without its fix (see fixSynthesizer).
func convertFinding(f *warn.LinterFinding, ruleName string) linter.Finding {
	return linter.Finding{
		Severity:  linter.SeverityWarning,
		Message:   f.Message,
		Line:      f.Start.Line,
		Column:    f.Start.LineRune,
		EndLine:   f.End.Line,
		EndColumn: f.End.LineRune,
		Rule:      ruleName,
		Category:  categorizeWarning(ruleName),
	}
}

// categorizeWarning assigns a category to a buildtools warning based on its name.
func categorizeWarning(name string) string {
	// Categorize based on warning name patterns
	switch {
	case contains(name, "native-cc", "native-java", "native-py", "native-sh", "native-android", "native-proto"):
		return "native-rules"
	case contains(name, "docstring", "doc"):
		return "documentation"
	case contains(name, "load", "same-origin"):
		return "imports"
	case contains(name, "unused", "unreachable", "no-effect"):
		return "unused"
	case contains(name, "ctx-actions", "depset", "provider"):
		return "bazel-api"
	case contains(name, "return", "control-flow"):
		return "control-flow"
	case contains(name, "deprecated", "obsolete"):
		return "deprecation"
	case contains(name, "print", "unsorted", "confusing", "name-conventions"):
		return "style"
	case contains(name, "integer-division", "string-iteration"):
		return "compatibility"
	default:
		return "correctness"
	}
}

// getWarningDoc returns a brief description for a warning.
// This is a simplified version - ideally we'd extract this from buildtools documentation.
func getWarningDoc(name string) string {
	// Map of known warnings to descriptions
	docs := map[string]string{
		"attr-cfg":                  "Checks for invalid cfg attribute",
		"attr-license":              "Checks for deprecated licenses attribute",
		"attr-non-empty":            "Checks for non-empty attribute requirements",
		"attr-output-default":       "Checks for output attributes with defaults",
		"attr-single-file":          "Checks for single_file attribute usage",
		"build-args-kwargs":         "Checks for **kwargs in build rules",
		"bzl-visibility":            "Checks for deprecated bzl_visibility",
		"confusing-name":            "Checks for confusing variable names",
		"constant-glob":             "Checks for constant glob patterns",
		"ctx-actions":               "Checks for deprecated ctx.action",
		"ctx-args":                  "Checks for deprecated ctx.{outputs,files}",
		"deprecated-function":       "Checks for deprecated function usage",
		"depset-iteration":          "Checks for iteration over depset",
		"depset-union":              "Checks for deprecated depset union",
		"dict-concatenation":        "Checks for dict concatenation with +",
		"duplicated-name":           "Checks for duplicate variable names",
		"filetype":                  "Checks for deprecated FileType usage",
		"function-docstring":        "Checks for missing function docstrings",
		"function-docstring-args":   "Checks function docstring documents args",
		"function-docstring-header": "Checks function docstring header format",
		"function-docstring-return": "Checks function docstring documents return",
		"git-repository":            "Checks for deprecated git_repository",
		"http-archive":              "Checks for deprecated http_archive",
		"integer-division":          "Checks for / between integers, which is float division",
		"keyword-positional-params": "Checks for positional parameters passed by keyword",
		"load":                      "Checks for unused load statements",
		"module-docstring":          "Checks for missing module docstrings",
		"name-conventions":          "Checks naming conventions",
		"native-android":            "Checks for native android_* rules",
		"native-build":              "Checks for native.existing_rules usage",
		"native-package":            "Checks for native.package usage",
		"native-proto":              "Checks for native proto_* rules",
		"native-py":                 "Checks for native py_* rules",
		"no-effect":                 "Checks for statements with no effect",
		"output-group":              "Checks for deprecated OutputGroupInfo",
		"overly-nested-depset":      "Checks for deeply nested depsets",
		"package-name":              "Checks for deprecated PACKAGE_NAME",
		"package-on-top":            "Checks that package() is at top",
		"positional-args":           "Checks for too many positional args",
		"print":                     "Checks for print statements",
		"provider-params":           "Checks provider parameter usage",
		"redefined-variable":        "Checks for variable redefinition",
		"repository-name":           "Checks for deprecated REPOSITORY_NAME",
		"return-value":              "Checks for return value issues",
		"rule-impl-return":          "Checks rule implementation return value",
		"string-iteration":          "Checks for string iteration compatibility",
		"uninitialized":             "Checks for uninitialized variables",
		"unnamed-macro":             "Checks for unnamed macro definitions",
		"unreachable":               "Checks for unreachable code",
		"unsorted-dict-items":       "Checks for unsorted dictionary items",
		"unused-variable":           "Checks for unused variables",
	}

	if doc, ok := docs[name]; ok {
		return doc
	}

	// Generate a generic description
	return "Buildtools warning: " + name
}

// getWarningURL returns the documentation URL for a warning.
func getWarningURL(name string) string {
	// All buildtools warnings are documented in the same place
	return "https://github.com/bazelbuild/buildtools/blob/master/WARNINGS.md#" + name
}

// contains checks if str contains any of the substrings.
func contains(str string, substrings ...string) bool {
	for _, sub := range substrings {
		if strings.Contains(str, sub) {
			return true
		}
	}
	return false
}
