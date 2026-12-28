package lsp

import (
	"cmp"
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	"github.com/albertocavalcante/starlark-cst-go/syntax"
	hir "github.com/albertocavalcante/starlark-hir-go"
	"github.com/albertocavalcante/starlark-hir-go/types"
	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/mdfence"
	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/docgen"
)

func (s *Server) handleHover(ctx context.Context, params json.RawMessage, snap *definitionSnapshot) (any, error) {
	var p protocol.HoverParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}

	if snap == nil {
		snap = s.captureDefinition(p.TextDocument.Uri)
	}
	doc := snap.caller
	if doc == nil {
		return nil, nil
	}

	path := uriToPath(p.TextDocument.Uri)

	// Find the word at the cursor position
	word := getWordAtPosition(doc.Content, int(p.Position.Line), int(p.Position.Character))
	if word == "" {
		return nil, nil
	}

	s.logger.Printf("hover: %s @ %d:%d -> %q", path, p.Position.Line, p.Position.Character, word)

	if hover := keywordHover(doc, word, p.Position); hover != nil {
		return hover, nil
	}

	names, err := doc.names(path, classify(s.classifier, path).FileKind)
	if err != nil {
		// An incomplete buffer can hide a binding that shadows a builtin.
		// Only offer help for a function we can still resolve in this buffer.
		if hover := s.recoveredFunctionHover(doc, path, word, p.Position); hover != nil {
			return hover, nil
		}
		return nil, nil
	}

	defined, isDefined := s.definedDialect(path)
	if name, at := memberAt(names, doc.lineIndex(), word, p.Position); at != nil {
		if isDefined {
			if text := defined.hover(name); text != "" {
				return markdownHover(text, *at), nil
			}
		}
		if text := s.moduleMemberHover(p.TextDocument.Uri, name); text != "" {
			return markdownHover(text, *at), nil
		}
	}

	target, local, occurrence := bindingAt(names, doc.lineIndex(), word, p.Position)
	if occurrence == nil {
		return nil, nil
	}

	var markdown string
	typed, once, err := s.typeOfName(ctx, doc, *occurrence)
	if err != nil {
		return nil, &ResponseError{Code: CodeRequestCancelled, Message: "hover request cancelled"}
	}
	if local {
		markdown = localBindingHover(names, target, word)
		if typed != nil {
			markdown = mdfence.Starlark(declarationText(word, typed)) + "\n" + markdown
		}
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
		moduleDoc, err := doc.moduleDocs(path, s.checkerFor(path).Types())
		if err != nil {
			s.logger.Printf("hover: docgen error: %v", err)
			return nil, nil
		}

		markdown = documentedHover(withGlobalType(moduleDoc, word, typed, once), word, word)
	}

	// A name that only a load binds has its documentation in the loaded file.
	if load, ok := target.(*build.LoadStmt); ok && markdown == "" && names.all.counts[names.file][word] == 1 {
		if markdown, err = s.loadedHover(snap, load, word); err != nil {
			return nil, err
		}
	}

	if markdown == "" {
		return nil, nil // No documentation found
	}

	return markdownHover(markdown, *occurrence), nil
}

// documentedHover describes the function or global called name, and calls it
// local. A global that is unpacked with others keeps the names of its file.
func documentedHover(module *docgen.ModuleDoc, name, local string) string {
	for _, fn := range module.Functions {
		if fn.Name == name {
			fn.Name = local
			return formatFunctionHover(fn)
		}
	}
	for _, g := range module.Globals {
		if g.Name == name {
			g.Name = local
			return formatGlobalHover(g)
		}
	}
	return ""
}

