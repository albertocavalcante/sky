package types

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxParseDepth = 64

var errMaxParseDepth = fmt.Errorf("type expression exceeds maximum nesting depth of %d", maxParseDepth)

// ParseTypeComment parses a "# type: T" comment into a TypeRef.
// Returns an error if the comment is not a valid type comment.
//
// Supported syntax:
//   - Simple types: int, str, bool, None, Any
//   - Generic types: list[str], dict[str, int]
//   - Union types: int | None, str | int | bool, Union[int, str]
//   - Optional sugar: Optional[int] -> int | None
//   - Parenthesized types: (int | str)
//   - Function types: (int, str) -> bool, (...) -> bool, Callable[..., bool]
//   - Nested types: list[dict[str, int]]
//   - Trailing inline comments: # type: int  # count
func ParseTypeComment(comment string) (TypeRef, error) {
	// Strip comment prefix
	comment = strings.TrimSpace(comment)

	// Handle various comment formats
	typeStr := ""
	switch {
	case strings.HasPrefix(comment, "# type:"):
		typeStr = strings.TrimPrefix(comment, "# type:")
	case strings.HasPrefix(comment, "#type:"):
		typeStr = strings.TrimPrefix(comment, "#type:")
	case strings.HasPrefix(comment, "# type :"):
		typeStr = strings.TrimPrefix(comment, "# type :")
	default:
		return nil, fmt.Errorf("not a type comment: %q", comment)
	}

	// Strip any trailing inline comment (e.g. "# type: int  # count")
	if idx := strings.IndexByte(typeStr, '#'); idx >= 0 {
		typeStr = typeStr[:idx]
	}

	typeStr = strings.TrimSpace(typeStr)
	if typeStr == "" {
		return nil, fmt.Errorf("empty type in comment")
	}
	if isTypeIgnore(typeStr) {
		return nil, fmt.Errorf("type ignore comment is not a type annotation: %q", comment)
	}

	p := &typeParser{input: typeStr}
	typ, err := p.parseType()
	if err != nil {
		return nil, err
	}

	// Ensure we consumed all input
	p.skipWhitespace()
	if p.pos < len(p.input) {
		return nil, fmt.Errorf("unexpected characters after type: %q", p.input[p.pos:])
	}

	return typ, nil
}

// isTypeIgnore reports whether typeStr is a PEP 484 type-checker ignore
// directive ("ignore" or "ignore[code, ...]"), which is not a type annotation.
func isTypeIgnore(s string) bool {
	rest, ok := strings.CutPrefix(s, "ignore")
	if !ok {
		return false
	}
	if rest == "" {
		return true
	}
	r, _ := utf8.DecodeRuneInString(rest)
	return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
}

// ParseTypeString parses a type expression string (without the # type: prefix).
func ParseTypeString(typeStr string) (TypeRef, error) {
	typeStr = strings.TrimSpace(typeStr)
	if typeStr == "" {
		return nil, fmt.Errorf("empty type string")
	}

	p := &typeParser{input: typeStr}
	typ, err := p.parseType()
	if err != nil {
		return nil, err
	}

	p.skipWhitespace()
	if p.pos < len(p.input) {
		return nil, fmt.Errorf("unexpected characters after type: %q", p.input[p.pos:])
	}

	return typ, nil
}

// ParseFunctionTypeComment parses a function type comment of the form:
// # type: (T1, T2, ...) -> R
func ParseFunctionTypeComment(comment string) (*FunctionType, error) {
	typ, err := ParseTypeComment(comment)
	if err != nil {
		return nil, err
	}

	ft, ok := typ.(*FunctionType)
	if !ok {
		return nil, fmt.Errorf("expected function type, got %s", typ.String())
	}
	return ft, nil
}

// typeParser is a simple recursive descent parser for type expressions.
type typeParser struct {
	input string
	pos   int
	depth int
}

// parseType is the entry point - parses a complete type expression.
func (p *typeParser) parseType() (TypeRef, error) {
	p.depth++
	if p.depth > maxParseDepth {
		p.depth--
		return nil, errMaxParseDepth
	}
	defer func() { p.depth-- }()

	return p.parseUnion()
}

// parseUnion parses union types: T1 | T2 | ...
func (p *typeParser) parseUnion() (TypeRef, error) {
	left, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}

	types := []TypeRef{left}
	for {
		p.skipWhitespace()
		if !p.match('|') {
			break
		}
		p.skipWhitespace()

		right, err := p.parsePrimary()
		if err != nil {
			return nil, err
		}
		types = append(types, right)
	}

	if len(types) == 1 {
		return types[0], nil
	}
	return Union(types...), nil
}

