package checker

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.starlark.net/syntax"
)

// checkFormatStrings runs static format-string checks on a resolved file:
//   - format-percent-mismatch (A1): "<fmt>" % args
//   - format-method-mismatch  (A2): "<fmt>".format(...)
func (c *Checker) checkFormatStrings(f *syntax.File, idx *fileIndex) []Diagnostic {
	bazelDialect := c.isBazelDialect(f)
	sev := c.staticBugSeverity(f)
	var diagnostics []Diagnostic
	if !idx.hasAssertFails {
		for _, bin := range idx.percentExprs {
			if d, ok := checkPercentFormat(bin, bazelDialect, sev); ok {
				diagnostics = append(diagnostics, d)
			}
		}
		for _, call := range idx.calls {
			diagnostics = append(diagnostics, checkMethodFormat(call, bazelDialect, sev)...)
		}
		return diagnostics
	}
	syntax.Walk(f, func(n syntax.Node) bool {
		if isAssertFailsCall(n) {
			return false
		}
		switch n := n.(type) {
		case *syntax.BinaryExpr:
			if n.Op == syntax.PERCENT {
				if d, ok := checkPercentFormat(n, bazelDialect, sev); ok {
					diagnostics = append(diagnostics, d)
				}
			}
		case *syntax.CallExpr:
			diagnostics = append(diagnostics, checkMethodFormat(n, bazelDialect, sev)...)
		}
		return true
	})
	return diagnostics
}

// checkPercentFormat validates "<string_literal>" % rhs (A1).
func checkPercentFormat(bin *syntax.BinaryExpr, bazelDialect bool, sev Severity) (Diagnostic, bool) {
	lit, ok := unparen(bin.X).(*syntax.Literal)
	if !ok || lit.Token != syntax.STRING {
		return Diagnostic{}, false
	}
	fmtStr, ok := lit.Value.(string)
	if !ok {
		return Diagnostic{}, false
	}

	start, end := bin.Span()
	parsed, errMsg := parsePercentFormat(fmtStr, bazelDialect)
	if errMsg != "" {
		return Diagnostic{
			Pos:      start,
			End:      end,
			Severity: sev,
			Code:     "format-percent-mismatch",
			Message:  errMsg,
		}, true
	}

	rhs := unparen(bin.Y)
	if parsed.hasMapping {
		// Mapping placeholders %(name)s require a dict/mapping RHS.
		if isStaticallyNonMapping(rhs) {
			return Diagnostic{
				Pos:      start,
				End:      end,
				Severity: sev,
				Code:     "format-percent-mismatch",
				Message:  "format string with mapping key requires a dict argument",
			}, true
		}
		return Diagnostic{}, false
	}

	// In starlark-go (non-Bazel), a dict RHS is treated as a mapping and does
	// not raise "too many arguments" when the format string has 0 placeholders
	// (e.g., "A" % {"unused": 123}).
	if !bazelDialect && parsed.positional == 0 && isStaticMapping(rhs) {
		return Diagnostic{}, false
	}

	gotArgs, known := percentOperandCount(rhs)
	if !known || parsed.positional == gotArgs {
		return Diagnostic{}, false
	}
	return Diagnostic{
		Pos:      start,
		End:      end,
		Severity: sev,
		Code:     "format-percent-mismatch",
		Message: fmt.Sprintf(
			"format string expects %d %s, got %d",
			parsed.positional, pluralize(parsed.positional, "argument", "arguments"), gotArgs,
		),
	}, true
}

type parsedPercentFormat struct {
	positional int
	hasMapping bool
}

// parsePercentFormat parses a Starlark '%' format string and returns the
// placeholder summary or an error message for invalid syntax.
//
// On Bazel dialects, valid '%' conversions are %s, %r, %d, %o, %x, %X, %e, %E,
// %f, %F, %g, %G, and %% (literal percent); mapping keys %(name)s, flags/width/
// precision modifiers, and verbs like %i or %c are rejected.
//
// On non-Bazel dialects (plain starlark-go), %i, %c, and %(name)<verb> mapping
// placeholders are additionally accepted.
func parsePercentFormat(s string, bazelDialect bool) (parsedPercentFormat, string) {
	var res parsedPercentFormat
	for i := 0; i < len(s); {
		pct := strings.IndexByte(s[i:], '%')
		if pct < 0 {
			break
		}
		i += pct + 1
		if i >= len(s) {
			return res, "incomplete '%' format specifier at end of format string"
		}
		c := s[i]
		if c == '%' {
			i++
			continue
		}
		isMapping := false
		if c == '(' {
			if bazelDialect {
				return res, "unsupported mapping key in '%' format string; Starlark '%' formatting does not support %(name)s"
			}
			closeIdx := strings.IndexByte(s[i+1:], ')')
			if closeIdx < 0 {
				return res, "incomplete mapping key in '%' format string"
			}
			i += closeIdx + 2
			if i >= len(s) {
				return res, "incomplete '%' format specifier at end of format string"
			}
			isMapping = true
			c = s[i]
		}

		valid := false
		switch c {
		case 's', 'r', 'd', 'o', 'x', 'X', 'e', 'E', 'f', 'F', 'g', 'G':
			valid = true
		case 'i', 'c':
			valid = !bazelDialect
		}
		if !valid {
			r, _ := utf8.DecodeRuneInString(s[i:])
			return res, fmt.Sprintf("unsupported format specifier \"%%%c\" in Starlark '%%' formatting", r)
		}
		if isMapping {
			res.hasMapping = true
		} else {
			res.positional++
		}
		i++
	}
	return res, ""
}

