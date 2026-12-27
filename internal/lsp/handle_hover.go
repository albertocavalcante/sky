package lsp

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/mdfence"
	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/docgen"
	"github.com/albertocavalcante/sky/internal/starlark/treewalk"
)

func (s *Server) handleHover(ctx context.Context, params json.RawMessage) (any, error) {
	var p protocol.HoverParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}

	s.mu.RLock()
	doc, ok := s.documents[p.TextDocument.Uri]
	s.mu.RUnlock()

	if !ok {
		return nil, nil
	}

	path := uriToPath(p.TextDocument.Uri)

	// Find the word at the cursor position
	word := getWordAtPosition(doc.Content, int(p.Position.Line), int(p.Position.Character))
	if word == "" {
		return nil, nil
	}

	s.logger.Printf("hover: %s @ %d:%d -> %q", path, p.Position.Line, p.Position.Character, word)

	file, err := doc.parse(path, classify(s.classifier, path).FileKind)
	if err != nil {
		// An incomplete buffer can hide a local binding that shadows a builtin.
		return nil, nil
	}

	defined, isDefined := s.definedDialect(path)
	if name, at := memberAt(file, doc.lineIndex(), word, p.Position); at != nil {
		if isDefined {
			if text := defined.hover(name); text != "" {
				return markdownHover(text, *at), nil
			}
		}
		if text := s.moduleMemberHover(p.TextDocument.Uri, name); text != "" {
			return markdownHover(text, *at), nil
		}
	}

	target, local, occurrence := bindingAt(file, doc.lineIndex(), word, p.Position)
	if occurrence == nil {
		return nil, nil
	}

	var markdown string
	if local {
		markdown = localBindingHover(file, target, word)
	}
	// Even undocumented bindings (for example, imports) shadow builtins.
	if target == nil && isDefined {
		markdown = defined.hover(word)
	}
	if target == nil && markdown == "" && s.builtins != nil {
		markdown = s.getBuiltinHover(word, p.TextDocument.Uri)
	}

	// Look up module documentation for functions and globals.
	if markdown == "" {
		// Extract documentation
		moduleDoc, err := docgen.ExtractFile(path, []byte(doc.Content), docgen.Options{
			IncludePrivate: true, Types: s.checkerFor(path).Types()})
		if err != nil {
			s.logger.Printf("hover: docgen error: %v", err)
			return nil, nil
		}

		// Check functions
		for _, fn := range moduleDoc.Functions {
			if fn.Name == word {
				markdown = formatFunctionHover(fn)
				break
			}
		}

		// Check globals if not found in functions
		if markdown == "" {
			for _, g := range moduleDoc.Globals {
				if g.Name == word {
					markdown = formatGlobalHover(g)
					break
				}
			}
		}
	}

	if markdown == "" {
		return nil, nil // No documentation found
	}

	return markdownHover(markdown, *occurrence), nil
}

// moduleMemberHover describes a member of a predeclared module. Without
// parameter data or documentation, a method's empty signature is unknown.
func (s *Server) moduleMemberHover(uri, name string) string {
	split := strings.LastIndexByte(name, '.')
	if split < 0 {
		return ""
	}
	module, ok := s.moduleOf(uri, s.documentModules(uri), name[:split])
	if !ok {
		return ""
	}
	member := name[split+1:]
	for _, method := range module.Methods {
		if method.Name == member && (len(method.Params) > 0 || method.Doc != "") {
			method.Name = name
			return formatBuiltinFunctionHover(method)
		}
	}
	for _, field := range module.Fields {
		if field.Name == member {
			field.Name = name
			return formatBuiltinGlobalHover(field)
		}
	}
	return ""
}

func markdownHover(markdown string, at protocol.Range) *protocol.Hover {
	return &protocol.Hover{
		Range: at,
		Contents: protocol.Or_ArrMarkedString_MarkedString_MarkupContent{Value: protocol.MarkupContent{
			Kind:  protocol.MarkupKindMarkdown,
			Value: markdown},
		},
	}
}