// parsePrimary parses a single type (not a union).
func (p *typeParser) parsePrimary() (TypeRef, error) {
	p.skipWhitespace()

	// Check for parenthesized type or function type: (T) or (T1, T2) -> R or (...) -> R
	if p.peek() == '(' {
		return p.parseParenOrFunctionType()
	}

	// Parse identifier (type name)
	name, err := p.parseIdent()
	if err != nil {
		return nil, err
	}
	if name == "" {
		if p.pos >= len(p.input) {
			return nil, fmt.Errorf("unexpected end of type expression")
		}
		r, size := utf8.DecodeRuneInString(p.input[p.pos:])
		got := string(r)
		if r == utf8.RuneError && size == 1 {
			got = p.input[p.pos : p.pos+1]
		}
		return nil, fmt.Errorf("expected type name at position %d, got %q", p.pos, got)
	}

	// Handle special types
	switch name {
	case "None":
		return None(), nil
	case "Any":
		return Any(), nil
	case "Optional":
		// Optional[T] is sugar for T | None
		if !p.match('[') {
			return nil, fmt.Errorf("expected '[' after Optional")
		}
		inner, err := p.parseType()
		if err != nil {
			return nil, err
		}
		if !p.match(']') {
			return nil, fmt.Errorf("expected ']' after Optional type argument")
		}
		return Optional(inner), nil
	case "Union":
		if !p.match('[') {
			return nil, fmt.Errorf("expected '[' after Union")
		}
		args, err := p.parseTypeArgs()
		if err != nil {
			return nil, err
		}
		if len(args) == 0 {
			return nil, fmt.Errorf("Union requires at least one type argument")
		}
		return Union(args...), nil
	case "Callable":
		return p.parseCallable()
	}

	// Check for generic arguments: name[T1, T2, ...]
	p.skipWhitespace()
	if p.match('[') {
		args, err := p.parseTypeArgs()
		if err != nil {
			return nil, err
		}
		return &NamedType{Name: name, Args: args}, nil
	}

	return &NamedType{Name: name}, nil
}

// parseParenOrFunctionType parses a parenthesized type (T) or a function type
// () -> R, (...) -> R, (T) -> R, or (T1, T2, ...) -> R.
func (p *typeParser) parseParenOrFunctionType() (TypeRef, error) {
	if !p.match('(') {
		return nil, fmt.Errorf("expected '(' for function type")
	}

	p.skipWhitespace()

	// () -> R
	if p.match(')') {
		return p.parseFunctionReturn(nil, false)
	}

	// (...) -> R
	if p.matchString("...") {
		if !p.match(')') {
			return nil, fmt.Errorf("expected ')' after '...' in function type")
		}
		return p.parseFunctionReturn(nil, true)
	}

	// Parse first type inside parentheses
	first, err := p.parseType()
	if err != nil {
		if errors.Is(err, errMaxParseDepth) {
			return nil, err
		}
		return nil, fmt.Errorf("error parsing function parameter type: %w", err)
	}

	p.skipWhitespace()

	// Single item inside parentheses: either (T) -> R or parenthesized (T)
	if p.match(')') {
		if p.matchString("->") {
			p.skipWhitespace()
			retType, err := p.parseType()
			if err != nil {
				if errors.Is(err, errMaxParseDepth) {
					return nil, err
				}
				return nil, fmt.Errorf("error parsing function return type: %w", err)
			}
			return &FunctionType{
				Params: []ParamType{{Type: first}},
				Return: retType,
			}, nil
		}
		return first, nil
	}

	// Multiple parameter types: (T1, T2, ...) -> R
	params := []ParamType{{Type: first}}
	for p.match(',') {
		p.skipWhitespace()
		paramType, err := p.parseType()
		if err != nil {
			if errors.Is(err, errMaxParseDepth) {
				return nil, err
			}
			return nil, fmt.Errorf("error parsing function parameter type: %w", err)
		}
		params = append(params, ParamType{Type: paramType})
		p.skipWhitespace()
	}

	if !p.match(')') {
		return nil, fmt.Errorf("expected ')' in function type")
	}

	return p.parseFunctionReturn(params, false)
}

func (p *typeParser) parseFunctionReturn(params []ParamType, anyParams bool) (TypeRef, error) {
	p.skipWhitespace()

	if !p.matchString("->") {
		return nil, fmt.Errorf("expected '->' in function type")
	}

	p.skipWhitespace()

	retType, err := p.parseType()
	if err != nil {
		if errors.Is(err, errMaxParseDepth) {
			return nil, err
		}
		return nil, fmt.Errorf("error parsing function return type: %w", err)
	}

	return &FunctionType{Params: params, AnyParams: anyParams, Return: retType}, nil
}

