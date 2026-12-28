package lsp

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/types"
)

// InlayHintConfig controls which inlay hints are displayed.
type InlayHintConfig struct {
	ShowVariableTypes  bool // Show types for variables
	ShowParameterTypes bool // Show types for function parameters
	HideForSingleChar  bool // Hide hints for single-character variables
	MaxHintLength      int  // Truncate long type names (0 = no limit)
}

// DefaultInlayHintConfig returns the default configuration.
var DefaultInlayHintConfig = InlayHintConfig{
	ShowVariableTypes:  true,
	ShowParameterTypes: true,
	HideForSingleChar:  true,
	MaxHintLength:      50,
}

// handleInlayHint handles textDocument/inlayHint requests.
func (s *Server) handleInlayHint(ctx context.Context, params json.RawMessage) (any, error) {
	var p protocol.InlayHintParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}

	// Copy document content while holding lock
	s.mu.RLock()
	doc, ok := s.documents[p.TextDocument.Uri]
	var content string
	if ok {
		content = doc.Content
	}
	s.mu.RUnlock()

	if !ok {
		return []protocol.InlayHint{}, nil
	}

	s.logger.Printf("inlayHint: %s [%d:%d - %d:%d]",
		p.TextDocument.Uri,
		p.Range.Start.Line, p.Range.Start.Character,
		p.Range.End.Line, p.Range.End.Character)

	// Parse the file
	file, err := doc.parse("", filekind.KindStarlark)
	if err != nil {
		s.logger.Printf("inlayHint parse error: %v", err)
		return []protocol.InlayHint{}, nil
	}

	// Collect inlay hints
	collector := newInlayHintCollector(content, p.Range, DefaultInlayHintConfig)
	hints := collector.collect(file)

	s.logger.Printf("inlayHint: collected %d hints", len(hints))
	return hints, nil
}

// inlayHintCollector collects inlay hints from a parsed file.
type inlayHintCollector struct {
	content string
	lines   []string
	rng     protocol.Range
	config  InlayHintConfig
	hints   []protocol.InlayHint

	// Track defined variables to avoid duplicate hints
	defined map[string]bool

	// scope holds the names that hide builtins at the current statement
	scope *types.Scope
}

func newInlayHintCollector(content string, rng protocol.Range, config InlayHintConfig) *inlayHintCollector {
	return &inlayHintCollector{
		content: content,
		lines:   strings.Split(content, "\n"),
		rng:     rng,
		config:  config,
		hints:   []protocol.InlayHint{},
		defined: make(map[string]bool),
	}
}

func (c *inlayHintCollector) collect(file *build.File) []protocol.InlayHint {
	c.scope = types.NewModuleScope(file.Stmt)
	// Process all statements
	for _, stmt := range file.Stmt {
		c.collectStmt(stmt)
	}
	return c.hints
}

func (c *inlayHintCollector) collectStmt(stmt build.Expr) {
	switch s := stmt.(type) {
	case *build.AssignExpr:
		c.collectAssignment(s)

	case *build.DefStmt:
		c.collectFunction(s)

	case *build.ForStmt:
		c.collectFor(s)

	case *build.IfStmt:
		// Process both branches
		for _, stmt := range s.True {
			c.collectStmt(stmt)
		}
		for _, stmt := range s.False {
			c.collectStmt(stmt)
		}

	case *build.ReturnStmt:
		// No hints for return statements

	case *build.CallExpr:
		// Standalone call expressions don't need type hints

	case *build.BranchStmt:
		// pass, break, continue - no hints
	}
}

