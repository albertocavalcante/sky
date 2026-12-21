package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bazelbuild/buildtools/build"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
)

// handleSignatureHelp returns signature information for the function call at the cursor position.
//
// TODO(type-inference): Add support for method signatures (e.g., list.append(), dict.get()).
// This requires type inference to determine the receiver type. The builtins data already
// has method signatures in TypeDef.Methods - we just need to:
// 1. Detect method call syntax in extractFunctionName (e.g., "mylist.append" -> receiver="mylist", method="append")
// 2. Infer the type of the receiver variable (requires analyzing assignments, function returns, etc.)
// 3. Look up the method signature from the inferred type's Methods list
func (s *Server) handleSignatureHelp(ctx context.Context, params json.RawMessage) (any, error) {
	var p protocol.SignatureHelpParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, fmt.Errorf("parsing signature help params: %w", err)
	}

	s.mu.RLock()
	doc, ok := s.documents[p.TextDocument.Uri]
	s.mu.RUnlock()

	if !ok {
		return nil, nil
	}

	// Find the call context at the cursor position
	callCtx := findCallContext(doc.Content, int(p.Position.Line), int(p.Position.Character))
	if callCtx == nil {
		return nil, nil // Not inside a function call
	}

	// Local definitions shadow builtins.
	sig := s.getDocumentFunctionSignature(doc.Content, callCtx.FunctionName, p.TextDocument.Uri, int(p.Position.Line))
	if sig == nil {
		sig = s.getBuiltinSignature(callCtx.FunctionName, p.TextDocument.Uri)
	}
	if sig != nil {
		return buildSignatureHelp(sig, callCtx.ArgumentIndex), nil
	}

	return nil, nil // No signature found
}

// callContext represents the function call context at the cursor position.
type callContext struct {
	FunctionName  string
	ArgumentIndex int
}

// findCallContext analyzes the content to find the function call context at the given position.
// It returns nil if the cursor is not inside a function call.
func findCallContext(content string, line, char int) *callContext {
	// Convert line/char to absolute offset
	offset := lineCharToOffset(content, line, char)
	if offset < 0 || offset > len(content) {
		return nil
	}

	// Scan forward so strings and comments are interpreted in their lexical context.
	type frame struct {
		delimiter byte
		name      string
		arguments int
	}
	var stack []frame
	for i := 0; i < offset; {
		ch := content[i]
		if next, _, trivia := skipCompletionTrivia(content, i, offset); trivia {
			i = next
			continue
		}

		switch ch {
		case '(', '[', '{':
			f := frame{delimiter: ch}
			if ch == '(' {
				f.name = extractFunctionName(content, i)
			}
			stack = append(stack, f)
		case ')', ']', '}':
			if len(stack) > 0 {
				open := stack[len(stack)-1].delimiter
				if (open == '(' && ch == ')') || (open == '[' && ch == ']') || (open == '{' && ch == '}') {
					stack = stack[:len(stack)-1]
				}
			}
		case ',':
			if len(stack) > 0 {
				stack[len(stack)-1].arguments++
			}
		}
		i++
	}
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i].name != "" {
			return &callContext{FunctionName: stack[i].name, ArgumentIndex: stack[i].arguments}
		}
	}
	return nil
}

// skipCompletionTrivia skips a comment or quoted string beginning at start.
// The inside result reports whether the cursor at limit remains in that token.
func skipCompletionTrivia(content string, start, limit int) (next int, inside, trivia bool) {
	ch := content[start]
	if ch == '#' {
		i := start + 1
		for i < limit && content[i] != '\n' && content[i] != '\r' {
			i++
		}
		return i, i == limit, true
	}
	if ch != '\'' && ch != '"' {
		return start, false, false
	}
	triple := start+2 < len(content) && content[start+1] == ch && content[start+2] == ch
	width := 1
	if triple {
		width = 3
	}
	i := start + width
	if i > limit {
		return limit, true, true
	}
	for i < limit {
		if !triple && (content[i] == '\n' || content[i] == '\r') {
			return i, false, true
		}
		if content[i] == '\\' {
			i++
			if i < limit {
				if content[i] == '\r' && i+1 < limit && content[i+1] == '\n' {
					i++
				}
				i++
			}
			continue
		}
		if content[i] == ch && (!triple || (i+2 < len(content) && content[i+1] == ch && content[i+2] == ch)) {
			if i+width > limit {
				return limit, true, true
			}
			return i + width, false, true
		}
		i++
	}
	return limit, true, true
}

