package lsp

import (
	"context"
	"encoding/json"
	"log"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/bazelbuild/buildtools/build"
)

// handleSemanticTokensFull handles textDocument/semanticTokens/full requests.
func (s *Server) handleSemanticTokensFull(ctx context.Context, params json.RawMessage) (any, error) {
	var p protocol.SemanticTokensParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}

	// Capture the immutable document snapshot.
	s.mu.RLock()
	doc, ok := s.documents[p.TextDocument.Uri]
	overlapping := s.overlappingTokens
	s.mu.RUnlock()

	if !ok {
		return &protocol.SemanticTokens{Data: []uint32{}}, nil
	}

	s.logger.Printf("semanticTokens/full: %s", p.TextDocument.Uri)

	// Tokenize the content
	tokens := s.tokenizeSnapshot(doc, overlapping)

	// Encode to LSP format
	encoded := encodeTokens(tokens)

	return &protocol.SemanticTokens{
		Data: encoded,
	}, nil
}

// handleSemanticTokensRange handles textDocument/semanticTokens/range requests.
func (s *Server) handleSemanticTokensRange(ctx context.Context, params json.RawMessage) (any, error) {
	var p protocol.SemanticTokensRangeParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}

	// Capture the immutable document snapshot.
	s.mu.RLock()
	doc, ok := s.documents[p.TextDocument.Uri]
	overlapping := s.overlappingTokens
	s.mu.RUnlock()

	if !ok {
		return &protocol.SemanticTokens{Data: []uint32{}}, nil
	}

	s.logger.Printf("semanticTokens/range: %s [%d:%d - %d:%d]",
		p.TextDocument.Uri,
		p.Range.Start.Line, p.Range.Start.Character,
		p.Range.End.Line, p.Range.End.Character)

	// Tokenize the content
	tokens := s.tokenizeSnapshot(doc, overlapping)

	// Filter to range
	filtered := filterTokensInRange(tokens, p.Range)

	// Encode to LSP format
	encoded := encodeTokens(filtered)

	return &protocol.SemanticTokens{
		Data: encoded,
	}, nil
}

func (s *Server) tokenizeDocument(uri, content string, overlapping bool) []SemanticToken {
	return s.tokenizeSnapshot(&Document{URI: uri, Content: content}, overlapping)
}

func (s *Server) tokenizeSnapshot(doc *Document, overlapping bool) []SemanticToken {
	var rules builtins.SemanticRules
	if provider, ok := s.builtins.(builtins.SemanticProvider); ok {
		dialect, kind := s.getDialectAndKind(doc.URI)
		rules = provider.SemanticRules(dialect, kind)
	}
	file, err := doc.parse("", filekind.KindStarlark)
	return tokenizeParsed(doc.Content, overlapping, rules, file, err, doc.lineIndex(), s.logger)
}

// dropDuplicateRanges keeps one token per exact range. Tokens must be sorted.
// A declaration is preferred over a string at the same range (the local name
// of an unaliased load is also its quoted export name).
func dropDuplicateRanges(tokens []SemanticToken) []SemanticToken {
	out := tokens[:0]
	for _, t := range tokens {
		if n := len(out); n > 0 && out[n-1].Line == t.Line && out[n-1].StartChar == t.StartChar && out[n-1].Length == t.Length {
			if out[n-1].Type == TokenString {
				out[n-1] = t
			}
			continue
		}
		out = append(out, t)
	}
	return out
}

// tokenizeContentWith parses Starlark content and returns semantic tokens.
// Unless the client advertised overlappingTokenSupport, no two tokens share a
// range.
func tokenizeContentWith(content string, overlapping bool, rules builtins.SemanticRules) []SemanticToken {
	file, err := parseDefault("", []byte(content))
	return tokenizeParsed(content, overlapping, rules, file, err, newLineIndex(content), log.Default())
}