// collectAssignment processes an assignment and potentially adds a type hint.
func (c *inlayHintCollector) collectAssignment(assign *build.AssignExpr) {
	if !c.config.ShowVariableTypes || assign.Op != "=" {
		return
	}

	// Handle simple variable assignment
	ident, ok := assign.LHS.(*build.Ident)
	if !ok {
		// Could be tuple unpacking or subscript assignment
		return
	}

	// Skip if already defined (only hint first assignment)
	if c.defined[ident.Name] {
		return
	}
	c.defined[ident.Name] = true

	// Get position
	_, endPos := ident.Span()
	if !c.inRange(endPos) {
		return
	}

	// Skip short variable names if configured
	if c.config.HideForSingleChar && len(ident.Name) == 1 {
		return
	}

	// First, check for explicit type comment
	typeRef := c.getTypeComment(assign)

	// If no explicit type, try inference
	if typeRef == nil {
		typeRef = types.InferExprTypeInScope(assign.RHS, c.scope)
	}

	// Skip if unknown (including nested Unknown inside containers)
	if typeRef.IsUnknown() || types.ContainsUnknown(typeRef) {
		return
	}

	c.addTypeHint(endPos, typeRef)
}

// collectFunction processes a function definition.
func (c *inlayHintCollector) collectFunction(def *build.DefStmt) {
	outer, outerScope := c.defined, c.scope
	c.defined = make(map[string]bool)
	c.scope = outerScope.NewFunctionScope(def)
	defer func() { c.defined, c.scope = outer, outerScope }()
	if !c.config.ShowParameterTypes {
		// Process body even if not showing parameter hints
		for _, stmt := range def.Body {
			c.collectStmt(stmt)
		}
		return
	}

	// Check for function type comment in the body
	funcType := c.getFunctionTypeComment(def)

	// Get parameter types from docstring
	docInfo := c.getDocstringInfo(def)

	// Process parameters
	typeIdx := 0
	for _, param := range def.Params {
		if isBareStarParam(param) {
			continue
		}
		var paramType types.TypeRef

		// Priority: type comment > docstring
		if funcType != nil && typeIdx < len(funcType.Params) && funcType.Params[typeIdx].Type != nil {
			paramType = funcType.Params[typeIdx].Type
		} else if docInfo != nil {
			paramName := getParamName(param)
			if pdoc, ok := docInfo[paramName]; ok {
				paramType = pdoc
			}
		}
		typeIdx++

		// Add hint for parameter if we have a type
		if paramType != nil && !paramType.IsUnknown() && !types.ContainsUnknown(paramType) {
			c.addParameterTypeHint(param, paramType)
		}
	}

	// Process function body
	for _, stmt := range def.Body {
		c.collectStmt(stmt)
	}
}

// collectFor processes a for loop.
func (c *inlayHintCollector) collectFor(f *build.ForStmt) {
	// Try to infer loop variable type from iterable
	iterType := types.InferExprTypeInScope(f.X, c.scope)
	elemType := types.IterElementType(iterType)

	if c.config.ShowVariableTypes && elemType != nil && !elemType.IsUnknown() {
		// Add hints for loop variables
		c.collectLoopVarsHint(f.Vars, elemType)
	}

	// Process body
	for _, stmt := range f.Body {
		c.collectStmt(stmt)
	}
}

// collectLoopVarsHint adds hints for loop variables.
func (c *inlayHintCollector) collectLoopVarsHint(vars build.Expr, elemType types.TypeRef) {
	switch v := vars.(type) {
	case *build.Ident:
		if elemType == nil || elemType.IsUnknown() || types.ContainsUnknown(elemType) {
			return
		}
		if c.config.HideForSingleChar && len(v.Name) == 1 {
			return
		}
		if c.defined[v.Name] {
			return
		}
		c.defined[v.Name] = true

		_, endPos := v.Span()
		if c.inRange(endPos) {
			c.addTypeHint(endPos, elemType)
		}

	case *build.TupleExpr:
		// Tuple unpacking - we can't easily infer individual element types
		// unless elemType is a tuple with matching arity
		if named, ok := elemType.(*types.NamedType); ok && named.Name == "tuple" {
			for i, elem := range v.List {
				if i < len(named.Args) {
					c.collectLoopVarsHint(elem, named.Args[i])
				}
			}
		}
	}
}

