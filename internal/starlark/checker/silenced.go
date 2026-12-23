package checker

import (
	"bytes"
	"slices"
	"strings"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/parsecompat"
)

// dropSilenced removes the unused names that the author marked, with the comments
// that buildifier reads:
//
//   - "@unused", for the names that the statement with the comment assigns or loads;
//   - "buildifier: disable=unused-variable", or load for a loaded name, for every
//     line of the syntax with the comment, such as a whole function.
//
// The parser of buildtools decides which syntax has a comment, so that it is the
// same as in buildifier. A file that it cannot read keeps its diagnostics.
func dropSilenced(diagnostics []Diagnostic, filename string, src []byte) []Diagnostic {
	if !slices.ContainsFunc(diagnostics, func(d Diagnostic) bool { return d.Code == "unused" }) {
		return diagnostics
	}
	if lower := bytes.ToLower(src); !bytes.Contains(lower, []byte("@unused")) && !bytes.Contains(lower, []byte("disable=")) {
		return diagnostics
	}
	f, err := parsecompat.Parse(build.TypeDefault, filename, src)
	if err != nil {
		return diagnostics
	}

	type place struct{ line, col int }
	at := func(id *build.Ident) place { return place{id.NamePos.Line, id.NamePos.LineRune} }
	loaded := make(map[place]bool)
	marked := make(map[place]bool)
	variablesOff, loadsOff := make(map[int]bool), make(map[int]bool) // by line
	build.Walk(f, func(expr build.Expr, _ []build.Expr) {
		switch expr := expr.(type) {
		case *build.AssignExpr:
			if hasComment(expr, "@unused") {
				build.Walk(expr.LHS, func(n build.Expr, _ []build.Expr) {
					if id, ok := n.(*build.Ident); ok {
						marked[at(id)] = true
					}
				})
			}
		case *build.LoadStmt:
			all := hasComment(expr, "@unused")
			for i, to := range expr.To {
				loaded[at(to)] = true
				marked[at(to)] = all || hasComment(to, "@unused") || hasComment(expr.From[i], "@unused")
			}
		}
		if disables(expr, "unused-variable") {
			addLines(variablesOff, expr)
		}
		if disables(expr, "load") {
			addLines(loadsOff, expr)
		}
	})
	return slices.DeleteFunc(diagnostics, func(d Diagnostic) bool {
		p := place{int(d.Pos.Line), int(d.Pos.Col)}
		off := variablesOff
		if loaded[p] {
			off = loadsOff
		}
		return d.Code == "unused" && (marked[p] || off[p.line])
	})
}

// comments returns the comments of expr in lower case.
func comments(expr build.Expr) []string {
	c := expr.Comment()
	var texts []string
	for _, comment := range slices.Concat(c.Before, c.Suffix, c.After) {
		texts = append(texts, strings.ToLower(comment.Token))
	}
	return texts
}

func hasComment(expr build.Expr, text string) bool {
	return slices.ContainsFunc(comments(expr), func(c string) bool { return strings.Contains(c, text) })
}

// disables reports whether a comment of expr disables rule. Like buildifier, it
// finds the rule anywhere behind the directive.
func disables(expr build.Expr, rule string) bool {
	return slices.ContainsFunc(comments(expr), func(c string) bool {
		for _, directive := range []string{"buildifier: disable=", "buildozer: disable="} {
			if _, rules, ok := strings.Cut(c, directive); ok && strings.Contains(rules, rule) {
				return true
			}
		}
		return false
	})
}

// addLines adds the lines of expr and of the comments above and below it.
func addLines(lines map[int]bool, expr build.Expr) {
	start, end := expr.Span()
	if before := expr.Comment().Before; len(before) > 0 {
		start, _ = before[0].Span()
	}
	if after := expr.Comment().After; len(after) > 0 {
		_, end = after[len(after)-1].Span()
	}
	for line := start.Line; line <= end.Line; line++ {
		lines[line] = true
	}
}
