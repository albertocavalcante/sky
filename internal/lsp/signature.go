package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bazel-contrib/buildtools/v10/build"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/mdfence"
	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/docgen"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// handleSignatureHelp returns signature information for the function call at the cursor position.
//
// TODO(type-inference): Add support for method signatures (e.g., list.append(), dict.get()).
// This requires type inference to determine the receiver type. The builtins data already
// has method signatures in TypeDef.Methods - we just need to:
// 1. Extend calleeBefore, which already reports the receiver, for method call syntax (e.g., "mylist.append" -> receiver="mylist", method="append")
// 2. Infer the type of the receiver variable (requires analyzing assignments, function returns, etc.)
// 3. Look up the method signature from the inferred type's Methods list
func (s *Server) handleSignatureHelp(ctx context.Context, params json.RawMessage, snap *definitionSnapshot) (any, error) {
	var p protocol.SignatureHelpParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, fmt.Errorf("parsing signature help params: %w", err)
	}

	if ctx.Err() != nil {
		return nil, &ResponseError{Code: CodeRequestCancelled, Message: "signature request cancelled"}
	}
	if snap == nil {
		snap = s.captureDefinition(p.TextDocument.Uri)
	}
	doc := snap.caller
	if doc == nil {
		return nil, nil
	}

	// Find the call context at the cursor position
	callCtx := findCallContext(doc.Content, int(p.Position.Line), int(p.Position.Character))
	if callCtx == nil {
		return nil, nil // Not inside a function call
	}

	sig, err := s.resolveCallee(snap, callCtx, int(p.Position.Line))
	if ctx.Err() != nil {
		return nil, &ResponseError{Code: CodeRequestCancelled, Message: "signature request cancelled"}
	}
	if err != nil {
		return nil, err
	}
	if sig == nil {
		return nil, nil // No signature found
	}
	active := activeParameter(sig, callCtx)
	help := buildSignatureHelp(sig, active)
	if active != noActiveParameter || len(help.Signatures[0].Parameters) == 0 {
		return help, nil
	}
	// No parameter is active. LSP 3.18 clients that announce it accept an
	// explicit null. Omitting the field would read as 0 and highlight the first
	// parameter. For other clients an index past the last parameter is what the
	// spec calls out of range: it defaults to 0 in a strict client, exactly
	// like an omitted value, and common clients show no highlight for it.
	s.mu.RLock()
	nullable := s.noActiveParameterSupport
	s.mu.RUnlock()
	if nullable {
		return nullActiveParameter{help}, nil
	}
	help.ActiveParameter = ptrUint32(uint32(len(help.Signatures[0].Parameters)))
	return help, nil
}

// nullActiveParameter encodes a SignatureHelp whose activeParameter is JSON
// null. The generated protocol type cannot say that: its pointer field is
// omitted when nil.
type nullActiveParameter struct{ *protocol.SignatureHelp }

func (h nullActiveParameter) MarshalJSON() ([]byte, error) {
	raw, err := json.Marshal(h.SignatureHelp)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	fields["activeParameter"] = json.RawMessage("null")
	return json.Marshal(fields)
}

// resolveCallee finds the signature of the function a call names. Names the
// file binds in any enclosing scope (defs, parameters, loads, assignments,
// loop targets) shadow builtins. A method call is resolved only when its
// receiver is a predeclared namespace or module: without type inference the
// receiver of any other method is unknown, so the global of the same name
// would be the wrong function.
func (s *Server) resolveCallee(snap *definitionSnapshot, call *callContext, cursorLine int) (*builtins.Signature, error) {
	doc := snap.caller
	if call.HasReceiver {
		if call.Receiver == "" {
			return nil, nil
		}
		scope := s.callScope(doc, call, cursorLine)
		if bound, _ := scope.lookup(call.Receiver, call.ReceiverOffset); bound {
			return nil, nil
		}
		return s.getPredeclaredMethodSignature(call.Receiver, call.FunctionName, doc.URI), nil
	}
	if sig, bound, err := s.sourceCallee(snap, call, cursorLine); bound {
		return sig, err
	}
	return s.getBuiltinSignature(call.FunctionName, doc.URI), nil
}

