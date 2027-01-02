package linter

import (
	"slices"
	"strings"
	"testing"

	"github.com/bazel-contrib/buildtools/v10/build"
)

// NewSuppressionParser parses content as generic Starlark to learn statement
// spans.
func NewSuppressionParser(content []byte) *SuppressionParser {
	file, _ := build.ParseDefault("", content)
	return NewSuppressionParserForFile(content, file)
}

// TestSuppressionParser_SameLine verifies "skylint: disable=rule" on the same line.
func TestSuppressionParser_SameLine(t *testing.T) {
	source := `# skylint: disable=rule-name
print("hello")
`
	parser := NewSuppressionParser([]byte(source))

	finding := Finding{
		FilePath: "test.star",
		Line:     1,
		Rule:     "rule-name",
	}

	if !parser.IsSuppressed(finding) {
		t.Error("Finding on line 1 should be suppressed")
	}

	finding2 := Finding{
		FilePath: "test.star",
		Line:     2,
		Rule:     "rule-name",
	}

	// An own-line comment applies to the next statement (documented form).
	if !parser.IsSuppressed(finding2) {
		t.Error("Finding on line 2 should be suppressed by the preceding own-line comment")
	}

	finding3 := Finding{FilePath: "test.star", Line: 2, Rule: "other-rule"}
	if parser.IsSuppressed(finding3) {
		t.Error("A different rule on line 2 should NOT be suppressed")
	}
}

// TestSuppressionParser_HashInString verifies that a "#" inside a string
// literal is not treated as the start of a suppression comment.
func TestSuppressionParser_HashInString(t *testing.T) {
	source := "x = \"# skylint: disable=r x\"\n" + // 1: double-quoted
		"y = '# skylint: disable=r y'\n" + // 2: single-quoted
		"z = \"a \\\" # skylint: disable=r z\"\n" + // 3: escaped quote
		"w = \"\"\"\n" + // 4: triple-quoted, multi-line
		"# skylint: disable=r\n" + // 5: still inside the string
		"\"\"\"\n" + // 6
		"v = \"# not a comment\"  # skylint: disable=r\n" + // 7: real comment after string
		"u = 1  # skylint: disable=r\n" // 8: ordinary inline comment
	parser := NewSuppressionParser([]byte(source))

	want := map[int]bool{1: false, 2: false, 3: false, 5: false, 7: true, 8: true}
	for line, suppressed := range want {
		got := parser.IsSuppressed(Finding{Line: line, Rule: "r"})
		if got != suppressed {
			t.Errorf("line %d: suppressed = %v, want %v", line, got, suppressed)
		}
	}
}

// TestSuppressionParser_BackslashNewlineInString verifies that a backslash
// before a newline continues a single- or double-quoted string, so the closing
// quote on the next line does not open a new string and a real trailing
// comment is still found. An unterminated string with no backslash must not
// leak into the following line.
func TestSuppressionParser_BackslashNewlineInString(t *testing.T) {
	for _, q := range []string{`"`, `'`} {
		source := "x = " + q + "a\\\n" + "b" + q + `; print("warn") # skylint: disable=print` + "\n"
		parser := NewSuppressionParser([]byte(source))
		if !parser.IsSuppressed(Finding{Line: 2, Rule: "print"}) {
			t.Errorf("quote %s: comment after continued string on line 2 not found", q)
		}
		if parser.IsSuppressed(Finding{Line: 1, Rule: "print"}) {
			t.Errorf("quote %s: line 1 must not be suppressed", q)
		}
	}

	// Unterminated string without a backslash ends at the newline.
	parser := NewSuppressionParser([]byte("x = \"abc\ny = 1 # skylint: disable=r\n"))
	if !parser.IsSuppressed(Finding{Line: 2, Rule: "r"}) {
		t.Error("unterminated string leaked into the next line")
	}
}