// utf16Col converts a buildtools position (1-based rune column) to a
// 0-based UTF-16 column.
func (c *inlayHintCollector) utf16Col(pos build.Position) int {
	if pos.Line < 1 || pos.Line > len(c.lines) {
		return max(pos.LineRune-1, 0)
	}
	return runeColToUTF16(c.lines[pos.Line-1], pos.LineRune-1)
}

// addTypeHint adds a type hint at the given position.
func (c *inlayHintCollector) addTypeHint(pos build.Position, typeRef types.TypeRef) {
	label := ": " + c.formatType(typeRef)

	c.hints = append(c.hints, protocol.InlayHint{
		Position: protocol.Position{
			Line:      uint32(pos.Line - 1),
			Character: uint32(c.utf16Col(pos)),
		},
		Label:        protocol.Or_ArrInlayHintLabelPart_string{Value: label},
		Kind:         protocol.InlayHintKindType,
		PaddingLeft:  false,
		PaddingRight: true,
	})
}

// addParameterTypeHint adds a type hint for a function parameter.
func (c *inlayHintCollector) addParameterTypeHint(param build.Expr, typeRef types.TypeRef) {
	var endPos build.Position

	switch p := param.(type) {
	case *build.Ident:
		if c.config.HideForSingleChar && len(p.Name) == 1 {
			return
		}
		_, endPos = p.Span()

	case *build.AssignExpr:
		// param = default
		if ident, ok := p.LHS.(*build.Ident); ok {
			if c.config.HideForSingleChar && len(ident.Name) == 1 {
				return
			}
			_, endPos = ident.Span()
		} else {
			return
		}

	case *build.UnaryExpr:
		// *args or **kwargs
		if ident, ok := p.X.(*build.Ident); ok {
			_, endPos = ident.Span()
		} else {
			return
		}

	default:
		return
	}

	if !c.inRange(endPos) {
		return
	}

	c.addTypeHint(endPos, typeRef)
}

// formatType formats a type for display, potentially truncating if too long.
func (c *inlayHintCollector) formatType(typeRef types.TypeRef) string {
	limit := c.config.MaxHintLength
	if limit <= 0 {
		return typeRef.String()
	}

	// One character more than the limit shows that the text is too long.
	s := types.TextUpTo(typeRef, limit+1)
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	if limit <= 3 {
		return strings.Repeat(".", limit)
	}
	return string(runes[:limit-3]) + "..."
}

// inRange checks if a position is within the requested range.
func (c *inlayHintCollector) inRange(pos build.Position) bool {
	line := uint32(pos.Line - 1) // Convert to 0-based
	return line >= c.rng.Start.Line && line <= c.rng.End.Line
}

// getTypeComment looks for a type comment on the line of an expression.
func (c *inlayHintCollector) getTypeComment(expr build.Expr) types.TypeRef {
	comments := expr.Comment()

	// Check suffix comments (inline comments)
	for _, comment := range comments.Suffix {
		if typeRef, err := types.ParseTypeComment(comment.Token); err == nil {
			return typeRef
		}
	}

	return nil
}

// getFunctionTypeComment looks for a function type comment.
// This is typically the first statement in the body as a comment.
func (c *inlayHintCollector) getFunctionTypeComment(def *build.DefStmt) *types.FunctionType {
	// Check if the first statement has a type comment
	if len(def.Body) == 0 {
		return nil
	}

	// Look for a type comment in the function's comments
	comments := def.Comment()
	for _, comment := range append(append([]build.Comment(nil), comments.Suffix...), comments.After...) {
		if ft, err := types.ParseFunctionTypeComment(comment.Token); err == nil {
			return ft
		}
	}

	// buildtools attaches a comment at the end of the header to the colon.
	if def.ColonPos != nil {
		for _, comment := range def.ColonPos.Comment().Suffix {
			if ft, err := types.ParseFunctionTypeComment(comment.Token); err == nil {
				return ft
			}
		}
	}

	// Also check the first statement's before comments
	if len(def.Body) > 0 {
		bodyComments := def.Body[0].Comment()
		for _, comment := range bodyComments.Before {
			if ft, err := types.ParseFunctionTypeComment(comment.Token); err == nil {
				return ft
			}
		}
	}

	return nil
}