// sourceCallee looks up a bare call in source. A binding without a unique
// function still shadows a builtin of the same name.
func (s *Server) sourceCallee(snap *definitionSnapshot, call *callContext, cursorLine int) (sig *builtins.Signature, bound bool, err error) {
	doc := snap.caller
	if snap.workspace != nil && strings.Contains(doc.Content, "load") {
		if origin, loaded := s.callOrigin(doc, call); loaded {
			sig, err = s.loadedSignature(snap, origin, call.FunctionName)
			return sig, true, err
		}
	}
	scope := s.callScope(doc, call, cursorLine)
	bound, def := scope.lookup(call.FunctionName, call.NameOffset)
	if def == nil {
		return nil, bound, nil
	}
	return defSignature(def), true, nil
}

// getPredeclaredMethodSignature resolves namespace.name and module.name calls.
// A namespace such as native offers the rules of a BUILD file, not the core
// functions. A module method without parameter data is not shown: that would
// read as a function that takes no arguments.
func (s *Server) getPredeclaredMethodSignature(receiver, name, uri string) *builtins.Signature {
	dialect, kind := s.getDialectAndKind(uri)
	if provider, ok := s.builtins.(builtins.SemanticProvider); ok &&
		slices.Contains(provider.SemanticRules(dialect, kind).Namespaces, receiver) {
		return s.getNamespaceRuleSignature(name, dialect)
	}
	for _, module := range s.documentModules(uri) {
		if module.Name != receiver {
			continue
		}
		for i := range module.Methods {
			if m := &module.Methods[i]; m.Name == name && (len(m.Params) > 0 || m.Doc != "") {
				return m
			}
		}
	}
	return nil
}

// getNamespaceRuleSignature returns the signature of a rule or function a
// BUILD file offers, which is what native exposes, leaving out the core
// Starlark functions that every file has.
func (s *Server) getNamespaceRuleSignature(name, dialect string) *builtins.Signature {
	if s.builtins == nil {
		return nil
	}
	if core, err := s.builtins.Builtins("starlark", filekind.KindStarlark); err == nil &&
		slices.ContainsFunc(core.Functions, func(f builtins.Signature) bool { return f.Name == name }) {
		return nil
	}
	b, err := s.builtins.Builtins(dialect, filekind.KindBUILD)
	if err != nil {
		return nil
	}
	for i := range b.Functions {
		if b.Functions[i].Name == name {
			return &b.Functions[i]
		}
	}
	return nil
}

// callContext represents the function call context at the cursor position.
type callContext struct {
	FunctionName string
	// HasReceiver reports a method call, "receiver.name(". Receiver is the
	// identifier before the dot, or empty when the receiver is any other
	// expression, such as a call or subscript.
	HasReceiver bool
	Receiver    string
	// NameOffset and ReceiverOffset are the byte offsets of those names.
	NameOffset, ReceiverOffset int
	// ArgumentStart is the byte offset just after the opening paren or last comma.
	ArgumentStart int
	// ArgumentIndex counts the commas before the cursor in this call.
	ArgumentIndex int
	// Positional counts the arguments before the current one that are neither
	// keyword nor unpacked; Keywords names the keyword ones.
	Positional int
	Keywords   []string
	// Keyword names the keyword argument the cursor is in ("name=|"), or is
	// empty for a positional one. Unpack is "*" or "**" when the current
	// argument starts with that operator.
	Keyword string
	Unpack  string
	// Offset is the byte offset of the cursor.
	Offset int
	// Closers closes the brackets still open at the cursor.
	Closers string
}

// findCallContext analyzes the content to find the function call context at the given position.
// It returns nil if the cursor is not inside a function call.
func findCallContext(content string, line, char int) *callContext {
	return callContextAt(content, lineCharToOffset(content, line, char))
}

func closingBracket(open byte) byte {
	switch open {
	case '(':
		return ')'
	case '[':
		return ']'
	case '{':
		return '}'
	}
	return 0
}