// TestSuppressionParser_NextLine verifies "skylint: disable-next-line=rule".
func TestSuppressionParser_NextLine(t *testing.T) {
	source := `# skylint: disable-next-line=rule-name
print("hello")
print("world")
`
	parser := NewSuppressionParser([]byte(source))

	finding := Finding{
		FilePath: "test.star",
		Line:     2,
		Rule:     "rule-name",
	}

	if !parser.IsSuppressed(finding) {
		t.Error("Finding on line 2 should be suppressed")
	}

	finding2 := Finding{
		FilePath: "test.star",
		Line:     3,
		Rule:     "rule-name",
	}

	if parser.IsSuppressed(finding2) {
		t.Error("Finding on line 3 should NOT be suppressed")
	}
}

// TestSuppressionParser_Inline verifies inline suppression with code before comment.
func TestSuppressionParser_Inline(t *testing.T) {
	source := `code()  # skylint: disable=rule-name
another_code()
`
	parser := NewSuppressionParser([]byte(source))

	finding := Finding{
		FilePath: "test.star",
		Line:     1,
		Rule:     "rule-name",
	}

	if !parser.IsSuppressed(finding) {
		t.Error("Finding on line 1 should be suppressed (inline)")
	}

	// Verify it's actually classified as inline
	suppressions := parser.suppressions[1]
	if len(suppressions) == 0 {
		t.Fatal("No suppressions found for line 1")
	}
	if suppressions[0].Type != SuppressionInline {
		t.Errorf("Expected SuppressionInline, got %v", suppressions[0].Type)
	}
}

// TestSuppressionParser_MultipleRules verifies "disable=rule1,rule2,rule3".
func TestSuppressionParser_MultipleRules(t *testing.T) {
	source := `# skylint: disable=rule1,rule2,rule3
code()
`
	parser := NewSuppressionParser([]byte(source))

	for _, ruleName := range []string{"rule1", "rule2", "rule3"} {
		finding := Finding{
			FilePath: "test.star",
			Line:     1,
			Rule:     ruleName,
		}

		if !parser.IsSuppressed(finding) {
			t.Errorf("Finding for rule %s should be suppressed", ruleName)
		}
	}

	// Rule not in the list should not be suppressed
	finding := Finding{
		FilePath: "test.star",
		Line:     1,
		Rule:     "other-rule",
	}

	if parser.IsSuppressed(finding) {
		t.Error("Finding for other-rule should NOT be suppressed")
	}
}

// TestSuppressionParser_DisableAll verifies "disable=all" and "disable=".
func TestSuppressionParser_DisableAll(t *testing.T) {
	tests := []struct {
		name   string
		source string
	}{
		{"disable=all", `# skylint: disable=all
code()
`},
		{"disable=", `# skylint: disable=
code()
`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parser := NewSuppressionParser([]byte(tt.source))

			for _, ruleName := range []string{"rule1", "rule2", "any-rule"} {
				finding := Finding{
					FilePath: "test.star",
					Line:     1,
					Rule:     ruleName,
				}

				if !parser.IsSuppressed(finding) {
					t.Errorf("Finding for rule %s should be suppressed (all)", ruleName)
				}
			}
		})
	}
}

// TestSuppressionParser_CaseSensitive verifies case sensitivity of rule names.
func TestSuppressionParser_CaseSensitive(t *testing.T) {
	source := `# skylint: disable=RuleName
code()
`
	parser := NewSuppressionParser([]byte(source))

	finding := Finding{
		FilePath: "test.star",
		Line:     1,
		Rule:     "RuleName",
	}

	if !parser.IsSuppressed(finding) {
		t.Error("Exact case match should suppress")
	}

	finding2 := Finding{
		FilePath: "test.star",
		Line:     1,
		Rule:     "rulename",
	}

	if parser.IsSuppressed(finding2) {
		t.Error("Different case should NOT suppress")
	}
}

