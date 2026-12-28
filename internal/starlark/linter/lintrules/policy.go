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
	all   []namedCall
	model *hir.Model // built for the first call that needs it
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
	rule := &linter.Rule{
		Name:     policy.ID,
		Category: PolicyCategory,
		Severity: severity,
		Doc:      policyDoc(policy),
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
			kind, bound := found.binding(p, host, call.root)
			if len(policy.Args) == 0 {
				// A ban is about what the host or nothing in this file supplies. A
				// name that the file binds, such as a wrapper loaded under the name
				// of a built-in, is another function.
				if !bound || kind == hir.SymbolBuiltin {
					report(call.expr.X, policy.Message)
				}
				continue
			}
			// A function that this file defines has its own signature.
			if bound && (kind == hir.SymbolFunction || kind == hir.SymbolParam || kind == hir.SymbolLocal) {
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
	for _, stmt := range file.Stmt {
		load, ok := stmt.(*build.LoadStmt)
		if !ok || load.Module.Value != policy.Load {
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

func namedCalls(file *build.File) *calls {
	found := &calls{}
	treewalk.Walk(file, func(node build.Expr, _ []build.Expr) {
		call, ok := node.(*build.CallExpr)
		if !ok {
			return
		}
		var parts []string
		x := call.X
		for {
			dot, ok := x.(*build.DotExpr)
			if !ok {
				break
			}
			parts = append(parts, dot.Name)
			x = dot.X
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

// binding returns what the name at root refers to. It reports false for a name
// that neither the file nor the host binds.
func (c *calls) binding(p *linter.Pass, host builtins.EnvironmentProvider, root *build.Ident) (hir.SymbolKind, bool) {
	if c.model == nil {
		var names hir.Host
		if host != nil {
			if env, known := host.Environment(p.Dialect, p.FileKind); known {
				names = hirhost.Of(env)
			}
		}
		// The tree of a file with a syntax error still has its bindings.
		tree := parser.ParseFile(p.Content)
		file, ok := ast.AsFile(tree.Root())
		if !ok {
			return 0, false
		}
		c.model = hir.New(file, "", names)
	}
	start, end := root.Span()
	symbol, ok := c.model.SymbolAt(syntax.Span{Start: start.Byte, End: end.Byte})
	return symbol.Kind, ok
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