func callContextAt(content string, offset int) *callContext {
	if offset < 0 || offset > len(content) {
		return nil
	}

	// Scan forward so strings and comments are interpreted in their lexical context.
	type frame struct {
		delimiter  byte
		callee     callee
		arguments  int
		argStart   int // offset where the current argument begins
		positional int
		keywords   []string
		lambda     bool // inside the parameters of a lambda: commas separate them
	}
	var stack []frame
	code := blankComments(content, offset)
	for i := 0; i < offset; {
		ch := content[i]
		if next, _, trivia := skipCompletionTrivia(content, i, offset); trivia {
			i = next
			continue
		}
		if n := lambdaAt(content, i, offset); n > 0 && len(stack) > 0 {
			stack[len(stack)-1].lambda = true
			i += n
			continue
		}

		switch ch {
		case '(', '[', '{':
			f := frame{delimiter: ch, argStart: i + 1}
			if ch == '(' {
				f.callee = calleeBefore(code, i, len(stack) > 0)
			}
			stack = append(stack, f)
		case ')', ']', '}':
			if len(stack) > 0 {
				open := stack[len(stack)-1].delimiter
				if closingBracket(open) == ch {
					stack = stack[:len(stack)-1]
				}
			}
		case ':':
			if len(stack) > 0 {
				stack[len(stack)-1].lambda = false
			}
		case ',':
			if len(stack) == 0 {
				break
			}
			top := &stack[len(stack)-1]
			if top.lambda {
				break
			}
			top.arguments++
			switch kw, unpack := argumentStart(content, top.argStart, i); {
			case kw != "":
				top.keywords = append(top.keywords, kw)
			case unpack == "":
				top.positional++
			}
			top.argStart = i + 1
		}
		i++
	}
	var closers []byte
	for i := len(stack) - 1; i >= 0; i-- {
		closers = append(closers, closingBracket(stack[i].delimiter))
	}
	for i := len(stack) - 1; i >= 0; i-- {
		f := stack[i]
		if f.callee.name == "" {
			continue
		}
		kw, unpack := argumentStart(content, f.argStart, offset)
		return &callContext{
			FunctionName:   f.callee.name,
			HasReceiver:    f.callee.hasReceiver,
			Receiver:       f.callee.receiver,
			NameOffset:     f.callee.nameStart,
			ReceiverOffset: f.callee.receiverStart,
			ArgumentStart:  f.argStart,
			ArgumentIndex:  f.arguments,
			Positional:     f.positional,
			Keywords:       f.keywords,
			Keyword:        kw,
			Unpack:         unpack,
			Closers:        string(closers),
			Offset:         offset,
		}
	}
	return nil
}

// lambdaAt returns len("lambda") when the keyword starts at i, else 0.
func lambdaAt(content string, i, limit int) int {
	const kw = "lambda"
	if i+len(kw) > limit || content[i:i+len(kw)] != kw {
		return 0
	}
	if i > 0 && (content[i-1] == '_' || content[i-1] >= 0x80 || isASCIIAlnum(content[i-1])) {
		return 0
	}
	if i+len(kw) < len(content) {
		if r, _ := utf8.DecodeRuneInString(content[i+len(kw):]); isIdentRune(r) {
			return 0
		}
	}
	return len(kw)
}

func isASCIIAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// skipBlank skips whitespace, comments and backslash line continuations in
// content[i:end].
func skipBlank(content string, i, end int) int {
	for i < end {
		switch {
		case content[i] == '#':
			for i < end && content[i] != '\n' && content[i] != '\r' {
				i++
			}
		case content[i] == '\\' && i+1 < end && (content[i+1] == '\n' || content[i+1] == '\r'):
			i += 2
		default:
			r, size := utf8.DecodeRuneInString(content[i:end])
			if !unicode.IsSpace(r) {
				return i
			}
			i += size
		}
	}
	return i
}