func tokenizeParsed(content string, overlapping bool, rules builtins.SemanticRules, file *build.File, err error, lines *lineIndex, logger *log.Logger) []SemanticToken {
	var tokens []SemanticToken
	if err != nil {
		// Preserve only lexically certain tokens while the file is incomplete.
		logger.Printf("semantic tokenize parse error: %v", err)
		return lexicalSemanticFallbackWithLines(content, lines)
	}

	// Build global scope
	globalScope := NewScope(nil)
	globalScope.rules = rules
	globalScope.lines = lines

	globalScope.bindings, _ = lexicalBindings(file)
	globalScope.declarations = globalScope.bindings[file]

	// Collect comments from all statements
	tokens = append(tokens, collectComments(file)...)

	// Second pass: tokenize all statements
	for _, stmt := range file.Stmt {
		tokens = append(tokens, tokenizeStmt(stmt, globalScope, content)...)
	}

	// Sort tokens by position (line, then character)
	sortTokens(tokens)
	if !overlapping {
		tokens = dropDuplicateRanges(tokens)
	}

	return tokensToUTF16(tokens, globalScope.lines)
}

// lexicalSemanticFallback highlights unambiguous lexical categories without
// guessing bindings in an invalid or incomplete syntax tree.
func lexicalSemanticFallbackWithLines(content string, lines *lineIndex) []SemanticToken {
	var tokens []SemanticToken
	line, col := 0, 0
	advance := func(text string) {
		for _, r := range text {
			switch r {
			case '\n':
				line++
				col = 0
			case '\r':
			default:
				col++
			}
		}
	}
	emit := func(text string, typ uint32) {
		for n, part := range strings.Split(text, "\n") {
			part = strings.TrimSuffix(part, "\r")
			start := 0
			if n == 0 {
				start = col
			}
			if size := utf8.RuneCountInString(part); size > 0 {
				tokens = append(tokens, SemanticToken{Line: uint32(line + n), StartChar: uint32(start), Length: uint32(size), Type: typ})
			}
		}
	}
	for i := 0; i < len(content); {
		if next, _, trivia := skipCompletionTrivia(content, i, len(content)); trivia {
			kind := TokenString
			if content[i] == '#' {
				kind = TokenComment
			}
			emit(content[i:next], kind)
			advance(content[i:next])
			i = next
			continue
		}
		r, size := utf8.DecodeRuneInString(content[i:])
		if r >= '0' && r <= '9' {
			end := i + size
			for end < len(content) && content[end] >= '0' && content[end] <= '9' {
				end++
			}
			// Emit only complete standalone decimal integers. A digit run
			// after '.', an identifier, or an exponent sign is part of a
			// larger numeric lexeme and must not be highlighted in isolation.
			standalone := true
			if i > 0 {
				prev, _ := utf8.DecodeLastRuneInString(content[:i])
				if prev == '.' || isIdentRune(prev) {
					standalone = false
				}
				if (prev == '+' || prev == '-') && i >= 2 && (content[i-2] == 'e' || content[i-2] == 'E') {
					standalone = false
				}
			}
			if end < len(content) {
				next, _ := utf8.DecodeRuneInString(content[end:])
				if next == '.' || isIdentRune(next) {
					standalone = false
				}
			}
			if standalone {
				emit(content[i:end], TokenNumber)
			}
			advance(content[i:end])
			i = end
			continue
		}
		if isIdentRune(r) {
			end := i + size
			for end < len(content) {
				rr, n := utf8.DecodeRuneInString(content[end:])
				if !isIdentRune(rr) {
					break
				}
				end += n
			}
			word := content[i:end]
			if isKeyword(word) && word != "True" && word != "False" && word != "None" {
				emit(word, TokenKeyword)
			}
			advance(word)
			i = end
			continue
		}
		advance(content[i : i+size])
		i += size
	}
	return tokensToUTF16(tokens, lines)
}

// tokensToUTF16 converts token columns and lengths from rune counts (as
// produced from buildtools positions) to UTF-16 code units, as LSP requires.
func tokensToUTF16(tokens []SemanticToken, li *lineIndex) []SemanticToken {
	if len(tokens) == 0 {
		return tokens
	}
	for i := range tokens {
		t := &tokens[i]
		if int(t.Line) >= len(li.lines) {
			continue
		}
		start := li.utf16Col(int(t.Line), int(t.StartChar))
		end := li.utf16Col(int(t.Line), int(t.StartChar+t.Length))
		t.StartChar = uint32(start)
		t.Length = uint32(max(end-start, 0))
	}
	return tokens
}

