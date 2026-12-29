package skylint

import (
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

// readerRule reads the expectations. As a rule it sees the tree that the rules
// under test see. No rule of a configuration can have its name.
const readerRule = "want-comments"

// ruleTest is a run of --test.
type ruleTest struct {
	rules []string        // the rules under test
	known map[string]bool // all rules of the configuration
	wants map[string][]want
	bad   []error // comments that are no valid expectation
}

// want is one expectation: a finding of rule on the line, with a message that
// pattern matches, if there is one.
type want struct {
	line    int
	rule    string
	pattern *regexp.Regexp
}

func (w want) String() string {
	if w.pattern == nil {
		return w.rule
	}
	return w.rule + " " + strconv.Quote(w.pattern.String())
}

// newRuleTest turns off every rule that the configuration does not define, and
// registers the reader of the expectations.
func newRuleTest(registry *linter.Registry, config *linter.Config) (*ruleTest, error) {
	t := &ruleTest{known: map[string]bool{}, wants: map[string][]want{}}
	for _, policy := range config.Policies {
		t.known[policy.ID] = true
	}
	for _, check := range config.Checks {
		t.known[check.ID] = true
	}
	if len(t.known) == 0 {
		return nil, fmt.Errorf("--test: the configuration has no rules of its own")
	}
	for _, rule := range registry.AllRules() {
		if !t.known[rule.Name] {
			if err := registry.Disable(rule.Name); err != nil {
				return nil, err
			}
		}
	}
	enabled, err := registry.EnabledRules()
	if err != nil {
		return nil, err
	}
	for _, rule := range enabled {
		t.rules = append(t.rules, rule.Name)
	}
	if len(t.rules) == 0 {
		return nil, fmt.Errorf("--test: every rule of the configuration is off")
	}
	slices.Sort(t.rules)
	if err := registry.Register(&linter.Rule{Name: readerRule, Run: t.read}); err != nil {
		return nil, err
	}
	// The command line may have turned off all rules before this one existed.
	return t, registry.Enable(readerRule)
}

// runsChecks reports whether a check, which is Starlark code, is under test.
func (t *ruleTest) runsChecks(config *linter.Config) bool {
	return slices.ContainsFunc(config.Checks, func(c linter.Check) bool { return slices.Contains(t.rules, c.ID) })
}

var wantWord = regexp.MustCompile(`^#\s*want\b(.*)$`)

// isExpectation tells "# want ns/rule" and its likely mistakes from a comment
// that only says what somebody wants.
func isExpectation(rest string) bool {
	if rest == "" || strings.ContainsRune("\"'`:=(", rune(rest[0])) {
		return true
	}
	return strings.Contains(strings.Fields(rest)[0], "/")
}

func (t *ruleTest) read(p *linter.Pass) (any, error) {
	comments := map[int]build.Comment{} // by offset: one may be seen twice
	build.Walk(p.File, func(expr build.Expr, _ []build.Expr) {
		c := expr.Comment()
		for _, comment := range slices.Concat(c.Before, c.Suffix, c.After) {
			comments[comment.Start.Byte] = comment
		}
	})
	var wants []want
	for _, offset := range slices.Sorted(maps.Keys(comments)) {
		comment := comments[offset]
		found := wantWord.FindStringSubmatch(strings.TrimSpace(comment.Token))
		if found == nil || !isExpectation(strings.TrimSpace(found[1])) {
			continue
		}
		parsed, err := t.parse(comment.Start.Line, strings.TrimSpace(found[1]))
		if err != nil {
			t.bad = append(t.bad, fmt.Errorf("%s:%d: %w", p.FilePath, comment.Start.Line, err))
		}
		wants = append(wants, parsed...)
	}
	t.wants[p.FilePath] = wants
	return nil, nil
}

// parse reads `rule ["pattern"]` once or more. A further comment may follow.
func (t *ruleTest) parse(line int, rest string) ([]want, error) {
	const form = `write # want namespace/rule "pattern"`
	if rest == "" {
		return nil, fmt.Errorf("a want comment names no rule; %s", form)
	}
	var wants []want
	for rest != "" && !strings.HasPrefix(rest, "#") {
		rule, after, _ := strings.Cut(rest, " ")
		if !t.known[rule] {
			return wants, fmt.Errorf("%q is not a rule of the configuration; %s", rule, form)
		}
		next := want{line: line, rule: rule}
		rest = strings.TrimSpace(after)
		if rest != "" && (rest[0] == '"' || rest[0] == '`') {
			quoted, err := strconv.QuotedPrefix(rest)
			if err != nil {
				return wants, fmt.Errorf("%s is not a quoted pattern; for a backslash, such as \\(, use `backquotes`", rest)
			}
			text, err := strconv.Unquote(quoted)
			if err != nil || text == "" {
				return wants, fmt.Errorf("empty or invalid pattern %s", quoted)
			}
			if next.pattern, err = regexp.Compile(text); err != nil {
				return wants, err
			}
			rest = strings.TrimSpace(rest[len(quoted):])
		}
		// A rule that is off is not tested.
		if slices.Contains(t.rules, rule) {
			wants = append(wants, next)
		}
		if rest != "" && rest[0] == '\'' {
			return wants, fmt.Errorf("quote a pattern with \" or `, not '")
		}
	}
	return wants, nil
}

// unmatched pairs as many findings with wants as it can and returns the rest.
func unmatched(findings []linter.Finding, wants []want) ([]linter.Finding, []want) {
	owner := make([]int, len(wants)) // the finding of each want, plus one
	var assign func(finding int, seen []bool) bool
	assign = func(finding int, seen []bool) bool {
		f := findings[finding]
		for i, w := range wants {
			if seen[i] || w.line != f.Line || w.rule != f.Rule || w.pattern != nil && !w.pattern.MatchString(f.Message) {
				continue
			}
			seen[i] = true
			if owner[i] == 0 || assign(owner[i]-1, seen) {
				owner[i] = finding + 1
				return true
			}
		}
		return false
	}
	var extra []linter.Finding
	for i := range findings {
		if !assign(i, make([]bool, len(wants))) {
			extra = append(extra, findings[i])
		}
	}
	var missing []want
	for i, w := range wants {
		if owner[i] == 0 {
			missing = append(missing, w)
		}
	}
	return extra, missing
}

// report compares the findings with the expectations of the files and returns
// the exit code.
func (t *ruleTest) report(stdout, stderr io.Writer, config *linter.Config, result *linter.Result) int {
	code := exitOK
	for _, failure := range result.Errors {
		// One without a path, about finding the files, is already printed.
		if failure.Path != "" {
			cli.Writef(stderr, "skylint: %s: %v\n", failure.Path, failure.Err)
		}
		code = exitError
	}
	for _, err := range t.bad {
		cli.Writef(stderr, "skylint: %v\n", err)
		code = exitError
	}
	if result.Files == 0 {
		cli.Writeln(stderr, "skylint: test: no files, so nothing was tested")
		return exitError
	}
	findings := map[string][]linter.Finding{}
	for _, f := range result.Findings {
		findings[f.FilePath] = append(findings[f.FilePath], f)
	}
	met, failures := 0, 0
	expected := map[string]bool{} // rules that an expectation was met for
	for _, path := range slices.Sorted(maps.Keys(t.wants)) {
		wants := t.wants[path]
		extra, missing := unmatched(findings[path], wants)
		for _, f := range extra {
			cli.Writef(stdout, "%s:%d: unexpected finding: %s (%s)\n", path, f.Line, f.Message, f.Rule)
		}
		for _, w := range missing {
			cli.Writef(stdout, "%s:%d: no finding for %s\n", path, w.line, w)
		}
		failures += len(extra) + len(missing)
		met += len(wants) - len(missing)
		for _, w := range wants {
			if !slices.ContainsFunc(missing, func(m want) bool { return m == w }) {
				expected[w.rule] = true
			}
		}
	}
	for _, rule := range t.rules {
		// A rule that reports nothing would otherwise pass every example.
		if !expected[rule] {
			cli.Writef(stdout, "%s: no example has a finding that it expects\n", rule)
			failures++
		}
	}
	for _, rule := range slices.Sorted(maps.Keys(t.known)) {
		if !slices.Contains(t.rules, rule) {
			cli.Writef(stderr, "skylint: note: %s is off, so it was not tested\n", rule)
		}
	}
	switch {
	case code != exitOK:
		return code
	case failures > 0:
		cli.Writef(stderr, "skylint: test: %d failure(s) in %d file(s)\n", failures, result.Files)
		return exitWarning
	}
	cli.Writef(stderr, "skylint: test: %d expectation(s) met in %d file(s)\n", met, result.Files)
	return exitOK
}