// argumentStart classifies the argument in content[start:end] by how it
// begins: "k =" is the keyword k, "*" or "**" an unpacking. A "==" comparison
// is not a keyword, and neither is a name the cursor has not yet passed.
func argumentStart(content string, start, end int) (keyword, unpack string) {
	i := skipBlank(content, start, end)
	if strings.HasPrefix(content[i:end], "**") {
		return "", "**"
	}
	if strings.HasPrefix(content[i:end], "*") {
		return "", "*"
	}
	nameStart := i
	for i < end {
		r, size := utf8.DecodeRuneInString(content[i:end])
		if !isIdentRune(r) {
			break
		}
		i += size
	}
	name := content[nameStart:i]
	if name == "" || name[0] >= '0' && name[0] <= '9' {
		return "", ""
	}
	i = skipBlank(content, i, end)
	if i >= end || content[i] != '=' || (i+1 < len(content) && content[i+1] == '=') {
		return "", ""
	}
	return name, ""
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

// blankComments returns content[:end] with spaces instead of comments, for code that reads
// backwards and cannot see where a comment starts. Offsets stay the same.
func blankComments(content string, end int) string {
	var b strings.Builder
	copied := 0
	for i := 0; i < end; {
		next, _, trivia := skipCompletionTrivia(content, i, end)
		if !trivia {
			i++
			continue
		}
		if content[i] == '#' {
			b.WriteString(content[copied:i])
			b.WriteString(strings.Repeat(" ", next-i))
			copied = next
		}
		i = next
	}
	b.WriteString(content[copied:end])
	return b.String()
}

// completionTriviaAt returns the start of a comment or string containing the cursor.
func completionTriviaAt(content string, offset int) (int, bool) {
	for i := 0; i < offset; {
		if next, inside, trivia := skipCompletionTrivia(content, i, offset); trivia {
			if inside {
				return i, true
			}
			i = next
			continue
		}
		i++
	}
	return 0, false
}

// callee is what precedes a "(" when it is a call.
type callee struct {
	name        string
	hasReceiver bool
	receiver    string
	// Byte offsets of name and receiver in the content; receiverStart is
	// meaningful only when receiver is not empty.
	nameStart, receiverStart int
}

// reservedBeforeParen are the words after which "(" starts a parenthesized
// expression or a parameter list, not a call.
var reservedBeforeParen = map[string]bool{
	"and": true, "break": true, "continue": true, "def": true, "elif": true,
	"else": true, "for": true, "if": true, "in": true, "lambda": true,
	"not": true, "or": true, "pass": true, "return": true,
}

// skipSpaceBefore walks backwards over whitespace in content[:end]. When
// allowNewline is false, line endings stop the scan unless escaped by a
// trailing backslash line continuation.
func skipSpaceBefore(content string, end int, allowNewline bool) int {
	for end > 0 {
		r, size := utf8.DecodeLastRuneInString(content[:end])
		if !unicode.IsSpace(r) {
			break
		}
		if !allowNewline && (r == '\n' || r == '\r') {
			prev := end - size
			if r == '\n' && prev > 0 && content[prev-1] == '\r' {
				prev--
			}
			if prev > 0 && content[prev-1] == '\\' {
				end = prev - 1
				continue
			}
			return -1
		}
		end -= size
	}
	return end
}

// identBefore returns the identifier that ends at end, ignoring whitespace
// between them, and the offset where it starts.
func identBefore(content string, end int, allowNewline bool) (name string, start int) {
	end = skipSpaceBefore(content, end, allowNewline)
	if end <= 0 {
		return "", 0
	}
	start = end
	for start > 0 {
		r, size := utf8.DecodeLastRuneInString(content[:start])
		if !isIdentRune(r) {
			break
		}
		start -= size
	}
	return content[start:end], start
}

// calleeBefore describes the callee before the opening paren at parenPos in
// content without comments, see blankComments. It returns the zero value when the paren is not a call: a tuple, grouping, or
// the parameter list after "def".
func calleeBefore(content string, parenPos int, allowNewline bool) callee {
	name, start := identBefore(content, parenPos, allowNewline)
	if name == "" || reservedBeforeParen[name] {
		return callee{}
	}
	if prev, _ := identBefore(content, start, allowNewline); prev == "def" {
		return callee{}
	}
	dotEnd := skipSpaceBefore(content, start, allowNewline)
	if dotEnd <= 0 || content[dotEnd-1] != '.' {
		return callee{name: name, nameStart: start}
	}
	receiver, recvStart := identBefore(content, dotEnd-1, allowNewline)
	// An identifier glued to the dot is the receiver only when nothing like a
	// number or another dot makes it part of a longer expression.
	if receiver != "" && recvStart > 0 {
		if prevEnd := skipSpaceBefore(content, recvStart, allowNewline); prevEnd > 0 && content[prevEnd-1] == '.' {
			receiver = "" // a.b.name(: the receiver is a field access
		}
	}
	return callee{name: name, hasReceiver: true, receiver: receiver, nameStart: start, receiverStart: recvStart}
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
	provider := s.providerFor(uri)
	if provider == nil {
		return nil
	}

	dialect, kind := s.getDialectAndKind(uri)
	b, err := provider.Builtins(dialect, kind)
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

// callScope resolves names at one call site.
type callScope struct {
	file *build.File
	scan *lexicalScan
}

// lookup reports whether the file binds name where the occurrence at byte
// offset uses it, through any enclosing scope: a parameter or local of a def
// or lambda, a loop target, a load, an assignment (including a tuple or list
// pattern, or one inside a top-level if or for) or a def. An occurrence the
// parse does not contain is resolved at the top level. def is set when the
// only binding is a def, whose signature then applies.
func (sc callScope) lookup(name string, offset int) (bound bool, def *build.DefStmt) {
	if sc.scan == nil {
		return false, nil
	}
	chain := []any{sc.file}
	for _, o := range sc.scan.occs {
		if start, _ := o.node.Span(); o.name == name && start.Byte == offset {
			chain = o.scope
			break
		}
	}
	for _, scope := range chain {
		node := sc.scan.binds[scope][name]
		if node == nil {
			continue
		}
		if d, ok := node.(*build.DefStmt); ok && sc.scan.counts[scope][name] == 1 {
			return true, d
		}
		return true, nil
	}
	return false, nil
}

// callScope parses doc as far as its syntax allows and resolves the callee
// and receiver of call with the package's lexical scan.
func (s *Server) callScope(doc *Document, call *callContext, cursorLine int) callScope {
	path := uriToPath(doc.URI)
	kind := classify(s.classifier, path).FileKind
	content := doc.Content

	// For signature help, we need to handle incomplete code gracefully. Try
	// the document, then closings of the call, then the earlier statements.
	file, err := doc.parse(path, kind)
	if err != nil {
		candidates := []string{content + ")", content + "None)"}
		if call.Offset >= 0 && call.Offset <= len(content) {
			head := content[:call.Offset]
			candidates = append(candidates, head+call.Closers, head+"_"+call.Closers)
		}
		for _, candidate := range candidates {
			if file, err = parseStarlarkFile([]byte(candidate), path, kind); err == nil {
				break
			}
		}
	}
	if err != nil {
		file = parseBeforeCall(content, path, kind, cursorLine)
		if file == nil {
			s.logger.Printf("signatureHelp: parse error (even with fix): %v", err)
			return callScope{}
		}
	}
	scan := scanLexical(file, func(n string) bool {
		return n == call.FunctionName || (call.Receiver != "" && n == call.Receiver)
	})
	return callScope{file: file, scan: scan}
}

// parseBeforeCall parses the longest prefix of the complete statements that
// precede the cursor line, cutting at a line that starts a top-level
// statement. It recovers earlier defs and loads from a file whose current call
// is unfinished. It returns nil when no prefix parses.
func parseBeforeCall(content, path string, kind filekind.Kind, cursorLine int) *build.File {
	lines := strings.Split(content, "\n")
	const maxAttempts = 8
	attempts := 0
	for cut := min(cursorLine, len(lines)); cut > 0 && attempts < maxAttempts; cut-- {
		// The cursor line itself is never a boundary candidate: the first
		// try is everything before it.
		if cut != cursorLine {
			first, _ := utf8.DecodeRuneInString(lines[cut])
			if first != '_' && !unicode.IsLetter(first) {
				continue
			}
		}
		attempts++
		if file, err := parseStarlarkFile([]byte(strings.Join(lines[:cut], "\n")+"\n"), path, kind); err == nil {
			return file
		}
	}
	return nil
}

// defSignature builds a signature from a def statement.
func defSignature(def *build.DefStmt) *builtins.Signature {
	sig := &builtins.Signature{Name: def.Name}
	for _, param := range def.Params {
		p, ok := defParam(param)
		if ok {
			sig.Params = append(sig.Params, p)
		}
	}

	// Extract and render docstring as escaped Markdown (matching hover).
	if len(def.Body) > 0 {
		if str, ok := def.Body[0].(*build.StringExpr); ok {
			sig.Doc = formatSignatureDoc(str.Value, sig.Params)
		}
	}
	return sig
}

// formatSignatureDoc parses a Starlark docstring and renders it as escaped
// Markdown so indented sections do not turn into code blocks and angle-bracket
// placeholders do not disappear as raw HTML.
func formatSignatureDoc(raw string, params []builtins.Param) string {
	cleaned := docgen.CleanDocstring(raw)
	if cleaned == "" {
		return ""
	}
	parsed := docgen.ParseDocstring(cleaned)
	if parsed == nil {
		return docgen.EscapeMarkdown(cleaned)
	}
	var b strings.Builder
	if parsed.Summary != "" {
		b.WriteString(docgen.EscapeMarkdown(parsed.Summary))
		b.WriteString("\n")
	}
	if parsed.Description != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(docgen.EscapeMarkdown(parsed.Description))
		b.WriteString("\n")
	}
	if len(parsed.Args) > 0 || parsed.ArgsText != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("**Args:**\n")
		if parsed.ArgsText != "" {
			b.WriteString(docgen.EscapeMarkdown(parsed.ArgsText))
			b.WriteString("\n")
		}
		seen := make(map[string]bool, len(parsed.Args))
		var names []string
		for _, p := range params {
			if _, ok := parsed.Args[p.Name]; ok && !seen[p.Name] {
				names = append(names, p.Name)
				seen[p.Name] = true
			}
		}
		var extra []string
		for name := range parsed.Args {
			if !seen[name] {
				extra = append(extra, name)
			}
		}
		slices.Sort(extra)
		names = append(names, extra...)
		for _, name := range names {
			b.WriteString("- " + mdfence.Code(name) + ": " + docgen.EscapeInlineMarkdown(parsed.Args[name]) + "\n")
		}
	}
	if parsed.Returns != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("**Returns:** " + docgen.EscapeInlineMarkdown(parsed.Returns) + "\n")
	}
	if parsed.Yields != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("**Yields:** " + docgen.EscapeInlineMarkdown(parsed.Yields) + "\n")
	}
	if len(parsed.Raises) > 0 || parsed.RaisesText != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("**Raises:**\n")
		if parsed.RaisesText != "" {
			b.WriteString(docgen.EscapeMarkdown(parsed.RaisesText) + "\n")
		}
		for _, name := range slices.Sorted(maps.Keys(parsed.Raises)) {
			b.WriteString("- " + mdfence.Code(name) + ": " + docgen.EscapeInlineMarkdown(parsed.Raises[name]) + "\n")
		}
	}
	for _, section := range []struct{ name, text string }{
		{"Note", parsed.Note},
		{"Warning", parsed.Warning},
		{"Todo", parsed.Todo},
		{"See Also", parsed.SeeAlso},
		{"Deprecated", parsed.Deprecated},
	} {
		if section.text != "" {
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			b.WriteString("**" + section.name + ":**\n" + docgen.EscapeMarkdown(section.text) + "\n")
		}
	}
	if parsed.Example != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("**Example:**\n" + hoverCodeBlock(parsed.Example))
	}
	if b.Len() == 0 {
		return docgen.EscapeMarkdown(cleaned)
	}
	return strings.TrimRight(b.String(), "\n")
}