// collectComments visits every syntax node, including comments attached to
// closing delimiters. A comment can be attached more than once.
func collectComments(file *build.File) []SemanticToken {
	var tokens []SemanticToken
	seen := make(map[build.Position]bool)
	add := func(comments []build.Comment) {
		for _, c := range comments {
			if !seen[c.Start] {
				seen[c.Start] = true
				tokens = append(tokens, tokenizeComment(c)...)
			}
		}
	}
	addEnd := func(end build.End) {
		add(end.Comments.Before)
		add(end.Comments.Suffix)
		add(end.Comments.After)
	}
	build.Walk(file, func(expr build.Expr, _ []build.Expr) {
		c := expr.Comment()
		add(c.Before)
		add(c.Suffix)
		add(c.After)
		switch e := expr.(type) {
		case *build.ListExpr:
			addEnd(e.End)
		case *build.CallExpr:
			addEnd(e.End)
		case *build.DictExpr:
			addEnd(e.End)
		case *build.SetExpr:
			addEnd(e.End)
		case *build.TupleExpr:
			addEnd(e.End)
		case *build.ParenExpr:
			addEnd(e.End)
		case *build.Comprehension:
			addEnd(e.End)
		case *build.LoadStmt:
			addEnd(e.Rparen)
		case *build.IfStmt:
			addEnd(e.ElsePos)
		}
	})
	return tokens
}

// tokenizeComment creates tokens for a comment.
func tokenizeComment(comment build.Comment) []SemanticToken {
	var tokens []SemanticToken

	start := comment.Start
	text := comment.Token

	tokens = append(tokens, SemanticToken{
		Line:      uint32(start.Line - 1), // 0-based
		StartChar: uint32(start.LineRune - 1),
		Length:    uint32(utf8.RuneCountInString(text)), // converted to UTF-16 later
		Type:      TokenComment,
		Modifiers: 0,
	})

	return tokens
}

// tokenizeStmt tokenizes a statement.
func tokenizeStmt(stmt build.Expr, scope *Scope, content string) []SemanticToken {
	var tokens []SemanticToken

	switch s := stmt.(type) {
	case *build.DefStmt:
		tokens = append(tokens, tokenizeDefStmt(s, scope, content)...)
	case *build.LoadStmt:
		tokens = append(tokens, tokenizeLoadStmt(s, scope.lines)...)
	case *build.ForStmt:
		tokens = append(tokens, tokenizeForStmt(s, scope, content)...)
	case *build.IfStmt:
		tokens = append(tokens, tokenizeIfStmt(s, scope, content, false)...)
	case *build.ReturnStmt:
		tokens = append(tokens, tokenizeReturnStmt(s, scope, content)...)
	case *build.AssignExpr:
		tokens = append(tokens, tokenizeAssignExpr(s, scope, content)...)
	case *build.CallExpr:
		tokens = append(tokens, tokenizeCallExpr(s, scope, content)...)
	case *build.BranchStmt:
		tokens = append(tokens, tokenizeBranchStmt(s)...)
	default:
		// For other expressions, tokenize recursively
		tokens = append(tokens, tokenizeExpr(stmt, scope, content)...)
	}

	return tokens
}

// tokenizeDefStmt tokenizes a function definition.
func tokenizeDefStmt(def *build.DefStmt, parentScope *Scope, content string) []SemanticToken {
	var tokens []SemanticToken

	// "def" keyword
	start := def.Function.StartPos
	tokens = append(tokens, SemanticToken{
		Line:      uint32(start.Line - 1),
		StartChar: uint32(start.LineRune - 1),
		Length:    3, // "def"
		Type:      TokenKeyword,
		Modifiers: 0,
	})

	// Function name
	nameStart, _ := defNamePosition(parentScope.lines, def)
	if nameStart.Line > 0 {
		tokens = append(tokens, SemanticToken{
			Line:      uint32(nameStart.Line - 1),
			StartChar: uint32(nameStart.LineRune - 1),
			Length:    uint32(utf8.RuneCountInString(def.Name)),
			Type:      TokenFunction,
			Modifiers: ModDeclaration | ModDefinition,
		})
	}

	// Create function scope
	funcScope := parentScope.child(def)

	// Parameters
	for _, param := range def.Params {
		tokens = append(tokens, tokenizeParameter(param, funcScope, content)...)
	}

	// Function body
	for _, stmt := range def.Body {
		tokens = append(tokens, tokenizeStmt(stmt, funcScope, content)...)
	}

	return tokens
}