func isStaticMapping(expr syntax.Expr) bool {
	switch e := unparen(expr).(type) {
	case *syntax.DictExpr:
		return true
	case *syntax.Comprehension:
		return e.Curly
	}
	return false
}

func isStaticallyNonMapping(expr syntax.Expr) bool {
	switch e := unparen(expr).(type) {
	case *syntax.TupleExpr, *syntax.ListExpr, *syntax.Literal:
		return true
	case *syntax.Comprehension:
		return !e.Curly
	case *syntax.UnaryExpr:
		switch e.Op {
		case syntax.NOT:
			return true
		case syntax.PLUS, syntax.MINUS, syntax.TILDE:
			if lit, ok := unparen(e.X).(*syntax.Literal); ok && (lit.Token == syntax.INT || lit.Token == syntax.FLOAT) {
				return true
			}
		}
	case *syntax.Ident:
		if isBuiltinBinding(e) {
			switch e.Name {
			case "True", "False", "None":
				return true
			}
		}
	}
	return false
}

// percentOperandCount returns the static operand count of the RHS of a '%'
// formatting expression, or (_, false) when the RHS could evaluate to a tuple
// of unknown length at runtime.
func percentOperandCount(expr syntax.Expr) (int, bool) {
	switch e := unparen(expr).(type) {
	case *syntax.TupleExpr:
		return len(e.List), true
	case *syntax.DictExpr, *syntax.ListExpr, *syntax.Comprehension, *syntax.Literal:
		return 1, true
	case *syntax.UnaryExpr:
		switch e.Op {
		case syntax.NOT:
			return 1, true
		case syntax.PLUS, syntax.MINUS, syntax.TILDE:
			if lit, ok := unparen(e.X).(*syntax.Literal); ok && (lit.Token == syntax.INT || lit.Token == syntax.FLOAT) {
				return 1, true
			}
		}
	case *syntax.Ident:
		if isBuiltinBinding(e) {
			switch e.Name {
			case "True", "False", "None":
				return 1, true
			}
		}
	}
	return 0, false
}

// checkMethodFormat validates "<string_literal>".format(...) calls (A2).
func checkMethodFormat(call *syntax.CallExpr, bazelDialect bool, sev Severity) []Diagnostic {
	dot, ok := unparen(call.Fn).(*syntax.DotExpr)
	if !ok || dot.Name.Name != "format" {
		return nil
	}
	lit, ok := unparen(dot.X).(*syntax.Literal)
	if !ok || lit.Token != syntax.STRING {
		return nil
	}
	fmtStr, ok := lit.Value.(string)
	if !ok {
		return nil
	}

	start, end := call.Span()
	parsed, errMsg := parseMethodFormat(fmtStr, bazelDialect)
	if errMsg != "" {
		return []Diagnostic{{
			Pos:      start,
			End:      end,
			Severity: sev,
			Code:     "format-method-mismatch",
			Message:  errMsg,
		}}
	}

	var posCount int
	var hasStarArgs, hasStarStarKwargs bool
	kwargs := make(map[string]bool)
	for _, arg := range call.Args {
		switch a := arg.(type) {
		case *syntax.UnaryExpr:
			if a.Op == syntax.STAR {
				hasStarArgs = true
				continue
			}
			if a.Op == syntax.STARSTAR {
				hasStarStarKwargs = true
				continue
			}
			posCount++
		case *syntax.BinaryExpr:
			if a.Op == syntax.EQ {
				if id, ok := a.X.(*syntax.Ident); ok {
					kwargs[id.Name] = true
				}
				continue
			}
			posCount++
		default:
			posCount++
		}
	}

	var diagnostics []Diagnostic
	if !hasStarArgs && parsed.hasPositional {
		if parsed.usedAuto {
			if parsed.autoCount > posCount {
				diagnostics = append(diagnostics, Diagnostic{
					Pos:      start,
					End:      end,
					Severity: sev,
					Code:     "format-method-mismatch",
					Message: fmt.Sprintf(
						"format string requires %d positional %s, got %d",
						parsed.autoCount, pluralize(parsed.autoCount, "argument", "arguments"), posCount,
					),
				})
			}
		} else if parsed.maxManualIndex >= posCount {
			diagnostics = append(diagnostics, Diagnostic{
				Pos:      start,
				End:      end,
				Severity: sev,
				Code:     "format-method-mismatch",
				Message: fmt.Sprintf(
					"format placeholder {%d} out of range for %d positional %s",
					parsed.maxManualIndex, posCount, pluralize(posCount, "argument", "arguments"),
				),
			})
		}
	}

	if !hasStarStarKwargs && len(parsed.named) > 0 {
		var missing []string
		for _, name := range parsed.named {
			if !kwargs[name] {
				missing = append(missing, strconv.Quote(name))
			}
		}
		if len(missing) == 1 {
			diagnostics = append(diagnostics, Diagnostic{
				Pos:      start,
				End:      end,
				Severity: sev,
				Code:     "format-method-mismatch",
				Message:  fmt.Sprintf("format placeholder %s has no matching keyword argument", missing[0]),
			})
		} else if len(missing) > 1 {
			diagnostics = append(diagnostics, Diagnostic{
				Pos:      start,
				End:      end,
				Severity: sev,
				Code:     "format-method-mismatch",
				Message:  fmt.Sprintf("format placeholders %s have no matching keyword arguments", strings.Join(missing, ", ")),
			})
		}
	}

	return diagnostics
}