// defParam converts one parameter of a def: "a", "a: T", "a=v", "a: T = v",
// "*args", "*args: T", "**kw" and the bare "*" that ends the positional ones.
func defParam(param build.Expr) (builtins.Param, bool) {
	switch pt := param.(type) {
	case *build.Ident:
		return builtins.Param{Name: pt.Name, Required: true}, true
	case *build.TypedIdent:
		return builtins.Param{Name: pt.GetIdent().Name, Type: build.FormatString(pt.Type), Required: true}, true
	case *build.AssignExpr:
		p, ok := defParam(pt.LHS)
		if !ok {
			return p, false
		}
		p.Required = false
		p.Default = signatureDefault(pt.RHS)
		return p, true
	case *build.UnaryExpr:
		if pt.X == nil && pt.Op == "*" {
			return builtins.Param{Name: keywordOnlyMarker}, true
		}
		p, ok := defParam(pt.X)
		if !ok {
			return p, false
		}
		p.Required = false
		p.Variadic = pt.Op == "*"
		p.KWArgs = pt.Op == "**"
		return p, true
	}
	return builtins.Param{}, false
}

// signatureDefault renders a default value as hover does: on one line, and cut
// when it is long.
func signatureDefault(value build.Expr) string {
	parsed, err := (&syntax.FileOptions{Set: true}).ParseExpr("", build.FormatString(value), 0)
	if err != nil {
		return "..."
	}
	return hoverDefault(docgen.FormatExpr(parsed))
}