func completionInCommentOrString(content string, offset int) bool {
	for i := 0; i < offset; {
		if next, inside, trivia := skipCompletionTrivia(content, i, offset); trivia {
			if inside {
				return true
			}
			i = next
			continue
		}
		i++
	}
	return false
}

// extractFunctionName extracts the function name before the opening paren at position i.
//
// TODO(type-inference): Return full method call info for "receiver.method(" syntax.
// Currently returns just "method" for "mylist.append(" - should return a struct with
// {Receiver: "mylist", Method: "append"} to enable method signature lookup.
func extractFunctionName(content string, parenPos int) string {
	end := parenPos
	for end > 0 {
		r, size := utf8.DecodeLastRuneInString(content[:end])
		if !unicode.IsSpace(r) {
			break
		}
		end -= size
	}
	start := end
	for start > 0 {
		r, size := utf8.DecodeLastRuneInString(content[:start])
		if r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			break
		}
		start -= size
	}
	return content[start:end]
}

// lineCharToOffset converts an LSP line and (UTF-16) character position to a
// byte offset. It returns -1 if the line does not exist.
func lineCharToOffset(content string, line, char int) int {
	if _, ok := lineText(content, line); !ok {
		return -1
	}
	return positionToOffset(content, line, char)
}

// getBuiltinSignature returns the signature for a builtin function.
//
// TODO(type-inference): Add getBuiltinMethodSignature(typeName, methodName) to look up
// method signatures from TypeDef.Methods. Example: getBuiltinMethodSignature("list", "append")
// would return the signature for list.append().
func (s *Server) getBuiltinSignature(name string, uri string) *builtins.Signature {
	if s.builtins == nil {
		return nil
	}

	dialect, kind := s.getDialectAndKind(uri)
	b, err := s.builtins.Builtins(dialect, kind)
	if err != nil {
		return nil
	}

	// Check builtin functions
	for i := range b.Functions {
		if b.Functions[i].Name == name {
			return &b.Functions[i]
		}
	}

	// Also check types (they can be called as constructors)
	for i := range b.Types {
		if b.Types[i].Name == name {
			// Type constructors don't have explicit params, but some types have them
			// in the Functions list (like dict()). For now, return nil for pure types.
			continue
		}
	}

	return nil
}

// getDocumentFunctionSignature extracts signature for a function defined in the document.
func (s *Server) getDocumentFunctionSignature(content, name string, uri string, cursorLine int) *builtins.Signature {
	path := uriToPath(uri)

	classification := classify(s.classifier, path)

	// For signature help, we need to handle incomplete code gracefully.
	// If parse fails, try parsing just the portion before the cursor position.
	// Alternatively, use a regex-based approach to find function definitions.
	file, err := parseStarlarkFile([]byte(content), path, classification.FileKind)
	if err != nil {
		// Try to parse a "fixed" version by closing any incomplete function calls
		fixedContent := content + ")"
		file, err = parseStarlarkFile([]byte(fixedContent), path, classification.FileKind)
		if err != nil {
			// Even that failed, try a minimal fix
			fixedContent = content + "None)"
			file, err = parseStarlarkFile([]byte(fixedContent), path, classification.FileKind)
			if err != nil {
				// Parse complete lines preceding the active call to recover earlier definitions.
				lines := strings.Split(content, "\n")
				if cursorLine <= 0 || cursorLine > len(lines) {
					return nil
				}
				file, err = parseStarlarkFile([]byte(strings.Join(lines[:cursorLine], "\n")+"\n"), path, classification.FileKind)
				if err != nil {
					log.Printf("signatureHelp: parse error (even with fix): %v", err)
					return nil
				}
			}
		}
	}

	// Find the function definition
	for _, stmt := range file.Stmt {
		def, ok := stmt.(*build.DefStmt)
		if !ok || def.Name != name {
			continue
		}

		// Build signature from DefStmt
		sig := &builtins.Signature{
			Name: def.Name,
		}

		// Extract parameters
		for _, param := range def.Params {
			p := builtins.Param{}
			switch pt := param.(type) {
			case *build.Ident:
				p.Name = pt.Name
				p.Required = true
			case *build.AssignExpr:
				if ident, ok := pt.LHS.(*build.Ident); ok {
					p.Name = ident.Name
					// Has default value
					p.Default = exprToString(pt.RHS)
				}
			case *build.UnaryExpr:
				if ident, ok := pt.X.(*build.Ident); ok {
					p.Name = ident.Name
					if pt.Op == "*" {
						p.Variadic = true
					} else if pt.Op == "**" {
						p.KWArgs = true
					}
				}
			}
			if p.Name != "" {
				sig.Params = append(sig.Params, p)
			}
		}

		// Extract docstring (first statement may be a StringExpr directly)
		if len(def.Body) > 0 {
			if str, ok := def.Body[0].(*build.StringExpr); ok {
				sig.Doc = str.Value
			}
		}

		return sig
	}

	return nil
}