// tokenizeParameter tokenizes a function parameter.
func tokenizeParameter(param build.Expr, scope *Scope, content string) []SemanticToken {
	var tokens []SemanticToken

	switch p := param.(type) {
	case *build.Ident:
		scope.Define(p.Name, SymbolParameter)
		start, _ := p.Span()
		tokens = append(tokens, SemanticToken{
			Line:      uint32(start.Line - 1),
			StartChar: uint32(start.LineRune - 1),
			Length:    uint32(utf8.RuneCountInString(p.Name)),
			Type:      TokenParameter,
			Modifiers: ModDeclaration,
		})

	case *build.AssignExpr:
		// param = default
		if ident, ok := p.LHS.(*build.Ident); ok {
			scope.Define(ident.Name, SymbolParameter)
			start, _ := ident.Span()
			tokens = append(tokens, SemanticToken{
				Line:      uint32(start.Line - 1),
				StartChar: uint32(start.LineRune - 1),
				Length:    uint32(utf8.RuneCountInString(ident.Name)),
				Type:      TokenParameter,
				Modifiers: ModDeclaration,
			})
		}
		// Tokenize default value
		tokens = append(tokens, tokenizeExpr(p.RHS, scope.parent, content)...)

	case *build.UnaryExpr:
		// *args or **kwargs
		if ident, ok := p.X.(*build.Ident); ok {
			scope.Define(ident.Name, SymbolParameter)
			start, _ := ident.Span()
			tokens = append(tokens, SemanticToken{
				Line:      uint32(start.Line - 1),
				StartChar: uint32(start.LineRune - 1),
				Length:    uint32(utf8.RuneCountInString(ident.Name)),
				Type:      TokenParameter,
				Modifiers: ModDeclaration,
			})
		}
	}

	return tokens
}

// tokenizeLoadStmt tokenizes a load statement.
func tokenizeLoadStmt(load *build.LoadStmt, lines *lineIndex) []SemanticToken {
	var tokens []SemanticToken

	// "load" keyword
	start := load.Load
	tokens = append(tokens, SemanticToken{
		Line:      uint32(start.Line - 1),
		StartChar: uint32(start.LineRune - 1),
		Length:    4, // "load"
		Type:      TokenKeyword,
		Modifiers: 0,
	})

	// Module path may span multiple lines.
	tokens = append(tokens, tokenizeString(load.Module, builtins.SemanticRules{}, lines)...)

	// Imported symbols
	for i, from := range load.From {
		fStart, fEnd := from.Span()
		tokens = append(tokens, SemanticToken{
			Line:      uint32(fStart.Line - 1),
			StartChar: uint32(fStart.LineRune - 1),
			Length:    uint32(fEnd.LineRune - fStart.LineRune),
			Type:      TokenString,
			Modifiers: 0,
		})

		// Local name (if aliased or same)
		to := load.To[i]
		tStart, _ := to.Span()
		tokens = append(tokens, SemanticToken{
			Line:      uint32(tStart.Line - 1),
			StartChar: uint32(tStart.LineRune - 1),
			Length:    uint32(utf8.RuneCountInString(to.Name)),
			Type:      TokenVariable,
			Modifiers: ModDeclaration,
		})
	}

	return tokens
}