// keywordOnlyMarker is the name of the bare "*" that ends the positional
// parameters of a def. It is part of the label but is not a parameter.
const keywordOnlyMarker = "*"

// positionalOnlyMarker is the name of the "/" that ends the parameters without a
// keyword in a dialect file. "/" is not in the Starlark spec; the files follow Python.
const positionalOnlyMarker = "/"

func isKeywordOnlyMarker(p builtins.Param) bool {
	return p.Name == keywordOnlyMarker && !p.Variadic && !p.KWArgs
}

func isPositionalOnlyMarker(p builtins.Param) bool {
	return p.Name == positionalOnlyMarker && !p.Variadic && !p.KWArgs
}

// noActiveParameter asks buildSignatureHelp to highlight nothing.
const noActiveParameter = -1

// callParameters gives signature help and keyword completion the same
// parameter indices, excluding the two separator markers.
type callParameters struct {
	params                     []builtins.Param
	positional, positionalOnly int
	variadic, kwargs           int
}

func parametersOf(sig *builtins.Signature) callParameters {
	var params []builtins.Param
	positional := -1    // count of parameters before a bare "*"
	positionalOnly := 0 // count of parameters before a "/"
	for _, p := range sig.Params {
		if isPositionalOnlyMarker(p) {
			positionalOnly = len(params)
			continue
		}
		if isKeywordOnlyMarker(p) {
			positional = len(params)
			continue
		}
		params = append(params, p)
	}
	if positional < 0 {
		positional = len(params)
	}
	variadic, kwargs := noActiveParameter, noActiveParameter
	for i, p := range params {
		if p.Variadic && variadic < 0 {
			variadic = i
			positional = min(positional, i)
		}
		if p.KWArgs && kwargs < 0 {
			kwargs = i
		}
	}

	return callParameters{params, positional, positionalOnly, variadic, kwargs}
}