// TestSuppressionParser_Malformed verifies that malformed comments don't crash.
func TestSuppressionParser_Malformed(t *testing.T) {
	tests := []struct {
		name   string
		source string
	}{
		{"no equals", "# skylint: disable\ncode()\n"},
		{"trailing comma", "# skylint: disable=rule1,\ncode()\n"},
		{"spaces in rules", "# skylint: disable=rule 1, rule 2\ncode()\n"},
		{"special chars", "# skylint: disable=rule!@#$%\ncode()\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Should not panic
			parser := NewSuppressionParser([]byte(tt.source))
			_ = parser

			finding := Finding{
				FilePath: "test.star",
				Line:     1,
				Rule:     "rule1",
			}

			// Just verify it doesn't crash
			_ = parser.IsSuppressed(finding)
		})
	}
}

// TestSuppressionParser_ExtraWhitespace verifies handling of extra whitespace.
func TestSuppressionParser_ExtraWhitespace(t *testing.T) {
	tests := []struct {
		name   string
		source string
	}{
		{"spaces around equals", "# skylint: disable = rule-name\ncode()\n"},
		{"tabs", "# skylint:\tdisable=rule-name\ncode()\n"},
		{"multiple spaces", "#  skylint:  disable=rule-name\ncode()\n"},
		{"trailing spaces", "# skylint: disable=rule-name   \ncode()\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parser := NewSuppressionParser([]byte(tt.source))

			finding := Finding{
				FilePath: "test.star",
				Line:     1,
				Rule:     "rule-name",
			}

			// Some of these might not suppress due to strict parsing,
			// but they should not crash
			_ = parser.IsSuppressed(finding)
		})
	}
}

// TestSuppressionParser_NoSpace verifies "skylint:disable=" without space.
func TestSuppressionParser_NoSpace(t *testing.T) {
	source := `# skylint:disable=rule-name
code()
`
	parser := NewSuppressionParser([]byte(source))

	finding := Finding{
		FilePath: "test.star",
		Line:     1,
		Rule:     "rule-name",
	}

	if !parser.IsSuppressed(finding) {
		t.Error("skylint:disable= (no space) should work")
	}
}

// TestSuppressionParser_EndOfFile verifies comment at end of file.
func TestSuppressionParser_EndOfFile(t *testing.T) {
	source := `code()
# skylint: disable=rule-name`

	parser := NewSuppressionParser([]byte(source))

	finding := Finding{
		FilePath: "test.star",
		Line:     2,
		Rule:     "rule-name",
	}

	if !parser.IsSuppressed(finding) {
		t.Error("Comment at end of file should work")
	}
}

// TestSuppressionParser_NestedSuppressions verifies multiple suppressions on same line.
func TestSuppressionParser_NestedSuppressions(t *testing.T) {
	// This tests the case where we might have multiple suppression directives
	// (though this is unusual)
	source := `# skylint: disable=rule1 skylint: disable-next-line=rule2
code()
`
	parser := NewSuppressionParser([]byte(source))

	finding1 := Finding{
		FilePath: "test.star",
		Line:     1,
		Rule:     "rule1",
	}

	if !parser.IsSuppressed(finding1) {
		t.Error("First suppression should work")
	}

	finding2 := Finding{
		FilePath: "test.star",
		Line:     2,
		Rule:     "rule2",
	}

	if !parser.IsSuppressed(finding2) {
		t.Error("Second suppression (next-line) should work")
	}
}

// TestSuppressionParser_EmptySource verifies handling of empty source.
func TestSuppressionParser_EmptySource(t *testing.T) {
	parser := NewSuppressionParser([]byte(""))

	finding := Finding{
		FilePath: "test.star",
		Line:     1,
		Rule:     "rule-name",
	}

	if parser.IsSuppressed(finding) {
		t.Error("Empty source should not suppress anything")
	}
}