// withGlobalType returns module with the type of the global called name, unless
// that has an annotation. The documentation has one value for each global, so a
// type does not go with it if the file assigns the name more than once.
func withGlobalType(module *docgen.ModuleDoc, name string, t types.Type, once bool) *docgen.ModuleDoc {
	i := slices.IndexFunc(module.Globals, func(g docgen.GlobalDoc) bool { return g.Name == name })
	if t == nil || !once || i < 0 || module.Globals[i].Type != "" {
		return module
	}
	out := *module
	out.Globals = slices.Clone(module.Globals)
	g := &out.Globals[i]
	if _, isFunction := t.(*types.Function); g.Target == "" && !isFunction {
		g.Type = simplified(t).String()
	} else {
		// The type of a function or of a part of a value has a line of its own.
		g.Target = declarationText(name, t) + "\n" + cmp.Or(g.Target, name)
	}
	return &out
}

// loadedHover describes the declaration that load binds to local.
func (s *Server) loadedHover(snap *definitionSnapshot, load *build.LoadStmt, local string) (markdown string, err error) {
	i := slices.IndexFunc(load.To, func(id *build.Ident) bool { return id.Name == local })
	if i < 0 || i >= len(load.From) {
		return "", nil
	}
	name := load.From[i].Name
	err = s.withLoadedDocument(snap, load.Module.Value, func(doc *Document, source string) {
		if node, _ := s.declarationNode(doc, source, name); node == nil {
			return
		}
		if module, err := doc.moduleDocs(source, s.checkerFor(source).Types()); err == nil {
			markdown = documentedHover(module, name, local)
		}
	})
	if err != nil {
		return "", err
	}
	return markdown, nil
}

// recoveredFunctionHover uses the error-tolerant tree for binding identity,
// then asks the normal documentation parser to validate just that declaration.
func (s *Server) recoveredFunctionHover(doc *Document, path, word string, pos protocol.Position) *protocol.Hover {
	parsed := doc.syntaxTree()
	src, bom := parsed.text, parsed.bom
	offset := positionToOffset(doc.Content, int(pos.Line), int(pos.Character))
	start := len(strings.TrimRightFunc(doc.Content[:offset], isIdentRune))
	if start < bom {
		return nil
	}
	lines := doc.lineIndex()
	occurrence := protocol.Range{Start: lines.position(start), End: lines.position(start + len(word))}
	if pos.Character > occurrence.End.Character {
		return nil
	}

	if !parsed.ok {
		return nil
	}
	model := doc.semanticModel(s.hostFor(doc.URI))
	sym, ok := model.SymbolAt(syntax.Span{Start: start - bom, End: start - bom + len(word)})
	if !ok || sym.Kind != hir.SymbolFunction || sym.Name != word {
		return nil
	}
	defs := model.Definitions(sym)
	if len(defs) != 1 {
		return nil
	}
	for _, stmt := range parsed.file.Statements() {
		def, ok := stmt.Def()
		if !ok || def.NameSpan() != defs[0].Span {
			continue
		}
		// The def node covers the header. Its enclosing statement also
		// contains the suite, including the docstring.
		span := stmt.Node().Span()
		mod, err := docgen.ExtractFile(path, []byte(src[span.Start:span.End]), docgen.Options{
			IncludePrivate: true, Types: s.checkerFor(path).Types(),
		})
		if err != nil || len(mod.Functions) != 1 || mod.Functions[0].Name != word {
			return nil
		}
		return markdownHover(formatFunctionHover(mod.Functions[0]), occurrence)
	}
	return nil
}