// activeParameter returns the index, among the parameters a caller can bind
// (the bare "*" and "/" excluded), that the cursor is on, or noActiveParameter.
//   - A keyword argument is the parameter of that name, or **kwargs when no
//     parameter has it. An argument starting with * or ** is *args or **kwargs.
//   - Any other argument is the first positional parameter that no earlier
//     positional or keyword argument has given, else *args when no keyword
//     was given.
//   - Parameters after *args or a bare "*" are reachable only by keyword, and those
//     before a "/" only by position.
func activeParameter(sig *builtins.Signature, call *callContext) int {
	p := parametersOf(sig)
	switch {
	case call.Unpack == "**":
		return p.kwargs
	case call.Unpack == "*":
		return p.variadic
	case call.Keyword != "":
		for i, param := range p.params {
			if i >= p.positionalOnly && param.Name == call.Keyword && !param.Variadic && !param.KWArgs {
				return i
			}
		}
		return p.kwargs
	}
	for i := call.Positional; i < p.positional; i++ {
		if i < p.positionalOnly || !slices.Contains(call.Keywords, p.params[i].Name) {
			return i
		}
	}
	if len(call.Keywords) > 0 {
		return noActiveParameter
	}
	return p.variadic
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

		if isKeywordOnlyMarker(p) || isPositionalOnlyMarker(p) {
			continue // shown in the label, but nothing to bind
		}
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

	var active *uint32
	if len(params) > 0 && activeParam != noActiveParameter {
		// An index past the end belongs to the last parameter.
		active = ptrUint32(uint32(min(max(activeParam, 0), len(params)-1)))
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
