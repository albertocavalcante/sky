package buildtools

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/bazel-contrib/buildtools/v10/build"
	"github.com/bazel-contrib/buildtools/v10/warn"
)

type unnamedMacroCheck func(*build.File, *warn.FileReader) []*warn.LinterFinding

// replaceMacroReason replaces occurrences of `another macro "<name>" on line <digits>.`
// with reason.
func replaceMacroReason(msg, reason string) string {
	const prefix = `another macro "`
	const mid = `" on line `

	var out strings.Builder
	rest := msg
	for {
		start := strings.Index(rest, prefix)
		if start < 0 {
			out.WriteString(rest)
			return out.String()
		}
		afterPrefix := rest[start+len(prefix):]
		quote := strings.IndexByte(afterPrefix, '"')
		if quote < 0 || !strings.HasPrefix(afterPrefix[quote:], mid) {
			out.WriteString(rest[:start+len(prefix)])
			rest = afterPrefix
			continue
		}
		digits := afterPrefix[quote+len(mid):]
		n := 0
		for n < len(digits) && digits[n] >= '0' && digits[n] <= '9' {
			n++
		}
		if n == 0 || n >= len(digits) || digits[n] != '.' {
			out.WriteString(rest[:start+len(prefix)])
			rest = afterPrefix
			continue
		}
		out.WriteString(rest[:start])
		out.WriteString(reason)
		rest = digits[n+1:]
	}
}

// unnamedMacroFindings runs the unnamed-macro check and makes its result
// stable. Upstream walks the calls of a function in map order. That decides
// which call its message cites and, when functions call each other, whether it
// sees that a function is a macro.
//
// So the check runs on functions with one call each, which leaves no order to
// depend on, and the message cites the first call to a rule or macro in the
// source.
func unnamedMacroFindings(f *build.File, reader *warn.FileReader, check unnamedMacroCheck) []*warn.LinterFinding {
	// Upstream is always right about the first function it looks at, so an
	// empty result can be trusted.
	if len(check(f, reader)) == 0 {
		return nil
	}
	macros := macroNames(f, reader, check)

	const someRule = "some rule"
	reasons := make(map[string]string) // by function name
	simple := *f
	simple.Stmt = []build.Expr{ruleDeclaration(someRule)}
	for _, stmt := range f.Stmt {
		def, ok := stmt.(*build.DefStmt)
		if !ok {
			continue
		}
		callee, reason := "no rule", ""
		build.Walk(def, func(expr build.Expr, _ []build.Expr) {
			call, ok := expr.(*build.CallExpr)
			if !ok || reason != "" {
				return
			}
			// Recursion is not a reason.
			if name := calleeName(call); name != def.Name && macros[name] {
				start, _ := call.Span()
				callee, reason = someRule, fmt.Sprintf("another macro %q on line %d.", name, start.Line)
			}
		})
		reasons[def.Name] = reason
		simpleDef := *def
		simpleDef.Body = []build.Expr{&build.CallExpr{X: &build.Ident{Name: callee}}}
		simple.Stmt = append(simple.Stmt, &simpleDef)
	}

	found := check(&simple, reader)
	for _, finding := range found {
		if _, afterFirst, ok := strings.Cut(finding.Message, `"`); ok {
			if name, _, ok := strings.Cut(afterFirst, `"`); ok {
				finding.Message = replaceMacroReason(finding.Message, reasons[name])
			}
		}
	}
	return found
}

// macroNames returns the rules and macros among the functions that f defines
// or calls, named as in calleeName. The check reports an extra function for
// each name, which only calls that name, if the name is a rule or macro. One
// run can miss functions that call each other, so the names found are declared
// as rules for the next run, until a run finds no more.
func macroNames(f *build.File, reader *warn.FileReader, check unnamedMacroCheck) map[string]bool {
	callees := make(map[string]build.Expr)
	defined := make(map[string]bool)
	for _, stmt := range f.Stmt {
		def, ok := stmt.(*build.DefStmt)
		if !ok {
			continue
		}
		defined[def.Name] = true
		callees[def.Name] = &build.Ident{Name: def.Name}
		build.Walk(def, func(expr build.Expr, _ []build.Expr) {
			if call, ok := expr.(*build.CallExpr); ok {
				if name := calleeName(call); name != "" {
					callees[name] = call.X
				}
			}
		})
	}
	names := slices.Sorted(maps.Keys(callees))

	macros := make(map[string]bool)
	for {
		probed := *f
		probed.Stmt = slices.Clone(f.Stmt)
		for i, name := range names {
			if macros[name] {
				if defined[name] {
					probed.Stmt = append(probed.Stmt, ruleDeclaration(name))
				}
				continue
			}
			probed.Stmt = append(probed.Stmt, &build.DefStmt{
				Name: fmt.Sprintf("probe %d", i),
				Function: build.Function{
					StartPos: build.Position{Byte: -1 - i}, // identifies the probe
					Body:     []build.Expr{&build.CallExpr{X: callees[name]}},
				},
			})
		}
		before := len(macros)
		for _, finding := range check(&probed, reader) {
			if start := finding.Start.Byte; start < 0 {
				macros[names[-1-start]] = true
			}
		}
		if len(macros) == before {
			return macros
		}
	}
}

// ruleDeclaration returns the statement name = rule().
func ruleDeclaration(name string) build.Expr {
	return &build.AssignExpr{
		LHS: &build.Ident{Name: name},
		Op:  "=",
		RHS: &build.CallExpr{X: &build.Ident{Name: "rule"}},
	}
}

// calleeName returns the name of a call as upstream's message writes it: a
// plain name or native.name. It returns "" for other calls.
func calleeName(call *build.CallExpr) string {
	switch x := call.X.(type) {
	case *build.Ident:
		return x.Name
	case *build.DotExpr:
		if id, ok := x.X.(*build.Ident); ok && id.Name == "native" {
			return "native." + x.Name
		}
	}
	return ""
}