// TestSuppressionParser_NoComments verifies source with no comments.
func TestSuppressionParser_NoComments(t *testing.T) {
	source := `def foo():
    pass
`
	parser := NewSuppressionParser([]byte(source))

	finding := Finding{
		FilePath: "test.star",
		Line:     1,
		Rule:     "rule-name",
	}

	if parser.IsSuppressed(finding) {
		t.Error("No comments should not suppress anything")
	}
}

// TestSuppressionParser_RegularComment verifies that regular comments are ignored.
func TestSuppressionParser_RegularComment(t *testing.T) {
	source := `# This is a regular comment
code()
`
	parser := NewSuppressionParser([]byte(source))

	finding := Finding{
		FilePath: "test.star",
		Line:     1,
		Rule:     "rule-name",
	}

	if parser.IsSuppressed(finding) {
		t.Error("Regular comment should not suppress")
	}
}

// TestFilterSuppressed verifies FilterSuppressed function.
func TestFilterSuppressed(t *testing.T) {
	source := `# skylint: disable=rule1
code()  # skylint: disable=rule2
code()
`
	parser := NewSuppressionParser([]byte(source))

	findings := []Finding{
		{Line: 1, Rule: "rule1"},
		{Line: 2, Rule: "rule2"},
		{Line: 3, Rule: "rule3"},
		{Line: 1, Rule: "other-rule"},
	}

	filtered := FilterSuppressed(findings, parser)

	// Should have 2 findings: line 3 rule3, and line 1 other-rule
	if len(filtered) != 2 {
		t.Errorf("Expected 2 findings after filtering, got %d", len(filtered))
	}

	// Verify the remaining findings
	for _, f := range filtered {
		if f.Line == 1 && f.Rule == "rule1" {
			t.Error("rule1 on line 1 should be filtered out")
		}
		if f.Line == 2 && f.Rule == "rule2" {
			t.Error("rule2 on line 2 should be filtered out")
		}
	}
}

// TestFilterSuppressed_EmptyList verifies FilterSuppressed with empty input.
func TestFilterSuppressed_EmptyList(t *testing.T) {
	parser := NewSuppressionParser([]byte(""))
	findings := []Finding{}

	filtered := FilterSuppressed(findings, parser)

	if len(filtered) != 0 {
		t.Errorf("Expected 0 findings, got %d", len(filtered))
	}
}

// TestFilterSuppressed_NoneMatching verifies FilterSuppressed with no matches.
func TestFilterSuppressed_NoneMatching(t *testing.T) {
	source := `# skylint: disable=rule1
code()
`
	parser := NewSuppressionParser([]byte(source))

	findings := []Finding{
		{Line: 2, Rule: "rule2"},
		{Line: 3, Rule: "rule3"},
	}

	filtered := FilterSuppressed(findings, parser)

	if len(filtered) != len(findings) {
		t.Errorf("Expected %d findings (none suppressed), got %d", len(findings), len(filtered))
	}
}

// TestSuppressionParser_InlineVsLine verifies correct distinction between inline and line suppressions.
func TestSuppressionParser_InlineVsLine(t *testing.T) {
	tests := []struct {
		name         string
		source       string
		expectedType SuppressionType
		line         int
	}{
		{
			name:         "standalone comment",
			source:       "# skylint: disable=rule\n",
			expectedType: SuppressionLine,
			line:         1,
		},
		{
			name:         "inline after code",
			source:       "code()  # skylint: disable=rule\n",
			expectedType: SuppressionInline,
			line:         1,
		},
		{
			name:         "inline with tab",
			source:       "code()\t# skylint: disable=rule\n",
			expectedType: SuppressionInline,
			line:         1,
		},
		{
			name:         "indented standalone",
			source:       "    # skylint: disable=rule\n",
			expectedType: SuppressionLine,
			line:         1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parser := NewSuppressionParser([]byte(tt.source))

			suppressions := parser.suppressions[tt.line]
			if len(suppressions) == 0 {
				t.Fatalf("No suppressions found for line %d", tt.line)
			}

			if suppressions[0].Type != tt.expectedType {
				t.Errorf("Expected type %v, got %v", tt.expectedType, suppressions[0].Type)
			}
		})
	}
}

