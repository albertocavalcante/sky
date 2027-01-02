package linter

import (
	"bytes"
	"slices"
	"strings"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/lexical"
)

func isRuleSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f'
}

// ruleListPrefix returns the leading comma-separated rule list in s such as
// "a, b ,c", stopping before trailing prose that is not joined by a comma.
func ruleListPrefix(s string) string {
	i := 0
	for i < len(s) && !isRuleSpace(s[i]) && s[i] != ',' {
		i++
	}
	for {
		end := i
		j := i
		for j < len(s) && isRuleSpace(s[j]) {
			j++
		}
		if j >= len(s) || s[j] != ',' {
			return s[:end]
		}
		i = j + 1
		for i < len(s) && isRuleSpace(s[i]) {
			i++
		}
		for i < len(s) && !isRuleSpace(s[i]) && s[i] != ',' {
			i++
		}
	}
}

// SuppressionType represents the type of suppression comment.
type SuppressionType int

const (
	// SuppressionNone indicates no suppression.
	SuppressionNone SuppressionType = iota

	// SuppressionLine suppresses rules on the current line.
	// Format: # skylint: disable=rule-name
	SuppressionLine

	// SuppressionNextLine suppresses rules on the next line.
	// Format: # skylint: disable-next-line=rule-name
	SuppressionNextLine

	// SuppressionInline suppresses rules on the same line as code.
	// Format: code_here()  # skylint: disable=rule-name
	SuppressionInline
)

// Suppression represents a suppression directive parsed from a comment.
type Suppression struct {
	// Type is the type of suppression (line, next-line, inline).
	Type SuppressionType

	// Rules is the list of rule names to suppress.
	// An empty list means suppress all rules.
	Rules []string

	// Line is the 1-based line number where the suppression appears.
	Line int

	// TargetStart and TargetEnd are the 1-based first and last lines of the
	// statement an own-line "disable=" comment applies to. Zero when the
	// directive has no target (other types, or no statement follows).
	TargetStart, TargetEnd int
}

// SuppressionParser parses suppression comments from source code.
type SuppressionParser struct {
	// lines contains the source code split into lines
	lines []string

	// suppressions maps line numbers to their suppressions
	suppressions map[int][]Suppression

	// commentStarts holds, per line index, the offset of the comment-starting
	// "#" outside any string literal, or -1.
	commentStarts []int

	// spans holds, per start line, the last line of the longest syntax node
	// starting there. Nil when the source did not parse.
	spans map[int]int
}

// NewSuppressionParserForFile creates a parser for content using an already
// parsed syntax tree (which may be nil) to resolve what an own-line comment
// applies to.
func NewSuppressionParserForFile(content []byte, file *build.File) *SuppressionParser {
	// Most files have no directive.
	if !bytes.Contains(content, []byte("skylint:")) {
		return &SuppressionParser{}
	}
	source := string(content)
	lines := strings.Split(source, "\n")

	parser := &SuppressionParser{
		lines:        lines,
		suppressions: make(map[int][]Suppression),
	}

	parser.commentStarts = commentStarts(content)
	parser.spans = nodeSpans(file)
	parser.parse()
	return parser
}

// Comments returns the comment of each line of a Starlark file, from its "#",
// or "" where the line has none. A syntax tree does not keep every comment
// where a walk finds it.
func Comments(content []byte) []string {
	lines := strings.Split(string(content), "\n")
	for i, start := range commentStarts(content) {
		if start < 0 {
			lines[i] = ""
		} else {
			lines[i] = strings.TrimRight(lines[i][start:], "\r")
		}
	}
	return lines
}

// commentStarts returns, per line, the byte offset of the "#" that starts a
// comment, or -1 when the line has none.
func commentStarts(content []byte) []int {
	comments, _ := lexical.Scan(content)
	starts := make([]int, 0, bytes.Count(content, []byte("\n"))+1)
	offset := 0
	for line := range bytes.SplitAfterSeq(content, []byte("\n")) {
		start := -1
		for len(comments) > 0 && comments[0].Start < offset+len(line) {
			if start < 0 {
				start = comments[0].Start - offset
			}
			comments = comments[1:]
		}
		starts = append(starts, start)
		offset += len(line)
	}
	return starts
}

// parse scans all lines for suppression comments.
func (p *SuppressionParser) parse() {
	for lineNum, line := range p.lines {
		// Line numbers are 1-based
		currentLine := lineNum + 1

		// Look for skylint comments
		suppressions := p.parseLineForSuppressions(line, p.commentStarts[lineNum], currentLine)
		for i := range suppressions {
			if suppressions[i].Type == SuppressionLine {
				suppressions[i].TargetStart, suppressions[i].TargetEnd = p.nextStatement(lineNum)
			}
		}
		if len(suppressions) > 0 {
			p.suppressions[currentLine] = suppressions
		}
	}
}