type parsedMethodFormat struct {
	hasPositional  bool
	usedAuto       bool
	autoCount      int
	maxManualIndex int
	named          []string
}

// parseMethodFormat parses a Starlark str.format template string.
//
// Supported replacement fields: {}, {0}, {name}, and escaped braces {{ / }}.
// On non-Bazel dialects (plain starlark-go), !s and !r conversion suffixes
// (e.g. {!s}, {!r}, {x!r}, {0!s}) are also accepted.
// Rejects unmatched braces, nested braces, format specs ({:...}), attribute
// access ({x.y}), index access ({x[0]}), negative indices ({-1}), and mixing
// automatic {} with manual numbered {0} fields.
func parseMethodFormat(s string, bazelDialect bool) (parsedMethodFormat, string) {
	var res parsedMethodFormat
	var usedManual bool
	seenNamed := make(map[string]bool)

	for i := 0; i < len(s); {
		switch s[i] {
		case '{':
			if i+1 < len(s) && s[i+1] == '{' {
				i += 2
				continue
			}
			closeIdx := strings.IndexByte(s[i+1:], '}')
			if closeIdx < 0 {
				return res, "unmatched '{' in format string"
			}
			field := s[i+1 : i+1+closeIdx]
			i += closeIdx + 2

			if strings.ContainsRune(field, '{') {
				return res, "nested replacement fields are not supported in Starlark str.format"
			}
			if strings.ContainsRune(field, ':') {
				return res, fmt.Sprintf("format specifiers are not supported in Starlark str.format: %q", "{"+field+"}")
			}
			if before, conv, hasBang := strings.Cut(field, "!"); hasBang {
				if bazelDialect {
					return res, fmt.Sprintf("conversion suffixes are not supported in Bazel str.format: %q", "{"+field+"}")
				}
				if conv != "s" && conv != "r" {
					return res, fmt.Sprintf("unsupported conversion %q in Starlark str.format: %q", "!"+conv, "{"+field+"}")
				}
				field = before
			}
			if strings.ContainsRune(field, '.') {
				return res, fmt.Sprintf("attribute access is not supported in Starlark str.format: %q", "{"+field+"}")
			}
			if strings.ContainsAny(field, "[]") {
				return res, fmt.Sprintf("index access is not supported in Starlark str.format: %q", "{"+field+"}")
			}

			switch {
			case field == "":
				if usedManual {
					return res, "cannot mix automatic '{}' and manual numbered placeholders in format string"
				}
				res.usedAuto = true
				res.hasPositional = true
				res.autoCount++
			case isASCIIDigits(field):
				if res.usedAuto {
					return res, "cannot mix automatic '{}' and manual numbered placeholders in format string"
				}
				usedManual = true
				res.hasPositional = true
				idx, err := strconv.Atoi(field)
				if err != nil {
					return res, fmt.Sprintf("format placeholder index %q overflows integer range", field)
				}
				if idx > res.maxManualIndex {
					res.maxManualIndex = idx
				}
			case len(field) > 1 && field[0] == '-' && isASCIIDigits(field[1:]):
				return res, fmt.Sprintf("negative positional index %q in format string", field)
			default:
				if !seenNamed[field] {
					seenNamed[field] = true
					res.named = append(res.named, field)
				}
			}

		case '}':
			if i+1 < len(s) && s[i+1] == '}' {
				i += 2
				continue
			}
			return res, "single '}' encountered in format string"

		default:
			i++
		}
	}
	return res, ""
}

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func pluralize(n int, singular, plural string) string {
	if n == 1 {
		return singular
	}
	return plural
}
