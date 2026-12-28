package members

import (
	"github.com/albertocavalcante/starlark-cst-go/ast"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
	hir "github.com/albertocavalcante/starlark-hir-go"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
)

// ProviderField describes an instance member. Span covers the quoted key
// in the schema where its documentation was declared.
type ProviderField struct {
	Name, Doc string
	Span      syntax.Span
}

// Resolve both calls independently. An instance keyword alone says nothing
// about the constructor, and a schema key may be absent from this instance.
func providerFields(file ast.File, model *hir.Model, diagnostics []syntax.Diagnostic, instance ast.CallExpression, factory builtins.ProviderFactory) []ProviderField {
	if factory.Name == "" || factory.Fields == "" {
		return nil
	}
	constructor, ok := instance.Callee()
	if !ok || constructor.Kind() != syntax.KindIdentifierExpr {
		return nil
	}
	value, ok := uniqueAssignedValue(file, model, diagnostics, constructor.Node().Span())
	if !ok {
		return nil
	}
	declaration, ok := value.AsCall()
	if !ok {
		return nil
	}
	callee, ok := declaration.Callee()
	if !ok || !isBuiltin(model, callee, factory.Name) {
		return nil
	}

	schema := providerSchema(declaration, model, factory)
	if len(schema) == 0 {
		return nil
	}
	var fields []ProviderField
	for _, arg := range namedFields(instance) {
		field, ok := schema[arg.Name]
		if !ok {
			return nil
		}
		fields = append(fields, field)
	}
	return fields
}

func providerSchema(call ast.CallExpression, model *hir.Model, factory builtins.ProviderFactory) map[string]ProviderField {
	var fields map[string]ProviderField
	hasDoc := false
	for _, arg := range call.ArgumentNodes() {
		key, ok := arg.Name()
		if !ok {
			return nil
		}
		value, ok := arg.Value()
		if !ok {
			return nil
		}
		switch key.Text() {
		case factory.Fields:
			if fields != nil {
				return nil
			}
			dict, ok := value.AsDict()
			if !ok {
				return nil
			}
			fields = fieldDescriptions(dict)
			if fields == nil {
				return nil
			}
		case factory.Doc:
			if hasDoc {
				return nil
			}
			if _, literal := literalText(value); !literal {
				sym, ok := model.SymbolAt(value.Node().Span())
				if !ok || sym.Kind != hir.SymbolBuiltin || sym.Name != "None" {
					return nil
				}
			}
			hasDoc = true
		default:
			// A custom initializer can reinterpret even explicit keywords.
			return nil
		}
	}
	return fields
}

func fieldDescriptions(dict ast.DictExpression) map[string]ProviderField {
	entries := literalEntries(dict)
	if len(entries) == 0 {
		return nil
	}
	fields := make(map[string]ProviderField, len(entries))
	for _, entry := range entries {
		doc, ok := literalText(entry.Value)
		if !ok {
			return nil
		}
		fields[entry.Name] = ProviderField{Name: entry.Name, Doc: doc, Span: entry.Span}
	}
	return fields
}

type literalEntry struct {
	Field
	Value ast.Expression
}

// literalEntries preserves source order and rejects ambiguous schemas.
func literalEntries(dict ast.DictExpression) []literalEntry {
	if dict.Node().HasChildOfKind(syntax.KindComprehensionClause) {
		return nil
	}
	entries := dict.Entries()
	// Entries pairs expressions. Require separators too, so a set of
	// strings cannot be mistaken for a dictionary.
	colons := 0
	for child := range dict.Node().Children() {
		if token, ok := child.Token(); ok && token.Kind() == syntax.KindColon {
			colons++
		}
	}
	if colons != len(entries) {
		return nil
	}
	seen := make(map[string]bool, len(entries))
	fields := make([]literalEntry, 0, len(entries))
	for _, entry := range entries {
		name, ok := literalText(entry.Key)
		if !ok || name == "" || seen[name] {
			return nil
		}
		seen[name] = true
		fields = append(fields, literalEntry{Field: Field{Name: name, Span: entry.Key.Node().Span()}, Value: entry.Value})
	}
	return fields
}

func literalText(expr ast.Expression) (string, bool) {
	if expr.Kind() != syntax.KindLiteralExpr {
		return "", false
	}
	token, ok := expr.Node().FirstToken()
	if !ok || token.Kind() != syntax.KindString || token.Span() != expr.Node().Span() || !ordinaryString(token.Text()) {
		return "", false
	}
	return syntax.Unquote(token.Text())
}
