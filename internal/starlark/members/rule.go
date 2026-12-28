package members

import (
	"slices"
	"strings"

	"github.com/albertocavalcante/starlark-cst-go/ast"
	"github.com/albertocavalcante/starlark-cst-go/parser"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
	hir "github.com/albertocavalcante/starlark-hir-go"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/hirhost"
)

// RuleAttributes returns the explicitly declared public keywords of a rule.
// callee and the returned dictionary key spans use bytes in src without a BOM.
// The available attribute constructors come from this document's host modules.
func RuleAttributes(src []byte, callee syntax.Span, env builtins.Environment, modules []builtins.TypeDef) []Field {
	factory := env.RuleFactory
	if factory.Name == "" || factory.Module == "" {
		return nil
	}
	i := slices.IndexFunc(modules, func(m builtins.TypeDef) bool { return m.Name == factory.Module })
	if i < 0 {
		return nil
	}
	tree := parser.ParseFile(src)
	file, ok := ast.AsFile(tree.Root())
	if !ok {
		return nil
	}
	model := hir.New(file, "", hirhost.Of(env))
	sym, ok := model.SymbolAt(callee)
	if !ok || sym.Kind != hir.SymbolGlobal {
		return nil
	}
	value, ok := uniqueAssignedValue(file, model, tree.Diagnostics(), callee)
	if !ok {
		return nil
	}
	call, ok := value.AsCall()
	if !ok {
		return nil
	}
	fn, ok := call.Callee()
	if !ok || !isBuiltin(model, fn, factory.Name) {
		return nil
	}

	dict, ok := ruleSchema(call, factory)
	if !ok {
		return nil
	}
	entries := literalEntries(dict)
	var fields []Field
	for _, entry := range entries {
		if !attributeCall(model, entry.Value, modules[i]) {
			return nil
		}
		if factory.PrivatePrefix == "" || !strings.HasPrefix(entry.Name, factory.PrivatePrefix) {
			fields = append(fields, entry.Field)
		}
	}
	return fields
}

func isBuiltin(model *hir.Model, expr ast.Expression, name string) bool {
	if expr.Kind() != syntax.KindIdentifierExpr {
		return false
	}
	sym, ok := model.SymbolAt(expr.Node().Span())
	return ok && sym.Kind == hir.SymbolBuiltin && sym.Name == name
}

func attributeCall(model *hir.Model, expr ast.Expression, module builtins.TypeDef) bool {
	call, ok := expr.AsCall()
	if !ok {
		return false
	}
	callee, ok := call.Callee()
	if !ok {
		return false
	}
	selector, ok := callee.AsSelector()
	if !ok {
		return false
	}
	receiver, ok := selector.Receiver()
	if !ok || !isBuiltin(model, receiver, module.Name) {
		return false
	}
	name, ok := selector.Name()
	return ok && slices.ContainsFunc(module.Methods, func(m builtins.Signature) bool { return m.Name == name.Text() })
}

// An initializer or expansion can change which attributes are callable.
// Only accept additional arguments the host identifies as safe.
func ruleSchema(call ast.CallExpression, factory builtins.RuleFactory) (ast.DictExpression, bool) {
	var dict ast.DictExpression
	seen := map[string]bool{}
	for i, arg := range call.ArgumentNodes() {
		value, ok := arg.Value()
		if !ok {
			return dict, false
		}
		name := factory.Implementation
		if key, named := arg.Name(); named {
			name = key.Text()
		} else if i != 0 || arg.IsStarArg() || arg.IsKwargs() {
			return dict, false
		}
		if seen[name] {
			return dict, false
		}
		seen[name] = true
		switch name {
		case factory.Implementation:
			if value.Kind() != syntax.KindIdentifierExpr {
				return dict, false
			}
		case factory.Attributes:
			dict, ok = value.AsDict()
			if !ok {
				return dict, false
			}
		default:
			if !slices.Contains(factory.Options, name) {
				return dict, false
			}
		}
	}
	return dict, seen[factory.Implementation] && seen[factory.Attributes]
}