func TestSuppressionParser_LeadingCommaAndMalformedList(t *testing.T) {
	for _, directive := range []string{"disable=", "disable-next-line="} {
		line := 1
		src := "# skylint: " + directive + ",rule-a\ncode()\n"
		if directive == "disable-next-line=" {
			line = 2
		}
		p := NewSuppressionParser([]byte(src))
		if !p.IsSuppressed(Finding{Line: line, Rule: "rule-a"}) {
			t.Errorf("%s,rule-a: rule-a should be suppressed", directive)
		}
		if p.IsSuppressed(Finding{Line: line, Rule: "rule-b"}) {
			t.Errorf("%s,rule-a: rule-b must not be suppressed", directive)
		}

		src = "# skylint: " + directive + ",,\ncode()\n"
		p = NewSuppressionParser([]byte(src))
		if p.IsSuppressed(Finding{Line: line, Rule: "rule-b"}) {
			t.Errorf("%s,,: malformed list must not suppress everything", directive)
		}
	}
}

func TestSuppressionParser_DisableAllTrailingComma(t *testing.T) {
	tests := []struct {
		src  string
		line int
	}{
		{"# skylint: disable=all,\ncode()\n", 1},
		{"# skylint: disable-next-line=all,\ncode()\n", 2},
	}
	for _, tt := range tests {
		parser := NewSuppressionParser([]byte(tt.src))
		if !parser.IsSuppressed(Finding{FilePath: "t.star", Line: tt.line, Rule: "any-rule"}) {
			t.Errorf("%q should suppress every rule", tt.src)
		}
	}
}

func TestSuppressionParser_OwnLineDisableAppliesToNextStatement(t *testing.T) {
	tests := []struct {
		name   string
		source string
		line   int
		want   bool
		rule   string
	}{
		{"next statement", "# skylint: disable=print\nprint(1)\nprint(2)\n", 2, true, ""},
		{"not the statement after", "# skylint: disable=print\nprint(1)\nprint(2)\n", 3, false, ""},
		{"other rule", "# skylint: disable=print\nprint(1)\n", 2, false, "unused"},
		{"comment line on the comment itself", "# skylint: disable=print\nprint(1)\n", 1, true, ""},
		{"multi-line first line", "# skylint: disable=print\nprint(\n    1,\n)\nprint(2)\n", 2, true, ""},
		{"multi-line inner line", "# skylint: disable=print\nprint(\n    1,\n)\nprint(2)\n", 3, true, ""},
		{"multi-line closing line", "# skylint: disable=print\nprint(\n    1,\n)\nprint(2)\n", 4, true, ""},
		{"after multi-line", "# skylint: disable=print\nprint(\n    1,\n)\nprint(2)\n", 5, false, ""},
		{"triple-quoted string spans lines", "# skylint: disable=print\nprint(\"\"\"a\nb\"\"\")\nprint(2)\n", 3, true, ""},
		{"after triple-quoted string", "# skylint: disable=print\nprint(\"\"\"a\nb\"\"\")\nprint(2)\n", 4, false, ""},
		{"backslash continuation", "# skylint: disable=print\nprint(1 + \\\n  2)\nprint(3)\n", 3, true, ""},
		{"blank line detaches", "# skylint: disable=print\n\nprint(1)\n", 3, false, ""},
		{"stacked comments", "# skylint: disable=print\n# explanation\nprint(1)\n", 3, true, ""},
		{"indented block", "def f():\n    # skylint: disable=print\n    print(1)\n    print(2)\n", 3, true, ""},
		{"indented block second", "def f():\n    # skylint: disable=print\n    print(1)\n    print(2)\n", 4, false, ""},
		{"disable all", "# skylint: disable=all\nprint(1)\n", 2, true, ""},
		{"trailing comment stays on its line", "x = 1  # skylint: disable=print\nprint(1)\n", 2, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewSuppressionParser([]byte(tt.source))
			rule := tt.rule
			if rule == "" {
				rule = "print"
			}
			got := p.IsSuppressed(Finding{Line: tt.line, Rule: rule})
			if got != tt.want {
				t.Errorf("IsSuppressed(line %d) = %v, want %v", tt.line, got, tt.want)
			}
		})
	}
}