// tokenizeForStmt tokenizes a for loop.
func tokenizeForStmt(f *build.ForStmt, parentScope *Scope, content string) []SemanticToken {
	var tokens []SemanticToken

	// "for" keyword
	start := f.For
	tokens = append(tokens, SemanticToken{
		Line:      uint32(start.Line - 1),
		StartChar: uint32(start.LineRune - 1),
		Length:    3, // "for"
		Type:      TokenKeyword,
		Modifiers: 0,
	})

	// Loop variable(s)
	tokens = append(tokens, tokenizeExpr(f.Vars, parentScope, content)...)

	// "in" keyword - find it between vars and iterable
	_, varsEnd := f.Vars.Span()
	iterStart, _ := f.X.Span()
	inPos := findKeywordPosition(parentScope.lines, "in", varsEnd.Line, varsEnd.LineRune, iterStart.Line, iterStart.LineRune)
	if inPos.Line > 0 {
		tokens = append(tokens, SemanticToken{
			Line:      uint32(inPos.Line - 1),
			StartChar: uint32(inPos.LineRune - 1),
			Length:    2, // "in"
			Type:      TokenKeyword,
			Modifiers: 0,
		})
	}

	tokens = append(tokens, tokenizeExpr(f.X, parentScope, content)...)

	// Body
	for _, stmt := range f.Body {
		tokens = append(tokens, tokenizeStmt(stmt, parentScope, content)...)
	}

	return tokens
}

// tokenizeIfStmt tokenizes an if statement.
func tokenizeIfStmt(i *build.IfStmt, scope *Scope, content string, isElif bool) []SemanticToken {
	var tokens []SemanticToken

	// buildtools represents elif as an IfStmt at the else position.
	start := i.If
	length := uint32(2)
	if isElif {
		length = 4
	}
	tokens = append(tokens, SemanticToken{
		Line:      uint32(start.Line - 1),
		StartChar: uint32(start.LineRune - 1),
		Length:    length,
		Type:      TokenKeyword,
		Modifiers: 0,
	})

	// Condition
	tokens = append(tokens, tokenizeExpr(i.Cond, scope, content)...)

	// True branch
	for _, stmt := range i.True {
		tokens = append(tokens, tokenizeStmt(stmt, scope, content)...)
	}

	// An elif is a nested IfStmt beginning at ElsePos; a nested if under
	// a real else has a distinct position and must keep its own if token.
	if len(i.False) == 1 {
		if nested, ok := i.False[0].(*build.IfStmt); ok && nested.If == i.ElsePos.Pos {
			tokens = append(tokens, tokenizeIfStmt(nested, scope, content, true)...)
			return tokens
		}
	}
	if len(i.False) > 0 && i.ElsePos.Pos.Line > 0 {
		pos := i.ElsePos.Pos
		tokens = append(tokens, SemanticToken{Line: uint32(pos.Line - 1), StartChar: uint32(pos.LineRune - 1), Length: 4, Type: TokenKeyword})
	}
	for _, stmt := range i.False {
		tokens = append(tokens, tokenizeStmt(stmt, scope, content)...)
	}

	return tokens
}

// tokenizeBranchStmt tokenizes pass, break, continue statements.
func tokenizeBranchStmt(b *build.BranchStmt) []SemanticToken {
	var tokens []SemanticToken

	pos := b.TokenPos
	keyword := b.Token // "pass", "break", or "continue"

	tokens = append(tokens, SemanticToken{
		Line:      uint32(pos.Line - 1),
		StartChar: uint32(pos.LineRune - 1),
		Length:    uint32(utf8.RuneCountInString(keyword)),
		Type:      TokenKeyword,
		Modifiers: 0,
	})

	return tokens
}

// tokenizeReturnStmt tokenizes a return statement.
func tokenizeReturnStmt(r *build.ReturnStmt, scope *Scope, content string) []SemanticToken {
	var tokens []SemanticToken

	// "return" keyword
	start := r.Return
	tokens = append(tokens, SemanticToken{
		Line:      uint32(start.Line - 1),
		StartChar: uint32(start.LineRune - 1),
		Length:    6, // "return"
		Type:      TokenKeyword,
		Modifiers: 0,
	})

	// Return value
	if r.Result != nil {
		tokens = append(tokens, tokenizeExpr(r.Result, scope, content)...)
	}

	return tokens
}

// tokenizeAssignExpr tokenizes an assignment.
func tokenizeAssignExpr(a *build.AssignExpr, scope *Scope, content string) []SemanticToken {
	var tokens []SemanticToken

	tokens = append(tokens, tokenizeExpr(a.LHS, scope, content)...)
	// RHS
	tokens = append(tokens, tokenizeExpr(a.RHS, scope, content)...)

	return tokens
}