// parseCallable parses Callable[[T1, T2], R] and Callable[..., R] syntax (typing module style).
func (p *typeParser) parseCallable() (TypeRef, error) {
	if !p.match('[') {
		return nil, fmt.Errorf("expected '[' after Callable")
	}

	p.skipWhitespace()

	// Parse parameter types list: [T1, T2, ...] or ...
	var params []ParamType
	var anyParams bool
	if p.match('[') {
		p.skipWhitespace()
		if p.peek() != ']' {
			for {
				p.skipWhitespace()
				paramType, err := p.parseType()
				if err != nil {
					if errors.Is(err, errMaxParseDepth) {
						return nil, err
					}
					return nil, fmt.Errorf("error parsing Callable parameter type: %w", err)
				}
				params = append(params, ParamType{Type: paramType})

				p.skipWhitespace()
				if !p.match(',') {
					break
				}
			}
		}
		if !p.match(']') {
			return nil, fmt.Errorf("expected ']' after Callable parameter types")
		}
	} else if p.matchString("...") {
		anyParams = true
	} else {
		return nil, fmt.Errorf("expected '[' or '...' for Callable parameters")
	}

	p.skipWhitespace()
	if !p.match(',') {
		return nil, fmt.Errorf("expected ',' after Callable parameters")
	}

	p.skipWhitespace()

	// Parse return type
	retType, err := p.parseType()
	if err != nil {
		if errors.Is(err, errMaxParseDepth) {
			return nil, err
		}
		return nil, fmt.Errorf("error parsing Callable return type: %w", err)
	}

	if !p.match(']') {
		return nil, fmt.Errorf("expected ']' after Callable")
	}

	return &FunctionType{Params: params, AnyParams: anyParams, Return: retType}, nil
}

// parseTypeArgs parses comma-separated type arguments within brackets.
// The opening '[' should already be consumed.
func (p *typeParser) parseTypeArgs() ([]TypeRef, error) {
	var args []TypeRef

	for {
		p.skipWhitespace()

		// Handle empty brackets
		if p.peek() == ']' {
			break
		}

		arg, err := p.parseType()
		if err != nil {
			return nil, err
		}
		args = append(args, arg)

		p.skipWhitespace()
		if !p.match(',') {
			break
		}
	}

	if !p.match(']') {
		return nil, fmt.Errorf("expected ']' in generic type")
	}

	return args, nil
}

// parseIdent parses an identifier (type name).
// Supports qualified dotted names like module.Type while rejecting trailing or consecutive dots.
func (p *typeParser) parseIdent() (string, error) {
	start := p.pos

	if !p.consumeIdentSegment() {
		return "", nil
	}

	for p.pos < len(p.input) && p.input[p.pos] == '.' {
		p.pos++
		if !p.consumeIdentSegment() {
			return "", fmt.Errorf("invalid qualified type name %q: expected identifier after '.'", p.input[start:p.pos])
		}
	}

	return p.input[start:p.pos], nil
}

func (p *typeParser) consumeIdentSegment() bool {
	if p.pos >= len(p.input) {
		return false
	}
	r, size := utf8.DecodeRuneInString(p.input[p.pos:])
	if !isIdentStart(r) {
		return false
	}
	p.pos += size

	for p.pos < len(p.input) {
		r, size = utf8.DecodeRuneInString(p.input[p.pos:])
		if !isIdentContinue(r) {
			break
		}
		p.pos += size
	}
	return true
}

func isIdentStart(r rune) bool {
	return unicode.IsLetter(r) || r == '_'
}

func isIdentContinue(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// Helper methods for parsing

func (p *typeParser) peek() byte {
	if p.pos >= len(p.input) {
		return 0
	}
	return p.input[p.pos]
}

func (p *typeParser) match(c byte) bool {
	p.skipWhitespace()
	if p.pos < len(p.input) && p.input[p.pos] == c {
		p.pos++
		return true
	}
	return false
}

func (p *typeParser) matchString(s string) bool {
	p.skipWhitespace()
	if p.pos+len(s) <= len(p.input) && p.input[p.pos:p.pos+len(s)] == s {
		p.pos += len(s)
		return true
	}
	return false
}

func (p *typeParser) skipWhitespace() {
	for p.pos < len(p.input) {
		r, size := utf8.DecodeRuneInString(p.input[p.pos:])
		if !unicode.IsSpace(r) {
			break
		}
		p.pos += size
	}
}
