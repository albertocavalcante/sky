package checker

import (
	"fmt"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"go.starlark.net/syntax"
)

// definitionSignature extracts the parameters needed for checking calls. A bare
// star is represented by an unnamed variadic parameter, marking keyword-only
// parameters without accepting surplus positional arguments.
func definitionSignature(def *syntax.DefStmt) builtins.Signature {
	sig := builtins.Signature{Name: def.Name.Name}
	for _, expr := range def.Params {
		var p builtins.Param
		switch x := expr.(type) {
		case *syntax.Ident:
			p.Name, p.Required = x.Name, true
		case *syntax.BinaryExpr:
			if id, ok := x.X.(*syntax.Ident); ok {
				p.Name = id.Name
			}
		case *syntax.TypedParam:
			p.Name, p.Required = x.Name.Name, x.Default == nil
		case *syntax.UnaryExpr:
			p.Variadic = x.Op == syntax.STAR
			p.KWArgs = x.Op == syntax.STARSTAR
			switch arg := x.X.(type) {
			case *syntax.Ident:
				p.Name = arg.Name
			case *syntax.TypedParam:
				p.Name = arg.Name.Name
			}
		}
		sig.Params = append(sig.Params, p)
	}
	return sig
}

// CodeDeprecatedArgument is the code of a call that passes a deprecated
// argument. Editors can mark its range as deprecated.
const CodeDeprecatedArgument = "deprecated-argument"

// checkArguments reports only mismatches that are certain without evaluating
// expansions. It leaves duplicate arguments and malformed syntax to the resolver.
func checkArguments(call *syntax.CallExpr, name string, sig builtins.Signature) []Diagnostic {
	// The map records both recognized keywords and whether they were supplied.
	supplied := make(map[string]bool)
	deprecated := make(map[string]string)
	acceptsArgs, acceptsKeywords := false, false
	for _, p := range sig.Params {
		switch {
		case p.Variadic:
			acceptsArgs = p.Name != ""
		case p.KWArgs:
			acceptsKeywords = true
		default:
			supplied[p.Name] = false
			if p.Deprecated != "" {
				deprecated[p.Name] = p.Deprecated
			}
		}
	}
	var diagnostics []Diagnostic
	report := func(node syntax.Node, message string) {
		start, end := node.Span()
		diagnostics = append(diagnostics, Diagnostic{Pos: start, End: end, Severity: SeverityError, Code: "call-arguments", Message: message})
	}
	pos := 0
	star, starstar := false, false
	for _, arg := range call.Args {
		if x, ok := arg.(*syntax.UnaryExpr); ok {
			if x.Op == syntax.STAR {
				star = true
				continue
			}
			if x.Op == syntax.STARSTAR {
				starstar = true
				continue
			}
		}
		if x, ok := arg.(*syntax.BinaryExpr); ok && x.Op == syntax.EQ {
			if id, ok := x.X.(*syntax.Ident); ok {
				if _, known := supplied[id.Name]; known {
					supplied[id.Name] = true
					if advice, old := deprecated[id.Name]; old {
						start, end := id.Span()
						diagnostics = append(diagnostics, Diagnostic{
							Pos: start, End: end, Severity: SeverityWarning, Code: CodeDeprecatedArgument,
							Message: fmt.Sprintf("%s: argument %q is deprecated; %s", name, id.Name, advice),
						})
					}
				} else if !acceptsKeywords {
					report(id, fmt.Sprintf("%s: unexpected keyword argument %q", name, id.Name))
				}
				continue
			}
		}
		if pos < len(sig.Params) && !sig.Params[pos].Variadic && !sig.Params[pos].KWArgs {
			supplied[sig.Params[pos].Name] = true
			pos++
		} else if !acceptsArgs {
			report(arg, fmt.Sprintf("%s: too many positional arguments", name))
		}
	}
	keywordOnly := false
	for _, p := range sig.Params {
		if p.Variadic {
			keywordOnly = true
		}
		if p.Variadic || p.KWArgs || !p.Required || supplied[p.Name] || starstar || (star && !keywordOnly) {
			continue
		}
		report(call.Fn, fmt.Sprintf("%s: missing required argument %q", name, p.Name))
	}
	return diagnostics
}
