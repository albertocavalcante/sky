package buildtools

import (
	"fmt"
	"regexp"

	"github.com/bazelbuild/buildtools/build"
	"github.com/bazelbuild/buildtools/warn"
)

var macroReason = regexp.MustCompile(`another macro "[^"]*" on line \d+\.`)

// unnamedMacroFindings runs the unnamed-macro check and makes its messages
// stable. Upstream says why a function is a macro by naming one of its calls
// to a rule or macro, chosen in map order; the first in the source is named
// here.
//
// To learn which calls are to rules or macros, it runs the check again with
// an extra function for each call, which the check reports if they are.
func unnamedMacroFindings(f *build.File, reader *warn.FileReader, check func(*build.File, *warn.FileReader) []*warn.LinterFinding) []*warn.LinterFinding {
	found := check(f, reader)
	if len(found) == 0 {
		return found
	}
	byStart := make(map[int]*warn.LinterFinding, len(found))
	for _, finding := range found {
		byStart[finding.Start.Byte] = finding
	}

	type probe struct {
		finding *warn.LinterFinding
		callee  string
		line    int
	}
	var probes []probe
	probed := *f
	probed.Stmt = append([]build.Expr{}, f.Stmt...)
	for _, stmt := range f.Stmt {
		def, ok := stmt.(*build.DefStmt)
		if !ok {
			continue
		}
		start, _ := def.Span()
		finding := byStart[start.Byte]
		if finding == nil {
			continue
		}
		seen := map[string]bool{def.Name: true} // recursion is not a reason
		build.Walk(def, func(expr build.Expr, _ []build.Expr) {
			call, ok := expr.(*build.CallExpr)
			if !ok {
				return
			}
			callee := calleeName(call)
			if callee == "" || seen[callee] {
				return
			}
			seen[callee] = true
			start, _ := call.Span()
			probes = append(probes, probe{finding, callee, start.Line})
			// The negative offset identifies the probe's finding.
			probed.Stmt = append(probed.Stmt, &build.DefStmt{
				Name: fmt.Sprintf("probe %d", len(probes)),
				Function: build.Function{
					StartPos: build.Position{Byte: -len(probes)},
					Body:     []build.Expr{&build.CallExpr{X: call.X}},
				},
			})
		})
	}

	isMacro := make(map[int]bool)
	for _, finding := range check(&probed, reader) {
		isMacro[-finding.Start.Byte] = true
	}
	named := make(map[*warn.LinterFinding]bool)
	for i, p := range probes {
		if isMacro[i+1] && !named[p.finding] {
			named[p.finding] = true
			reason := fmt.Sprintf("another macro %q on line %d.", p.callee, p.line)
			p.finding.Message = macroReason.ReplaceAllLiteralString(p.finding.Message, reason)
		}
	}
	return found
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
