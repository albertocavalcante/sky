// Package buildtools provides adapters for buildtools/warn lint rules.
package buildtools

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/bazel-contrib/buildtools/v10/build"
	"github.com/bazel-contrib/buildtools/v10/warn"

	"github.com/albertocavalcante/sky/internal/starlark/linter"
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
	var rules []*linter.Rule
	for _, name := range slices.Compact(names) {
		if keep(name) {
			rules = append(rules, newRule(name))
		}
	}
	return rules
}

// buildtoolsCheck returns the buildtools check named name as a function of
// the file.
func buildtoolsCheck(name string, readFile func(string) ([]byte, error)) func(*build.File) []*warn.LinterFinding {
	if fn, ok := warn.FileWarningMap[name]; ok {
		switch name {
		case "uninitialized":
			fn = lambdasRunLater(fn)
		case "unused-variable":
			fn = changesAreUses(fn)
		}
		return fn
	}
	if fn, ok := warn.MultiFileWarningMap[name]; ok {
		return func(f *build.File) []*warn.LinterFinding {
			// Read dependencies from the filesystem.
			if name == "bzl-visibility" {
				// The other files can only take findings away.
				if readFile == nil {
					return fn(f, nil)
				}
				return fn(f, warn.NewFileReader(onlyPrivate(readFile)))
			}
			if readFile == nil {
				return nil
			}
			if insertsLoad(name) {
				return mappedExternalFindings(f, readFile, fn)
			}
			if name == "deprecated-function" {
				readFile = onlyDeprecated(readFile)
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

// onlyDeprecated leaves out the files that cannot have a deprecated function.
// Upstream parses each file that it gets, and ignores a file that it cannot read.
func onlyDeprecated(readFile func(string) ([]byte, error)) func(string) ([]byte, error) {
	return func(name string) ([]byte, error) {
		data, err := readFile(name)
		// An escape in a docstring can hide the word.
		if err == nil && !bytes.Contains(data, []byte("Deprecated")) && !bytes.ContainsRune(data, '\\') {
			return nil, errNotDeprecated
		}
		return data, err
	}
}

// onlyPrivate leaves out the files that bzl-visibility reports in no case.
// Upstream parses every loaded file before it looks at the path.
func onlyPrivate(readFile func(string) ([]byte, error)) func(string) ([]byte, error) {
	return func(name string) ([]byte, error) {
		if !strings.Contains(name, "internal") && !strings.Contains(name, "private") {
			return nil, errNotPrivate
		}
		return readFile(name)
	}
}

var errNotPrivate = errors.New("not a private file")

var errNotDeprecated = errors.New("no deprecated function")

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

// loadedTwice begins the finding of the load rule about two symbols that are loaded
// under one name. The Starlark spec and Bazel's .bzl files allow no such thing. Buck2 does,
// as an extension: each load sets the name again (eval_load in eval/compiler/module.rs of
// starlark-rust, read at facebook/buck2 588f3e828a606321a670492562b4f4c7697f2201).
const loadedTwice = "A different symbol "

func newRule(name string) *linter.Rule {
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
			state := linter.Shared(pass, func() *fileState { return newFileState(pass.File, pass.Content) })
			if !state.canReport(name) {
				return nil, nil
			}
			findings, err := runWarning(state, name, buildtoolsCheck(name, pass.ReadFile))
			if err != nil {
				return nil, err
			}
			if name == "name-conventions" && pass.Dialect == "buck2" {
				findings = withoutTypeNames(findings, pass.File)
			}
			for _, f := range findings {
				if name == "load" && pass.Dialect == "buck2" && strings.HasPrefix(f.Message, loadedTwice) {
					continue
				}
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
func runWarning(state *fileState, name string, check func(*build.File) []*warn.LinterFinding) ([]linter.Finding, error) {
	stats.checks.Add(1)
	tree, err := state.takeTree()
	if err != nil {
		return nil, fmt.Errorf("parsing for %s: %w", name, err)
	}
	stmts, orig := tree.Stmt, state.orig
	defer func() {
		// The nil placeholders of load insertion live in a new statement list
		// and are dropped by restoring the parsed one.
		tree.Stmt = stmts
		state.returnTree(tree)
	}()
	pristine, content := state.pristine, state.content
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
	if len(found) == 0 {
		return nil, nil
	}

	// Buildtools treats keyword argument names, the names that a load takes
	// from the other file, and lambda parameters as uses of a global. A shared
	// load insertion may contain both false and real names, so withhold the
	// entire insertion when any of its findings is false.
	var falseUses map[int]bool
	if insertsLoad(name) || name == "package-name" || name == "repository-name" {
		falseUses = state.falseUses()
	}
	sharedFixUnsafe := false
	if insertsLoad(name) {
		for _, f := range found {
			if f != nil && falseUses[f.Start.Byte] {
				sharedFixUnsafe = true
			}
		}
	}
	facts := newFileFacts(state, name)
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
		case *build.TypedIdent: // a declaration without a value: x: int
			bind(x)
		case *build.TypeAliasStmt:
			bind(x.GetIdent())
		}
	})
	return found
}

// withoutTypeNames drops the findings about UpperCamelCase names of record and enum
// types, as in Phase = enum("low", "high"). Both functions are extensions of Buck2
// (starlark-rust), not in the Starlark spec, and Buck2's own prelude names its types so.
func withoutTypeNames(findings []linter.Finding, tree *build.File) []linter.Finding {
	if len(findings) == 0 {
		return findings
	}
	// Inside a function the names can mean something else, as in "for record in records",
	// so only what the file does outside of functions counts.
	global := &build.File{Stmt: slices.Clone(tree.Stmt)}
	for i, stmt := range global.Stmt {
		if def, ok := stmt.(*build.DefStmt); ok {
			global.Stmt[i] = &build.DefStmt{Name: def.Name}
		}
	}
	makers := make(map[string]bool)
	for _, name := range []string{"record", "enum"} {
		makers[name] = !rebinds(global, map[string]bool{name: true}, "")
	}
	types := make(map[[2]int]bool) // by line and column
	build.WalkStatements(global, func(stmt build.Expr, _ []build.Expr) error {
		assign, ok := stmt.(*build.AssignExpr)
		if !ok || assign.Op != "=" {
			return nil
		}
		lhs := assign.LHS
		if typed, ok := lhs.(*build.TypedIdent); ok { // Tide: type = record(...)
			lhs = typed.Ident
		}
		name, ok := lhs.(*build.Ident)
		if !ok || !upperCamelCase(name.Name) {
			return nil
		}
		value := assign.RHS
		for {
			paren, ok := value.(*build.ParenExpr)
			if !ok {
				break
			}
			value = paren.X
		}
		if call, ok := value.(*build.CallExpr); ok {
			if maker, ok := call.X.(*build.Ident); ok && makers[maker.Name] {
				types[[2]int{name.NamePos.Line, name.NamePos.LineRune}] = true
			}
		}
		return nil
	})
	return slices.DeleteFunc(findings, func(f linter.Finding) bool { return types[[2]int{f.Line, f.Column}] })
}

// upperCamelCase reports whether name is in UpperCamelCase, maybe after one underscore.
func upperCamelCase(name string) bool {
	name = strings.TrimPrefix(name, "_")
	return name != "" && name[0] >= 'A' && name[0] <= 'Z' && !strings.Contains(name, "_")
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
		// Upstream also replaces the statements below package() by themselves.
		finding.Replacement = slices.DeleteFunc(slices.Clone(finding.Replacement), func(r warn.LinterReplacement) bool {
			return *r.Old == r.New
		})
		// The fix moves package() above these statements. It must stay below
		// the names it uses, and below a macro named package. Upstream proves
		// this only for assignments to one name.
		for _, r := range finding.Replacement {
			switch stmt := r.New.(type) {
			case *build.LoadStmt, *build.DefStmt, *build.ForStmt, *build.IfStmt:
				return false
			case *build.AssignExpr:
				if _, ok := stmt.LHS.(*build.Ident); !ok {
					return false
				}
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
		"allowed-symbol-load-locations": "Checks that symbols are loaded from allowed files, if a table lists such files",
		"attr-cfg":                      "Checks for invalid cfg attribute",
		"attr-license":                  "Checks for deprecated licenses attribute",
		"attr-non-empty":                "Checks for non-empty attribute requirements",
		"attr-output-default":           "Checks for output attributes with defaults",
		"attr-single-file":              "Checks for single_file attribute usage",
		"build-args-kwargs":             "Checks for **kwargs in build rules",
		"bzl-visibility":                "Checks for deprecated bzl_visibility",
		"confusing-name":                "Checks for confusing variable names",
		"constant-glob":                 "Checks for constant glob patterns",
		"ctx-actions":                   "Checks for deprecated ctx.action",
		"ctx-args":                      "Checks for deprecated ctx.{outputs,files}",
		"deprecated-function":           "Checks for deprecated function usage",
		"depset-iteration":              "Checks for iteration over depset",
		"depset-union":                  "Checks for deprecated depset union",
		"dict-concatenation":            "Checks for dict concatenation with +",
		"duplicated-name":               "Checks for duplicate variable names",
		"filetype":                      "Checks for deprecated FileType usage",
		"function-docstring":            "Checks for missing function docstrings",
		"function-docstring-args":       "Checks function docstring documents args",
		"function-docstring-header":     "Checks function docstring header format",
		"function-docstring-return":     "Checks function docstring documents return",
		"git-repository":                "Checks for deprecated git_repository",
		"http-archive":                  "Checks for deprecated http_archive",
		"integer-division":              "Checks for / between integers, which is float division",
		"keyword-positional-params":     "Checks for positional parameters passed by keyword",
		"load":                          "Checks for unused load statements",
		"make-location":                 "Checks for deprecated $(location) and $(locations)",
		"module-docstring":              "Checks for missing module docstrings",
		"name-conventions":              "Checks naming conventions",
		"native-android":                "Checks for native android_* rules",
		"native-build":                  "Checks for native.existing_rules usage",
		"native-package":                "Checks for native.package usage",
		"native-proto":                  "Checks for native proto_* rules",
		"native-py":                     "Checks for native py_* rules",
		"no-effect":                     "Checks for statements with no effect",
		"output-group":                  "Checks for deprecated OutputGroupInfo",
		"overly-nested-depset":          "Checks for deeply nested depsets",
		"package-name":                  "Checks for deprecated PACKAGE_NAME",
		"package-on-top":                "Checks that package() is at top",
		"positional-args":               "Checks for too many positional args",
		"print":                         "Checks for print statements",
		"provider-params":               "Checks provider parameter usage",
		"redefined-variable":            "Checks for variable redefinition",
		"repository-name":               "Checks for deprecated REPOSITORY_NAME",
		"return-value":                  "Checks for return value issues",
		"rule-impl-return":              "Checks rule implementation return value",
		"string-iteration":              "Checks for string iteration compatibility",
		"uninitialized":                 "Checks for uninitialized variables",
		"unnamed-macro":                 "Checks for unnamed macro definitions",
		"unreachable":                   "Checks for unreachable code",
		"unsorted-dict-items":           "Checks for unsorted dictionary items",
		"unused-variable":               "Checks for unused variables",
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
	return "https://github.com/bazel-contrib/buildtools/blob/main/WARNINGS.md#" + name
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