// tokenizeCallExpr tokenizes a function call.
func tokenizeCallExpr(c *build.CallExpr, scope *Scope, content string) []SemanticToken {
	var tokens []SemanticToken

	// Function being called
	switch fn := c.X.(type) {
	case *build.Ident:
		tokens = append(tokens, tokenizeIdentInCallContext(fn, scope)...)

	case *build.DotExpr:
		// x.method()
		tokens = append(tokens, tokenizeExpr(fn.X, scope, content)...)

		// Method name
		nameStart, _ := fn.NamePos, fn.NamePos
		tokens = append(tokens, SemanticToken{
			Line:      uint32(nameStart.Line - 1),
			StartChar: uint32(nameStart.LineRune - 1),
			Length:    uint32(utf8.RuneCountInString(fn.Name)),
			Type:      TokenMethod,
			Modifiers: 0,
		})

	default:
		tokens = append(tokens, tokenizeExpr(c.X, scope, content)...)
	}

	// Arguments
	for _, arg := range c.List {
		switch a := arg.(type) {
		case *build.AssignExpr:
			// keyword=value
			if ident, ok := a.LHS.(*build.Ident); ok {
				start, _ := ident.Span()
				tokens = append(tokens, SemanticToken{
					Line:      uint32(start.Line - 1),
					StartChar: uint32(start.LineRune - 1),
					Length:    uint32(utf8.RuneCountInString(ident.Name)),
					Type:      TokenProperty,
					Modifiers: 0,
				})
			}
			tokens = append(tokens, tokenizeExpr(a.RHS, scope, content)...)
		default:
			tokens = append(tokens, tokenizeExpr(arg, scope, content)...)
		}
	}

	return tokens
}

// tokenizeIdentInCallContext tokenizes an identifier in function call position.
func tokenizeIdentInCallContext(ident *build.Ident, scope *Scope) []SemanticToken {
	var tokens []SemanticToken

	start, _ := ident.Span()
	name := ident.Name

	typ := TokenFunction
	mods := uint32(0)

	_, bound := scope.Lookup(name)
	if !bound && IsStarlarkBuiltinFunc(name) {
		mods |= ModDefaultLibrary
	} else if !bound && slices.Contains(scope.rules.Namespaces, name) {
		typ = TokenNamespace
		mods |= ModDefaultLibrary | ModReadonly
	}

	tokens = append(tokens, SemanticToken{
		Line:      uint32(start.Line - 1),
		StartChar: uint32(start.LineRune - 1),
		Length:    uint32(utf8.RuneCountInString(name)),
		Type:      typ,
		Modifiers: mods,
	})

	return tokens
}

