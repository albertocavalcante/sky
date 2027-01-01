package lintrules

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/albertocavalcante/starlark-cst-go/ast"
	"github.com/albertocavalcante/starlark-cst-go/parser"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
	hir "github.com/albertocavalcante/starlark-hir-go"
	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/hirhost"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"github.com/albertocavalcante/sky/internal/starlark/treewalk"
)

// PolicyCategory is the category of every rule made from a project's policy.
const PolicyCategory = "policy"

// Policies returns one rule for each policy of a project.
func Policies(policies []linter.Policy, host builtins.EnvironmentProvider) []*linter.Rule {
	rules := make([]*linter.Rule, len(policies))
	for i, policy := range policies {
		rules[i] = policyRule(policy, host)
	}
	return rules
}

// calls are the calls of one file whose function is a name or a dotted name,
// and the model that says what those names refer to.
type calls struct {
	all     []namedCall
	loads   []*build.LoadStmt
	lambdas map[string]bool // names that the file assigns a lambda at the top
	model   *hir.Model      // built for the first call that needs it
	host    map[string]bool // the names of the host
}

type namedCall struct {
	name string
	root *build.Ident
	expr *build.CallExpr
}

func policyRule(policy linter.Policy, host builtins.EnvironmentProvider) *linter.Rule {
	severity := linter.SeverityWarning
	if policy.HasSeverity {
		severity = policy.Severity
	}
	// A finding is one line in most formats.
	policy.Message = linter.InertLine(policy.Message)
	rule := &linter.Rule{
		Name:     policy.ID,
		Category: PolicyCategory,
		Severity: severity,
		Doc:      linter.InertLine(policyDoc(policy) + policyPaths(policy) + " " + policy.Message),
	}
	rule.Run = func(p *linter.Pass) (any, error) {
		if !policy.AppliesTo(p.FilePath) {
			return nil, nil
		}
		report := func(at build.Expr, message string) {
			start, end := at.Span()
			p.Report(linter.Finding{
				Rule: rule.Name, Category: rule.Category, Severity: rule.Severity, Message: message,
				Line: start.Line, Column: start.LineRune, EndLine: end.Line, EndColumn: end.LineRune,
			})
		}
		found := linter.Shared(p, func() *calls { return namedCalls(p.File) })
		if policy.Load != "" {
			bannedLoad(found.loads, policy, report)
			return nil, nil
		}
		for _, call := range found.all {
			if cancelled(p) {
				return nil, p.Context.Err()
			}
			if matched, _ := path.Match(policy.Call, call.name); !matched {
				continue
			}
			if found.isFilesOwn(p, host, call, policy) {
				continue
			}
			if len(policy.Args) == 0 {
				report(call.expr.X, policy.Message)
				continue
			}
			if missing := MissingArgs(call.expr, policy.Args); len(missing) > 0 {
				message := fmt.Sprintf("%s is missing %s.", call.name, strings.Join(missing, ", "))
				if policy.Message != "" {
					message += " " + policy.Message
				}
				report(call.expr.X, message)
			}
		}
		return nil, nil
	}
	return rule
}

func policyPaths(policy linter.Policy) string {
	var doc strings.Builder
	if len(policy.Paths) > 0 {
		doc.WriteString(" Paths:")
		for _, p := range policy.Paths {
			fmt.Fprintf(&doc, " %q", strings.Join(p, "/"))
		}
	}
	if len(policy.ExcludePaths) > 0 {
		doc.WriteString(" Excluded paths:")
		for _, p := range policy.ExcludePaths {
			fmt.Fprintf(&doc, " %q", strings.Join(p, "/"))
		}
	}
	return doc.String()
}

func policyDoc(policy linter.Policy) string {
	switch {
	case policy.Load != "" && len(policy.Symbols) > 0:
		return fmt.Sprintf("Project policy: do not load %s from %q.", strings.Join(policy.Symbols, ", "), policy.Load)
	case policy.Load != "":
		return fmt.Sprintf("Project policy: do not load %q.", policy.Load)
	case len(policy.Args) > 0:
		return fmt.Sprintf("Project policy: every call of %s sets %s.", policy.Call, strings.Join(policy.Args, ", "))
	}
	return fmt.Sprintf("Project policy: do not call %s.", policy.Call)
}

func bannedLoad(loads []*build.LoadStmt, policy linter.Policy, report func(build.Expr, string)) {
	for _, load := range loads {
		if load.Module.Value != policy.Load {
			continue
		}
		if len(policy.Symbols) == 0 {
			report(load.Module, policy.Message)
			continue
		}
		// From is the name in the loaded module, To the name in this file.
		for _, from := range load.From {
			if slices.Contains(policy.Symbols, from.Name) {
				report(from, policy.Message)
			}
		}
	}
}