// getDocstringInfo extracts parameter types from a docstring.
// Returns a map of parameter name to type.
func (c *inlayHintCollector) getDocstringInfo(def *build.DefStmt) map[string]types.TypeRef {
	if len(def.Body) == 0 {
		return nil
	}

	// Check if first statement is a string (docstring)
	var docstring string
	switch s := def.Body[0].(type) {
	case *build.StringExpr:
		docstring = s.Value
	default:
		return nil
	}

	// Parse Google-style docstring Args section
	return parseDocstringArgs(docstring)
}

// parseDocstringArgs extracts parameter types from a Google-style docstring.
func parseDocstringArgs(docstring string) map[string]types.TypeRef {
	result := make(map[string]types.TypeRef)

	lines := strings.Split(docstring, "\n")
	inArgs := false
	argsIndent := -1 // Track the indentation level of Args:

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		lineIndent := len(line) - len(strings.TrimLeft(line, " \t"))

		// Detect Args section header
		if trimmed == "Args:" || trimmed == "Arguments:" || trimmed == "Parameters:" ||
			trimmed == "Keyword Args:" || trimmed == "Keyword Arguments:" {
			inArgs = true
			argsIndent = lineIndent
			continue
		}

		if inArgs && trimmed != "" {
			// Any non-empty line at or less than the Args: header indent
			// ends the Args section (another Google-style section such as
			// Attributes:, Notes:, Warning:, See Also:, Todo:, Deprecated:,
			// Returns:, or trailing prose).
			if lineIndent <= argsIndent {
				inArgs = false
				continue
			}

			// Check this is a parameter line (has colon) not a continuation
			if strings.Contains(trimmed, ":") {
				// Extract parameter name and type
				name, typeStr := parseParamLine(trimmed)
				if name != "" && typeStr != "" {
					// Try to parse the type
					if typeRef, err := types.ParseTypeString(typeStr); err == nil {
						result[name] = typeRef
					}
				}
			}
		}
	}

	return result
}

func isBareStarParam(param build.Expr) bool {
	u, ok := param.(*build.UnaryExpr)
	return ok && u.Op == "*" && u.X == nil
}

// parseParamLine parses a docstring parameter line.
// Returns the parameter name and type string.
func parseParamLine(line string) (name, typeStr string) {
	// Format 1: "name (type): description"
	// Format 2: "name (type, optional): description"

	colonIdx := strings.Index(line, ":")
	if colonIdx == -1 {
		return "", ""
	}

	nameAndType := strings.TrimSpace(line[:colonIdx])

	// Check for type in parentheses
	parenStart := strings.Index(nameAndType, "(")
	parenEnd := strings.LastIndex(nameAndType, ")")

	if parenStart != -1 && parenEnd != -1 && parenEnd > parenStart {
		name = strings.TrimSpace(nameAndType[:parenStart])
		typeStr = strings.TrimSpace(nameAndType[parenStart+1 : parenEnd])

		// Remove "optional" suffix if present
		typeStr = strings.TrimSuffix(typeStr, ", optional")
		typeStr = strings.TrimSuffix(typeStr, ",optional")
		typeStr = strings.TrimSpace(typeStr)
	} else {
		// No type specified
		name = nameAndType
	}

	return name, typeStr
}

// getParamName extracts the parameter name from a parameter expression.
func getParamName(param build.Expr) string {
	switch p := param.(type) {
	case *build.Ident:
		return p.Name
	case *build.AssignExpr:
		if ident, ok := p.LHS.(*build.Ident); ok {
			return ident.Name
		}
	case *build.UnaryExpr:
		if ident, ok := p.X.(*build.Ident); ok {
			return ident.Name
		}
	}
	return ""
}