// tokenizeExpr tokenizes a general expression.
func tokenizeExpr(expr build.Expr, scope *Scope, content string) []SemanticToken {
	var tokens []SemanticToken

	switch e := expr.(type) {
	case *build.Ident:
		tokens = append(tokens, tokenizeIdent(e, scope)...)
	case *build.ParenExpr:
		tokens = append(tokens, tokenizeExpr(e.X, scope, content)...)

	case *build.StringExpr:
		tokens = append(tokens, tokenizeString(e, scope.rules, scope.lines)...)

	case *build.LiteralExpr:
		start, end := e.Span()
		tokens = append(tokens, SemanticToken{
			Line:      uint32(start.Line - 1),
			StartChar: uint32(start.LineRune - 1),
			Length:    uint32(end.LineRune - start.LineRune),
			Type:      TokenNumber,
			Modifiers: 0,
		})

	case *build.ListExpr:
		for _, elem := range e.List {
			tokens = append(tokens, tokenizeExpr(elem, scope, content)...)
		}

	case *build.DictExpr:
		for _, entry := range e.List {
			kv := entry
			tokens = append(tokens, tokenizeExpr(kv.Key, scope, content)...)
			tokens = append(tokens, tokenizeExpr(kv.Value, scope, content)...)
		}

	case *build.TupleExpr:
		for _, elem := range e.List {
			tokens = append(tokens, tokenizeExpr(elem, scope, content)...)
		}

	case *build.CallExpr:
		tokens = append(tokens, tokenizeCallExpr(e, scope, content)...)

	case *build.BinaryExpr:
		tokens = append(tokens, tokenizeExpr(e.X, scope, content)...)
		tokens = append(tokens, tokenizeExpr(e.Y, scope, content)...)

	case *build.UnaryExpr:
		tokens = append(tokens, tokenizeExpr(e.X, scope, content)...)

	case *build.DotExpr:
		tokens = append(tokens, tokenizeExpr(e.X, scope, content)...)
		// Attribute
		tokens = append(tokens, SemanticToken{
			Line:      uint32(e.NamePos.Line - 1),
			StartChar: uint32(e.NamePos.LineRune - 1),
			Length:    uint32(utf8.RuneCountInString(e.Name)),
			Type:      TokenProperty,
			Modifiers: 0,
		})

	case *build.IndexExpr:
		tokens = append(tokens, tokenizeExpr(e.X, scope, content)...)
		tokens = append(tokens, tokenizeExpr(e.Y, scope, content)...)

	case *build.SliceExpr:
		tokens = append(tokens, tokenizeExpr(e.X, scope, content)...)
		if e.From != nil {
			tokens = append(tokens, tokenizeExpr(e.From, scope, content)...)
		}
		if e.To != nil {
			tokens = append(tokens, tokenizeExpr(e.To, scope, content)...)
		}
		if e.Step != nil {
			tokens = append(tokens, tokenizeExpr(e.Step, scope, content)...)
		}

	case *build.LambdaExpr:
		lambdaScope := scope.child(e)
		for _, param := range e.Function.Params {
			tokens = append(tokens, tokenizeParameter(param, lambdaScope, content)...)
		}
		for _, bodyExpr := range e.Function.Body {
			tokens = append(tokens, tokenizeExpr(bodyExpr, lambdaScope, content)...)
		}

	case *build.Comprehension:
		compScope := scope.child(e)
		tokens = append(tokens, tokenizeExpr(e.Body, compScope, content)...)
		for i, clause := range e.Clauses {
			if fc, ok := clause.(*build.ForClause); ok {
				tokens = append(tokens, tokenizeExpr(fc.Vars, compScope, content)...)
				iterScope := compScope
				if i == 0 {
					iterScope = scope
				}
				tokens = append(tokens, tokenizeExpr(fc.X, iterScope, content)...)
			}
			if ic, ok := clause.(*build.IfClause); ok {
				tokens = append(tokens, tokenizeExpr(ic.Cond, compScope, content)...)
			}
		}

	case *build.ConditionalExpr:
		tokens = append(tokens, tokenizeExpr(e.Then, scope, content)...)
		tokens = append(tokens, tokenizeExpr(e.Test, scope, content)...)
		tokens = append(tokens, tokenizeExpr(e.Else, scope, content)...)
	}

	return tokens
}

// tokenizeIdent tokenizes an identifier.
func tokenizeIdent(ident *build.Ident, scope *Scope) []SemanticToken {
	var tokens []SemanticToken

	start, _ := ident.Span()
	name := ident.Name

	typ := TokenVariable
	mods := uint32(0)

	if scope.declarations[name] == ident {
		mods = ModDeclaration
	} else if kind, ok := scope.Lookup(name); ok {
		switch kind {
		case SymbolParameter:
			typ = TokenParameter
		case SymbolFunction:
			typ = TokenFunction
		case SymbolBuiltin:
			typ = TokenFunction
			mods |= ModDefaultLibrary
		}
	} else if IsStarlarkConstant(name) {
		mods |= ModReadonly | ModDefaultLibrary
	} else if IsStarlarkBuiltinFunc(name) {
		typ = TokenFunction
		mods |= ModDefaultLibrary
	} else if slices.Contains(scope.rules.Namespaces, name) {
		typ = TokenNamespace
		mods |= ModDefaultLibrary | ModReadonly
	}

	tokens = append(tokens, SemanticToken{
		Line:      uint32(start.Line - 1),
		StartChar: uint32(start.LineRune - 1),
		Length:    uint32(utf8.RuneCountInString(name)),
		Type:      typ,
		Modifiers: mods,
	})

	return tokens
}