// namedCalls reads the file once for all policies: its calls, its loads, which
// the Buildtools parser also reads below the top level, and its lambdas.
func namedCalls(file *build.File) *calls {
	found := &calls{lambdas: map[string]bool{}}
	for _, stmt := range file.Stmt {
		if assign, ok := stmt.(*build.AssignExpr); ok {
			if name, ok := assign.LHS.(*build.Ident); ok {
				if _, lambda := unparen(assign.RHS).(*build.LambdaExpr); lambda {
					found.lambdas[name.Name] = true
				}
			}
		}
	}
	treewalk.Walk(file, func(node build.Expr, _ []build.Expr) {
		if load, ok := node.(*build.LoadStmt); ok {
			found.loads = append(found.loads, load)
		}
		call, ok := node.(*build.CallExpr)
		if !ok {
			return
		}
		if name, root, ok := CallName(call); ok {
			found.all = append(found.all, namedCall{name: name, root: root, expr: call})
		}
	})
	return found
}

// CallName returns the written name of the function of a call, such as
// "genrule" or "native.cc_library", and its first identifier. A call of
// anything else, such as the result of a call, has none.
func CallName(call *build.CallExpr) (string, *build.Ident, bool) {
	var parts []string
	x := unparen(call.X)
	for {
		dot, ok := x.(*build.DotExpr)
		if !ok {
			break
		}
		parts = append(parts, dot.Name)
		x = unparen(dot.X)
	}
	root, ok := x.(*build.Ident)
	if !ok {
		return "", nil, false
	}
	parts = append(parts, root.Name)
	slices.Reverse(parts)
	return strings.Join(parts, "."), root, true
}

// isFilesOwn reports whether the call is of something that the file itself
// supplies, so that a pattern does not mean it.
func (c *calls) isFilesOwn(p *linter.Pass, host builtins.EnvironmentProvider, call namedCall, policy linter.Policy) bool {
	if c.model == nil {
		var names hir.Host
		if host != nil {
			if env, known := host.Environment(p.Dialect, p.FileKind); known {
				names = hirhost.Of(env)
			}
		}
		c.host = make(map[string]bool, len(names.Names))
		for _, name := range names.Names {
			c.host[name] = true
		}
		// The tree of a file with a syntax error still has its bindings.
		tree := parser.ParseFile(p.Content)
		file, ok := ast.AsFile(tree.Root())
		if !ok {
			return false
		}
		c.model = hir.New(file, "", names)
	}
	start, end := call.root.Span()
	symbol, bound := c.model.SymbolAt(syntax.Span{Start: start.Byte, End: end.Byte})
	if !bound || symbol.Kind == hir.SymbolBuiltin {
		return false
	}
	// A loaded name is what a ban is about, such as a wrapper of a built-in,
	// unless the project says that such wrappers are fine.
	if len(policy.Args) == 0 && symbol.Kind == hir.SymbolLoaded {
		return policy.AllowLoaded
	}
	// A dotted pattern names a member, such as ctx.actions.run of a parameter.
	// Only a name that hides one of the host, such as native, is something else.
	if strings.Contains(policy.Call, ".") {
		return c.host[call.root.Name]
	}
	// A ban skips every other name that the file binds, such as its own function.
	if len(policy.Args) == 0 {
		return true
	}
	// A function that this file defines has its own signature.
	switch symbol.Kind {
	case hir.SymbolFunction, hir.SymbolParam, hir.SymbolLocal:
		return true
	}
	return symbol.Kind == hir.SymbolGlobal && c.lambdas[call.root.Name]
}

func unparen(x build.Expr) build.Expr {
	for {
		paren, ok := x.(*build.ParenExpr)
		if !ok {
			return x
		}
		x = paren.X
	}
}

// MissingArgs returns the required arguments that the call certainly does not
// pass. A positional or unpacked argument may be any of them.
func MissingArgs(call *build.CallExpr, required []string) []string {
	passed := map[string]bool{}
	for _, arg := range call.List {
		assign, ok := arg.(*build.AssignExpr)
		if !ok {
			return nil
		}
		if name, ok := assign.LHS.(*build.Ident); ok {
			passed[name.Name] = true
		}
	}
	var missing []string
	for _, name := range required {
		if !passed[name] {
			missing = append(missing, name)
		}
	}
	return missing
}