// A declaration describes the binding, not its value after reassignment.
func localBindingHover(file *build.File, target build.Expr, word string) string {
	text := "Local binding `" + word + "`"
	treewalk.Walk(file, func(node build.Expr, _ []build.Expr) {
		assign, ok := node.(*build.AssignExpr)
		if !ok || assign.LHS != target || assign.Op != "=" {
			return
		}
		if _, ok := assign.RHS.(*build.StringExpr); ok {
			text += " declared with a string literal"
		}
	})
	return text
}

// hoverDefaultLimit bounds each default expression in a hover signature, in runes.
const hoverDefaultLimit = 80

func hoverDefault(s string) string {
	r := []rune(s)
	if len(r) > hoverDefaultLimit {
		return string(r[:hoverDefaultLimit-3]) + "..."
	}
	return s
}

func hoverCodeBlock(content string) string {
	fence := mdfence.Fence(content)
	return fence + "python\n" + content + "\n" + fence + "\n"
}

// formatFunctionHover formats a FunctionDoc as Markdown for hover display.
func formatFunctionHover(fn docgen.FunctionDoc) string {
	fn.Params = slices.Clone(fn.Params)
	for i := range fn.Params {
		fn.Params[i].Default = hoverDefault(fn.Params[i].Default)
	}
	var b strings.Builder
	b.WriteString(hoverCodeBlock(docgen.Signature(fn)) + "\n")
	if fn.Parsed != nil && fn.Parsed.Summary != "" {
		b.WriteString(docgen.EscapeMarkdown(fn.Parsed.Summary) + "\n")
		if fn.Parsed.Description != "" {
			b.WriteString("\n" + docgen.EscapeMarkdown(fn.Parsed.Description) + "\n")
		}
		if len(fn.Parsed.Args) > 0 || fn.Parsed.ArgsText != "" {
			b.WriteString("\n**Args:**\n")
			if fn.Parsed.ArgsText != "" {
				b.WriteString(docgen.EscapeMarkdown(fn.Parsed.ArgsText) + "\n")
			}
			seen := make(map[string]bool)
			var names []string
			for _, p := range fn.Params {
				if _, ok := fn.Parsed.Args[p.Name]; ok && !seen[p.Name] {
					names = append(names, p.Name)
					seen[p.Name] = true
				}
			}
			var extra []string
			for name := range fn.Parsed.Args {
				if !seen[name] {
					extra = append(extra, name)
				}
			}
			slices.Sort(extra)
			names = append(names, extra...)
			for _, name := range names {
				b.WriteString("- " + mdfence.Code(name) + ": " + docgen.EscapeInlineMarkdown(fn.Parsed.Args[name]) + "\n")
			}
		}
		if fn.Parsed.Returns != "" {
			b.WriteString("\n**Returns:** " + docgen.EscapeInlineMarkdown(fn.Parsed.Returns) + "\n")
		}
		if fn.Parsed.Yields != "" {
			b.WriteString("\n**Yields:** " + docgen.EscapeInlineMarkdown(fn.Parsed.Yields) + "\n")
		}
		if fn.Parsed.Example != "" {
			b.WriteString("\n**Example:**\n" + hoverCodeBlock(fn.Parsed.Example))
		}
	} else if fn.Docstring != "" {
		b.WriteString(docgen.EscapeMarkdown(fn.Docstring) + "\n")
	}
	return b.String()
}

func formatGlobalHover(g docgen.GlobalDoc) string {
	target := cmp.Or(g.Target, g.Name)
	if g.Type != "" && g.Target == "" {
		target += ": " + g.Type
	}
	return hoverCodeBlock(target + " = " + hoverDefault(g.Value))
}

// getBuiltinHover returns hover markdown for a builtin symbol from the provider.
// Uses dialect/kind detection based on the document URI to return appropriate builtins.
func (s *Server) getBuiltinHover(word string, uri string) string {
	if s.builtins == nil {
		return ""
	}

	// Get dialect and file kind from URI
	dialect, kind := s.getDialectAndKind(uri)

	b, err := s.providerFor(uri).Builtins(dialect, kind)
	if err == nil {
		if hover := formatBuiltinHover(b, word); hover != "" {
			return hover
		}
	}
	if fallback, ok := s.builtins.(builtins.HoverFallback); ok {
		return formatBuiltinHover(fallback.HoverFallback(dialect, kind, word), word)
	}
	return ""
}