func TestSuppressionParser_OwnLineCoversCompoundStatements(t *testing.T) {
	const def = "# skylint: disable=print\ndef f():\n    print(1)\n    if x:\n        print(2)\n\nprint(3)\n"
	const ifelse = "# skylint: disable=print\nif a:\n    print(1)\nelif b:\n    print(2)\nelse:\n    print(3)\nprint(4)\n"
	const loop = "# skylint: disable=print\nfor i in x:\n    print(i)\nprint(4)\n"
	const nested = "def f():\n    # skylint: disable=print\n    def g():\n        print(1)\n    print(2)\n"
	const element = "x = [\n    # skylint: disable=print\n    print(\"a\"),\n    print(\"b\"),\n]\n"
	const elementMulti = "x = [\n    # skylint: disable=print\n    print(\n        \"a\",\n    ),\n    print(\"b\"),\n]\n"
	const call = "foo(\n    # skylint: disable=print\n    a = print(1),\n    b = print(2),\n)\n"
	tests := []struct {
		name   string
		source string
		want   []int // lines that must be suppressed; every other line must not be
	}{
		{"def covers the body", def, []int{1, 2, 3, 4, 5}},
		{"if/elif/else", ifelse, []int{1, 2, 3, 4, 5, 6, 7}},
		{"for", loop, []int{1, 2, 3}},
		{"nested def only covers itself", nested, []int{2, 3, 4}},
		{"list element only", element, []int{2, 3}},
		{"multi-line list element", elementMulti, []int{2, 3, 4, 5}},
		{"keyword argument", call, []int{2, 3}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewSuppressionParser([]byte(tt.source))
			want := map[int]bool{}
			for _, l := range tt.want {
				want[l] = true
			}
			n := strings.Count(tt.source, "\n")
			for line := 1; line <= n; line++ {
				if got := p.IsSuppressed(Finding{Line: line, Rule: "print"}); got != want[line] {
					t.Errorf("line %d suppressed = %v, want %v", line, got, want[line])
				}
			}
		})
	}
}

func TestCommentStartsCRLFContinuedString(t *testing.T) {
	starts := commentStarts([]byte("x = \"text\\\r\n# skylint: disable=rule\r\nend\"\r\n"))
	if starts[1] != -1 {
		t.Errorf("comment inside continued string at %d", starts[1])
	}
}

// A triple-quoted string must be consumed as a whole. Losing track of it would
// read a later comment as string content and ignore its directive.
func TestSuppressionAfterTripleQuotedString(t *testing.T) {
	for _, src := range []string{
		`x = """d"""# skylint: disable=r`,
		"x = \"\"\"\n\"\"\"# skylint: disable=r",
		`x = """\""""# skylint: disable=r`,
		`x = """""" # skylint: disable=r`,
		`""""a""" # skylint: disable=r`,
	} {
		line := strings.Count(src, "\n") + 1
		p := NewSuppressionParser([]byte(src + "\n"))
		if !p.IsSuppressed(Finding{Line: line, Rule: "r"}) {
			t.Errorf("%q: not suppressed", src)
		}
	}
}