// tokenizeString tokenizes a string literal.
// For multi-line strings, we create separate tokens per line to avoid LSP issues.
func tokenizeString(s *build.StringExpr, rules builtins.SemanticRules, lines *lineIndex) []SemanticToken {
	var tokens []SemanticToken

	start, end := s.Span()
	typ := TokenString
	for _, prefix := range rules.LabelPrefixes {
		if strings.HasPrefix(s.Value, prefix) {
			typ = TokenLabel
			break
		}
	}

	for line := start.Line; line <= end.Line; line++ {
		from := 0
		if line == start.Line {
			from = start.LineRune - 1
		}
		to := end.LineRune - 1
		if line != end.Line {
			to = utf8.RuneCountInString(lines.line(line - 1))
		}
		if to > from {
			tokens = append(tokens, SemanticToken{Line: uint32(line - 1), StartChar: uint32(from), Length: uint32(to - from), Type: typ})
		}
	}

	return tokens
}

// encodeTokens encodes semantic tokens to LSP delta format.
func encodeTokens(tokens []SemanticToken) []uint32 {
	if len(tokens) == 0 {
		return []uint32{}
	}

	result := make([]uint32, 0, len(tokens)*5)
	prevLine, prevChar := uint32(0), uint32(0)

	for _, tok := range tokens {
		deltaLine := tok.Line - prevLine
		deltaChar := tok.StartChar
		if deltaLine == 0 {
			deltaChar = tok.StartChar - prevChar
		}

		result = append(result,
			deltaLine,
			deltaChar,
			tok.Length,
			tok.Type,
			tok.Modifiers,
		)

		prevLine = tok.Line
		prevChar = tok.StartChar
	}

	return result
}

// filterTokensInRange filters tokens to only those within the given range.
func filterTokensInRange(tokens []SemanticToken, r protocol.Range) []SemanticToken {
	var filtered []SemanticToken

	for _, tok := range tokens {
		// Check if token is within range
		if tok.Line >= uint32(r.Start.Line) && tok.Line <= uint32(r.End.Line) {
			filtered = append(filtered, tok)
		}
	}

	return filtered
}

// sortTokens sorts tokens by position (line, then character).
func sortTokens(tokens []SemanticToken) {
	sort.Slice(tokens, func(i, j int) bool {
		if tokens[i].Line != tokens[j].Line {
			return tokens[i].Line < tokens[j].Line
		}
		return tokens[i].StartChar < tokens[j].StartChar
	})
}

// findKeywordPosition finds a keyword between two positions.
// startCol and endCol are 1-based rune offsets.
func findKeywordPosition(index *lineIndex, keyword string, startLine, startCol, endLine, endCol int) build.Position {
	lines := index.lines

	for lineNum := startLine; lineNum <= endLine && lineNum <= len(lines); lineNum++ {
		lineText := lines[lineNum-1]

		// Convert rune offsets to byte offsets
		fromByte := 0
		if lineNum == startLine && startCol > 1 {
			runeCount := 0
			for fromByte < len(lineText) && runeCount < startCol-1 {
				_, size := utf8.DecodeRuneInString(lineText[fromByte:])
				fromByte += size
				runeCount++
			}
		}

		toByte := len(lineText)
		if lineNum == endLine && endCol > 0 {
			runeCount := 0
			bytePos := 0
			for bytePos < len(lineText) && runeCount < endCol-1 {
				_, size := utf8.DecodeRuneInString(lineText[bytePos:])
				bytePos += size
				runeCount++
			}
			if bytePos < toByte {
				toByte = bytePos
			}
		}

		if fromByte >= toByte {
			continue
		}

		searchArea := lineText[fromByte:toByte]
		idx := strings.Index(searchArea, keyword)
		if idx != -1 {
			// Make sure it's a standalone keyword (not part of another word)
			absPos := fromByte + idx
			// Check character before
			if absPos > 0 && isIdentChar(lineText[absPos-1]) {
				continue
			}
			// Check character after
			afterPos := absPos + len(keyword)
			if afterPos < len(lineText) && isIdentChar(lineText[afterPos]) {
				continue
			}

			// Convert byte position back to rune position (1-based)
			runePos := utf8.RuneCountInString(lineText[:absPos]) + 1
			return build.Position{
				Line:     lineNum,
				LineRune: runePos,
			}
		}
	}

	return build.Position{}
}