// exprToString converts a build.Expr to a string representation for defaults.
func exprToString(expr build.Expr) string {
	switch e := expr.(type) {
	case *build.StringExpr:
		return fmt.Sprintf("%q", e.Value)
	case *build.LiteralExpr:
		return e.Token
	case *build.Ident:
		return e.Name
	case *build.ListExpr:
		return "[]"
	case *build.DictExpr:
		return "{}"
	default:
		return "..."
	}
}

// buildSignatureHelp creates a SignatureHelp response from a signature.
func buildSignatureHelp(sig *builtins.Signature, activeParam int) *protocol.SignatureHelp {
	// Build the label with parameters
	var label strings.Builder
	label.WriteString(sig.Name)
	label.WriteString("(")

	params := make([]protocol.ParameterInformation, 0, len(sig.Params))
	for i, p := range sig.Params {
		if i > 0 {
			label.WriteString(", ")
		}

		// Track parameter start position in label
		paramStart := label.Len()

		// Build parameter string
		if p.Variadic {
			label.WriteString("*")
		}
		if p.KWArgs {
			label.WriteString("**")
		}
		label.WriteString(p.Name)
		if p.Type != "" {
			label.WriteString(": ")
			label.WriteString(p.Type)
		}
		if p.Default != "" {
			label.WriteString("=")
			label.WriteString(p.Default)
		}

		// Create parameter info
		paramInfo := protocol.ParameterInformation{
			Label: protocol.Or_Tuple_string{Value: label.String()[paramStart:]},
		}
		params = append(params, paramInfo)
	}
	label.WriteString(")")

	if sig.ReturnType != "" {
		label.WriteString(" -> ")
		label.WriteString(sig.ReturnType)
	}

	// Build documentation
	var doc protocol.Or_MarkupContent_string
	if sig.Doc != "" {
		doc = protocol.Or_MarkupContent_string{Value: protocol.MarkupContent{
			Kind:  protocol.MarkupKindMarkdown,
			Value: sig.Doc}}
	}

	// Ensure activeParam is in bounds
	if activeParam >= len(params) && len(params) > 0 {
		// If we have more args than params, check for variadic/kwargs
		for i, p := range sig.Params {
			if p.Variadic || p.KWArgs {
				activeParam = i
				break
			}
		}
		// If still out of bounds, clamp to last param
		if activeParam >= len(params) {
			activeParam = len(params) - 1
		}
	}
	if activeParam < 0 {
		activeParam = 0
	}

	var active *uint32
	if len(params) > 0 {
		active = ptrUint32(uint32(activeParam))
	}

	return &protocol.SignatureHelp{
		Signatures: []protocol.SignatureInformation{
			{
				Label:         label.String(),
				Documentation: doc,
				Parameters:    params,
			},
		},
		ActiveSignature: 0,
		ActiveParameter: active,
	}
}

// ptrUint32 returns a pointer to the given uint32 value.
func ptrUint32(v uint32) *uint32 {
	return &v
}