// nodeSpans maps each line to the last line of the longest syntax node (a
// statement, or an element of a bracketed expression) that starts on it.
//
// Node.Span follows the first and the last child of a node, so asking it for
// every node of a long chain takes time in the square of its length.
func nodeSpans(file *build.File) map[int]int {
	if file == nil {
		return nil
	}
	spans := make(map[int]int)
	// The last line of each node that ends where its parent does.
	ends := make(map[build.Expr]int)
	build.Walk(file, func(expr build.Expr, stack []build.Expr) {
		// A node that starts with its parent ends no later.
		if expr == nil || len(stack) > 0 && firstChild(stack[len(stack)-1]) == expr {
			return
		}
		end, known := ends[expr]
		if !known {
			_, last := expr.Span()
			end = last.Line
		}
		if child := lastChild(expr); child != nil {
			ends[child] = end
		}
		if line := startLine(expr); end > spans[line] {
			spans[line] = end
		}
	})
	return spans
}

// firstChild returns the child of a long chain that starts where expr does.
func firstChild(expr build.Expr) build.Expr {
	switch expr := expr.(type) {
	case *build.AssignExpr:
		return expr.LHS
	case *build.BinaryExpr:
		return expr.X
	case *build.CallExpr:
		return expr.X
	case *build.ConditionalExpr:
		return expr.Then
	case *build.DotExpr:
		return expr.X
	case *build.IndexExpr:
		return expr.X
	case *build.SliceExpr:
		return expr.X
	}
	return nil
}

// lastChild returns the child of a long chain that ends where expr does.
func lastChild(expr build.Expr) build.Expr {
	switch expr := expr.(type) {
	case *build.AssignExpr:
		return expr.RHS
	case *build.ConditionalExpr:
		return expr.Else
	case *build.LambdaExpr:
		if len(expr.Body) > 0 {
			return expr.Body[len(expr.Body)-1]
		}
	case *build.IfStmt:
		// elif is an if statement that is the only one in the else branch.
		body := expr.False
		if body == nil {
			body = expr.True
		}
		if len(body) > 0 {
			return body[len(body)-1]
		}
	case *build.UnaryExpr:
		return expr.X
	}
	return nil
}

// startLine is the first line of expr, found without looking for its end where
// that takes a walk.
func startLine(expr build.Expr) int {
	for {
		switch e := expr.(type) {
		case *build.AssignExpr:
			expr = e.LHS
		case *build.ConditionalExpr:
			expr = e.Then
		case *build.IfStmt:
			return e.If.Line
		case *build.LambdaExpr:
			return e.StartPos.Line
		case *build.UnaryExpr:
			return e.OpStart.Line
		default:
			start, _ := expr.Span()
			return start.Line
		}
	}
}

// nextStatement returns the 1-based first and last lines of what an own-line
// comment at line index n applies to: the node starting on the next line that
// is neither blank nor a comment, through the end of its span. That matches
// buildifier, where a comment attached to a node covers everything inside
// it: a def, if/elif/else or for block in full, a multi-line statement, or a
// single element when the comment sits inside brackets. Further comment-only
// lines may sit in between, but a blank line detaches the comment. Returns
// 0, 0 when nothing follows.
func (p *SuppressionParser) nextStatement(n int) (start, end int) {
	for j := n + 1; j < len(p.lines); j++ {
		if strings.TrimSpace(p.lines[j]) == "" {
			return 0, 0
		}
		if c := p.commentStarts[j]; c != -1 && strings.TrimSpace(p.lines[j][:c]) == "" {
			continue
		}
		return j + 1, max(j+1, p.spans[j+1])
	}
	return 0, 0
}

// parseLineForSuppressions extracts all suppression directives from a line.
func (p *SuppressionParser) parseLineForSuppressions(line string, commentIdx, lineNum int) []Suppression {
	var suppressions []Suppression

	if commentIdx == -1 {
		return nil
	}

	// Extract everything after the #
	comment := line[commentIdx:]

	// Check if this is a skylint directive
	if !strings.Contains(comment, "skylint:") {
		return nil
	}

	// Look for disable patterns
	if supp := p.parseDisableDirective(line, commentIdx, comment, lineNum); supp != nil {
		suppressions = append(suppressions, *supp)
	}

	if supp := p.parseDisableNextLineDirective(comment, lineNum); supp != nil {
		suppressions = append(suppressions, *supp)
	}

	return suppressions
}