// dialectNote explains builtin help in files that Bazel and Buck2 name
// alike. Show only marker names, never their absolute paths.
func dialectNote(path string, c classifier.Classification) string {
	if (filepath.Ext(path) != ".bzl" && filepath.Base(path) != "BUILD") || c.Reason.By == "" {
		return ""
	}
	var host string
	switch c.Dialect {
	case "bazel":
		host = "Bazel"
	case "buck2":
		host = "Buck2"
	default:
		return ""
	}

	const override = " Set `dialect.rules` in `sky.toml` to choose the host."
	var conflict string
	if len(c.Reason.Conflict) != 0 {
		var files []string
		for _, file := range c.Reason.Conflict {
			files = append(files, mdfence.Code(filepath.Base(file)))
		}
		conflict = strings.Join(files, " and ") + " conflict. "
	}
	switch c.Ownership {
	case "conflicting":
		return "\n\n" + conflict + "Sky assumes " + host + "." + override
	case "unowned":
		return "\n\nSky assumes " + host + " from the file name." + override
	case "uncertain":
		if c.Unsure {
			return "\n\n" + conflict + "Sky is using " + host + " provisionally. Check the dialect configuration."
		}
		return "\n\nSky assumes " + host + " from the file name because it cannot check project markers."
	}
	var source string
	switch c.Reason.By {
	case "marker":
		source = filepath.Base(c.Reason.File)
	case "rule":
		source = c.Reason.Rule
	case "default":
		source = "dialect.default"
	default:
		return ""
	}
	return "\n\nSky chose " + host + " from " + mdfence.Code(source) + "."
}

// moduleMemberHover describes a member of a predeclared module. Without
// parameter data or documentation, a method's empty signature is unknown.
func (s *Server) moduleMemberHover(uri, name string) string {
	split := strings.LastIndexByte(name, '.')
	if split < 0 {
		return ""
	}
	path := uriToPath(uri)
	class := classify(s.classifier, path)
	module, ok := s.moduleOf(uri, s.modulesFor(uri, class.Dialect, class.FileKind), name[:split])
	if !ok {
		return ""
	}
	member := name[split+1:]
	for _, method := range module.Methods {
		if method.Name == member && (len(method.Params) > 0 || method.Doc != "") {
			method.Name = name
			return formatBuiltinFunctionHover(method) + dialectNote(path, class)
		}
	}
	for _, field := range module.Fields {
		if field.Name == member {
			field.Name = name
			return formatBuiltinGlobalHover(field) + dialectNote(path, class)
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
func localBindingHover(names *fileNames, target build.Expr, word string) string {
	text := "Local binding `" + word + "`"
	if names.textBindings[target] {
		text += " declared with a string literal"
	}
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

// formatFunctionHover formats a FunctionDoc as Markdown for hover display.
func formatFunctionHover(fn docgen.FunctionDoc) string {
	fn.Params = slices.Clone(fn.Params)
	for i := range fn.Params {
		fn.Params[i].Default = hoverDefault(fn.Params[i].Default)
	}
	var b strings.Builder
	b.WriteString(mdfence.Starlark(docgen.Signature(fn)) + "\n")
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
			b.WriteString("\n**Example:**\n" + mdfence.Starlark(fn.Parsed.Example))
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
	return mdfence.Starlark(target + " = " + hoverDefault(g.Value))
}

// getBuiltinHover returns hover markdown for a builtin symbol from the provider.
// Uses dialect/kind detection based on the document URI to return appropriate builtins.
func (s *Server) getBuiltinHover(word string, uri string) string {
	if s.builtins == nil {
		return ""
	}

	// Get dialect and file kind from URI
	path := uriToPath(uri)
	class := classify(s.classifier, path)
	dialect, kind := class.Dialect, class.FileKind

	provider := s.providerFor(uri)
	b, err := provider.Builtins(dialect, kind)
	if err == nil {
		if hover := formatBuiltinHover(b, word); hover != "" {
			return hover + dialectNote(path, class)
		}
	}
	if fallback, ok := provider.(builtins.HoverFallback); ok {
		if hover := formatBuiltinHover(fallback.HoverFallback(dialect, kind, word), word); hover != "" {
			return hover + dialectNote(path, class)
		}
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
	b.WriteString(mdfence.Starlark(signatureText(fn)) + "\n")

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
	b.WriteString(mdfence.Starlark("type "+typ.Name) + "\n")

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
	target := g.Name
	if g.Type != "" {
		target += ": " + g.Type
	}
	b.WriteString(mdfence.Starlark(target) + "\n")

	// Documentation
	if g.Doc != "" {
		b.WriteString(g.Doc)
		b.WriteString("\n")
	}

	return b.String()
}
