package linter

import "testing"

func TestSuppressionParser_SpaceAfterComma(t *testing.T) {
	src := "# skylint: disable=a, b\nx = 1\n# skylint: disable-next-line=c ,d some reason\ny = 2\n"
	p := NewSuppressionParser([]byte(src))
	for _, rule := range []string{"a", "b"} {
		if !p.IsSuppressed(Finding{Line: 1, Rule: rule}) {
			t.Errorf("rule %q should be suppressed on line 1", rule)
		}
	}
	for _, rule := range []string{"c", "d"} {
		if !p.IsSuppressed(Finding{Line: 4, Rule: rule}) {
			t.Errorf("rule %q should be suppressed on line 4", rule)
		}
	}
	if p.IsSuppressed(Finding{Line: 4, Rule: "some"}) {
		t.Error("trailing prose must not become a rule")
	}
}

func TestSuppressionParser_AllInList(t *testing.T) {
	src := "x = 1  # skylint: disable=load,all\n# skylint: disable-next-line=all, load\ny = 2\nz = 3  # skylint: disable=load,allx\n"
	p := NewSuppressionParser([]byte(src))
	for _, line := range []int{1, 3} {
		if !p.IsSuppressed(Finding{Line: line, Rule: "print"}) {
			t.Errorf("line %d: \"all\" in a list should suppress every rule", line)
		}
	}
	if p.IsSuppressed(Finding{Line: 4, Rule: "print"}) {
		t.Error("line 4: only the listed rules should be suppressed")
	}
}