func formatBuiltinHover(b builtins.Builtins, word string) string {
	// Check builtin functions
	for _, fn := range b.Functions {
		if fn.Name == word {
			return formatBuiltinFunctionHover(fn)
		}
	}

	// Check builtin types
	for _, typ := range b.Types {
		if typ.Name == word {
			return formatBuiltinTypeHover(typ)
		}
	}

	// Check builtin globals
	for _, g := range b.Globals {
		if g.Name == word {
			return formatBuiltinGlobalHover(g)
		}
	}

	return ""
}

// formatBuiltinFunctionHover formats a builtin function signature for hover.
func formatBuiltinFunctionHover(fn builtins.Signature) string {
	var b strings.Builder

	// Signature
	b.WriteString("```python\n")
	b.WriteString(signatureText(fn))
	b.WriteString("\n```\n\n")

	// Documentation
	if fn.Doc != "" {
		b.WriteString(fn.Doc)
		b.WriteString("\n")
	}

	return b.String()
}

// signatureText writes a signature as in Starlark, on one line.
func signatureText(fn builtins.Signature) string {
	var b strings.Builder
	b.WriteString(fn.Name)
	b.WriteString("(")
	for i, p := range fn.Params {
		if i > 0 {
			b.WriteString(", ")
		}
		if p.Variadic {
			b.WriteString("*")
		}
		if p.KWArgs {
			b.WriteString("**")
		}
		b.WriteString(p.Name)
		if p.Type != "" {
			b.WriteString(": ")
			b.WriteString(p.Type)
		}
		if p.Default != "" {
			b.WriteString(" = ")
			b.WriteString(p.Default)
		}
	}
	b.WriteString(")")
	if fn.ReturnType != "" {
		b.WriteString(" -> ")
		b.WriteString(fn.ReturnType)
	}
	return b.String()
}

// formatBuiltinTypeHover formats a builtin type definition for hover.
func formatBuiltinTypeHover(typ builtins.TypeDef) string {
	var b strings.Builder

	// Type header
	b.WriteString("```python\n")
	b.WriteString("type ")
	b.WriteString(typ.Name)
	b.WriteString("\n```\n\n")

	// Documentation
	if typ.Doc != "" {
		b.WriteString(typ.Doc)
		b.WriteString("\n")
	}

	// Fields
	if len(typ.Fields) > 0 {
		b.WriteString("\n**Fields:**\n")
		for _, f := range typ.Fields {
			b.WriteString("- `")
			b.WriteString(f.Name)
			b.WriteString("`")
			if f.Type != "" {
				b.WriteString(": ")
				b.WriteString(f.Type)
			}
			if f.Doc != "" {
				b.WriteString(" - ")
				b.WriteString(f.Doc)
			}
			b.WriteString("\n")
		}
	}

	// Methods
	if len(typ.Methods) > 0 {
		b.WriteString("\n**Methods:**\n")
		for _, m := range typ.Methods {
			b.WriteString("- `")
			b.WriteString(m.Name)
			b.WriteString("()`")
			if m.Doc != "" {
				b.WriteString(" - ")
				b.WriteString(m.Doc)
			}
			b.WriteString("\n")
		}
	}

	return b.String()
}

// formatBuiltinGlobalHover formats a builtin global/constant for hover.
func formatBuiltinGlobalHover(g builtins.Field) string {
	var b strings.Builder

	// Global
	b.WriteString("```python\n")
	b.WriteString(g.Name)
	if g.Type != "" {
		b.WriteString(": ")
		b.WriteString(g.Type)
	}
	b.WriteString("\n```\n\n")

	// Documentation
	if g.Doc != "" {
		b.WriteString(g.Doc)
		b.WriteString("\n")
	}

	return b.String()
}