func TestRuleListPrefix(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "single rule", in: "rule-a", want: "rule-a"},
		{name: "stops before trailing prose", in: "rule-a because reasons", want: "rule-a"},
		{name: "compact comma list", in: "a,b,c", want: "a,b,c"},
		{name: "spaces around commas", in: "a, b ,c trailing prose", want: "a, b ,c"},
		{name: "tabs and formfeed around commas", in: "a\t,\tb\f,\rc end", want: "a\t,\tb\f,\rc"},
		{name: "trailing spaces after last rule not included", in: "a, b   ", want: "a, b"},
		{name: "trailing comma with spaces", in: "a,   ", want: "a,   "},
		{name: "comma joins following word", in: "a,   reason", want: "a,   reason"},
		{name: "space without comma stops before later comma", in: "a b, c", want: "a"},
		{name: "leading comma", in: ",rule-a trailing", want: ",rule-a"},
		{name: "only commas", in: ",,", want: ",,"},
		{name: "consecutive commas with spaces", in: "a,  , b", want: "a,  , b"},
		{name: "leading spaces before comma", in: "   ,a", want: "   ,a"},
		{name: "leading spaces without comma", in: "   abc", want: ""},
		{name: "punctuation in rule names", in: "foo/bar:baz,qux_1.2 trailing", want: "foo/bar:baz,qux_1.2"},
		{name: "unicode rule names", in: "regra-α, regra-β motivo", want: "regra-α, regra-β"},
		{name: "non-re2 spaces stay inside token", in: "a\u00a0b, c\vd end", want: "a\u00a0b, c\vd"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ruleListPrefix(tc.in); got != tc.want {
				t.Errorf("ruleListPrefix(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestParseDirectiveRules(t *testing.T) {
	tests := []struct {
		name   string
		raw    string
		want   []string
		wantOK bool
	}{
		{name: "empty", raw: "", want: []string{}, wantOK: true},
		{name: "whitespace only", raw: "  \t\r ", want: []string{}, wantOK: true},
		{name: "all", raw: "all", want: []string{}, wantOK: true},
		{name: "all in list with prose", raw: "rule-a, all because", want: []string{}, wantOK: true},
		{name: "uppercase ALL is case sensitive", raw: "ALL", want: []string{"ALL"}, wantOK: true},
		{name: "all prefix not all", raw: "allx, rule-b", want: []string{"allx", "rule-b"}, wantOK: true},
		{name: "single comma malformed", raw: ",", want: nil, wantOK: false},
		{name: "double comma malformed", raw: ",,", want: nil, wantOK: false},
		{name: "commas and spaces malformed", raw: " , , ", want: nil, wantOK: false},
		{name: "leading comma with valid rule", raw: ",rule-a", want: []string{"rule-a"}, wantOK: true},
		{name: "trailing comma with valid rule", raw: "rule-a,", want: []string{"rule-a"}, wantOK: true},
		{name: "empty middle element skipped", raw: "a , , b trailing", want: []string{"a", "b"}, wantOK: true},
		{name: "adjacent text stops rule list", raw: "rule-a rule-b, rule-c", want: []string{"rule-a"}, wantOK: true},
		{name: "tabs and crlf trimmed", raw: " rule-a,\trule-b\r\n", want: []string{"rule-a", "rule-b"}, wantOK: true},
		{name: "unicode rules with explanation", raw: "regra-α, regra-β motivo", want: []string{"regra-α", "regra-β"}, wantOK: true},
		{name: "case preserved", raw: "RuleOne, ruleTwo", want: []string{"RuleOne", "ruleTwo"}, wantOK: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseDirectiveRules(tc.raw)
			if ok != tc.wantOK {
				t.Fatalf("parseDirectiveRules(%q) ok = %v, want %v (rules=%v)", tc.raw, ok, tc.wantOK, got)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("parseDirectiveRules(%q) = %#v, want %#v", tc.raw, got, tc.want)
			}
			if tc.wantOK && got == nil {
				t.Errorf("parseDirectiveRules(%q) returned nil slice with ok=true", tc.raw)
			}
		})
	}
}