// parseDisableDirective parses a "skylint: disable=rule-name" directive.
func (p *SuppressionParser) parseDisableDirective(line string, commentIdx int, comment string, lineNum int) *Suppression {
	// Look for "skylint: disable=..." (note: not disable-next-line)
	disablePrefix, idx := findDirectivePrefix(comment, "disable=")
	if idx == -1 {
		return nil
	}

	// Extract the rule list
	rulesStr := comment[idx+len(disablePrefix):]
	// Take a comma-separated list (whitespace around commas allowed); stop
	// at the first whitespace that is not followed by a comma-joined name.
	rules, ok := parseDirectiveRules(rulesStr)
	if !ok {
		return nil
	}

	// Determine if this is inline (has code before the comment) or line suppression
	// Check the original line before the comment starts
	codeBeforeComment := strings.TrimSpace(line[:commentIdx])
	if len(codeBeforeComment) > 0 {
		return &Suppression{
			Type:  SuppressionInline,
			Rules: rules,
			Line:  lineNum,
		}
	}

	return &Suppression{
		Type:  SuppressionLine,
		Rules: rules,
		Line:  lineNum,
	}
}

// parseDisableNextLineDirective parses a "skylint: disable-next-line=rule-name" directive.
func (p *SuppressionParser) parseDisableNextLineDirective(comment string, lineNum int) *Suppression {
	// Look for "skylint: disable-next-line=..."
	disablePrefix, idx := findDirectivePrefix(comment, "disable-next-line=")
	if idx == -1 {
		return nil
	}

	// Extract the rule list
	rulesStr := comment[idx+len(disablePrefix):]
	// Take a comma-separated list (whitespace around commas allowed); stop
	// at the first whitespace that is not followed by a comma-joined name.
	rules, ok := parseDirectiveRules(rulesStr)
	if !ok {
		return nil
	}

	return &Suppression{
		Type:  SuppressionNextLine,
		Rules: rules,
		Line:  lineNum,
	}
}

// findDirectivePrefix looks for a skylint directive prefix in a comment.
// It tries both "skylint: <directive>" and "skylint:<directive>" (without space).
// Returns the prefix that was found and its index, or ("", -1) if not found.
func findDirectivePrefix(comment string, directive string) (string, int) {
	// Try with space first
	prefix := "skylint: " + directive
	idx := strings.Index(comment, prefix)
	if idx != -1 {
		return prefix, idx
	}

	// Try without space
	prefix = "skylint:" + directive
	idx = strings.Index(comment, prefix)
	if idx != -1 {
		return prefix, idx
	}

	return "", -1
}

// parseDirectiveRules extracts the rule list following "disable=". An empty
// or "all" list means every rule (empty slice, ok). A nonempty list that
// contains no rule names (e.g. ",,") is malformed: ok is false and nothing
// must be suppressed.
func parseDirectiveRules(raw string) (rules []string, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return []string{}, true
	}
	rules = parseRuleList(ruleListPrefix(raw))
	if rules == nil {
		return nil, false
	}
	return rules, true
}

// parseRuleList parses a comma-separated list of rule names.
// An empty string, or "all" anywhere in the list, means suppress all rules.
func parseRuleList(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return []string{} // Empty list means all rules
	}

	parts := strings.Split(s, ",")
	var rules []string
	for _, part := range parts {
		rule := strings.TrimSpace(part)
		if rule != "" {
			rules = append(rules, rule)
		}
	}
	if slices.Contains(rules, "all") {
		return []string{}
	}
	return rules
}

// IsSuppressed checks if a finding should be suppressed based on suppression directives.
func (p *SuppressionParser) IsSuppressed(finding Finding) bool {
	line := finding.Line

	// Check for inline suppression on the same line
	if suppressions, exists := p.suppressions[line]; exists {
		for _, supp := range suppressions {
			if supp.Type == SuppressionInline || supp.Type == SuppressionLine {
				if matchesSuppressionRules(finding, supp.Rules) {
					return true
				}
			}
		}
	}

	// An own-line "disable=" comment covers the statement that follows it.
	for _, suppressions := range p.suppressions {
		for _, supp := range suppressions {
			if supp.Type == SuppressionLine && supp.TargetStart > 0 &&
				line >= supp.TargetStart && line <= supp.TargetEnd &&
				matchesSuppressionRules(finding, supp.Rules) {
				return true
			}
		}
	}

	// Check for next-line suppression on the previous line
	if line > 1 {
		if suppressions, exists := p.suppressions[line-1]; exists {
			for _, supp := range suppressions {
				if supp.Type == SuppressionNextLine {
					if matchesSuppressionRules(finding, supp.Rules) {
						return true
					}
				}
			}
		}
	}

	return false
}

// matchesSuppressionRules checks if a finding matches the suppression rules.
// An empty rules list means suppress all rules.
func matchesSuppressionRules(finding Finding, rules []string) bool {
	// Empty list means suppress all rules
	if len(rules) == 0 {
		return true
	}

	// Check if the finding's rule is in the suppression list
	for _, rule := range rules {
		if rule == finding.Rule {
			return true
		}
	}

	return false
}

// FilterSuppressed removes suppressed findings from a list.
func FilterSuppressed(findings []Finding, parser *SuppressionParser) []Finding {
	filtered := make([]Finding, 0, len(findings))
	for _, finding := range findings {
		if !parser.IsSuppressed(finding) {
			filtered = append(filtered, finding)
		}
	}
	return filtered
}
