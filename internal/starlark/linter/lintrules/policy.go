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
	lambdas map[string]bool // names that the file assigns a lambda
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
	policy.Message = strings.Join(strings.Fields(policy.Message), " ")
	rule := &linter.Rule{
		Name:     policy.ID,
		Category: PolicyCategory,
		Severity: severity,
		Doc:      strings.TrimSpace(policyDoc(policy) + " " + policy.Message),
	}
	rule.Run = func(p *linter.Pass) (any, error) {
		report := func(at build.Expr, message string) {
			start, end := at.Span()
			p.Report(linter.Finding{
				Rule: rule.Name, Category: rule.Category, Severity: rule.Severity, Message: message,
				Line: start.Line, Column: start.LineRune, EndLine: end.Line, EndColumn: end.LineRune,
			})
		}
		if policy.Load != "" {
			bannedLoad(p.File, policy, report)
			return nil, nil
		}
		found := linter.Shared(p, func() *calls { return namedCalls(p.File) })
		for _, call := range found.all {
			if cancelled(p) {
				return nil, p.Context.Err()
			}
			if matched, _ := path.Match(policy.Call, call.name); !matched {
				continue
			}
			if found.isFilesOwn(p, host, call, len(policy.Args) == 0) {
				continue
			}
			if len(policy.Args) == 0 {
				report(call.expr.X, policy.Message)
				continue
			}
			if missing := missingArgs(call.expr, policy.Args); len(missing) > 0 {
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

func bannedLoad(file *build.File, policy linter.Policy, report func(build.Expr, string)) {
	// The Buildtools parser also reads a load that is not at the top level.
	treewalk.Walk(file, func(node build.Expr, _ []build.Expr) {
		load, ok := node.(*build.LoadStmt)
		if !ok || load.Module.Value != policy.Load {
			return
		}
		if len(policy.Symbols) == 0 {
			report(load.Module, policy.Message)
			return
		}
		// From is the name in the loaded module, To the name in this file.
		for _, from := range load.From {
			if slices.Contains(policy.Symbols, from.Name) {
				report(from, policy.Message)
			}
		}
	})
}

func namedCalls(file *build.File) *calls {
	found := &calls{lambdas: map[string]bool{}}
	treewalk.Walk(file, func(node build.Expr, _ []build.Expr) {
		if assign, ok := node.(*build.AssignExpr); ok {
			if name, ok := assign.LHS.(*build.Ident); ok {
				if _, lambda := unparen(assign.RHS).(*build.LambdaExpr); lambda {
					found.lambdas[name.Name] = true
				}
			}
		}
		call, ok := node.(*build.CallExpr)
		if !ok {
			return
		}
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
			return
		}
		parts = append(parts, root.Name)
		slices.Reverse(parts)
		found.all = append(found.all, namedCall{name: strings.Join(parts, "."), root: root, expr: call})
	})
	return found
}

// isFilesOwn reports whether the call is of something that the file itself
// supplies, so that a pattern does not mean it.
func (c *calls) isFilesOwn(p *linter.Pass, host builtins.EnvironmentProvider, call namedCall, ban bool) bool {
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
	// A dotted pattern names a member, such as ctx.actions.run of a parameter.
	// Only a name that hides one of the host, such as native, is something else.
	if strings.Contains(call.name, ".") {
		return c.host[call.root.Name]
	}
	// A ban skips every name that the file binds, such as a wrapper loaded under
	// the name of a built-in.
	if ban {
		return true
	}
	// A function that this file defines has its own signature.
	switch symbol.Kind {
	case hir.SymbolFunction, hir.SymbolParam, hir.SymbolLocal:
		return true
	}
	return c.lambdas[call.root.Name]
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

// missingArgs returns the required arguments that the call certainly does not
// pass. A positional or unpacked argument may be any of them.
func missingArgs(call *build.CallExpr, required []string) []string {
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
