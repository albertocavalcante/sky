package formatter

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func TestStableOutput(t *testing.T) {
	for _, tc := range []struct {
		changes int
		want    string
	}{{0, "x"}, {3, "xaaa"}, {4, ""}} {
		passes := 0
		out, err := stableOutput([]byte("x"), "test", func(out []byte) ([]byte, error) {
			if passes++; passes > tc.changes {
				return out, nil
			}
			return append(out[:len(out):len(out)], 'a'), nil
		})
		if string(out) != tc.want || (tc.want == "") != errors.Is(err, ErrInvalidFormattedOutput) {
			t.Errorf("%d changes: got %q, %v, want %q", tc.changes, out, err, tc.want)
		}
	}
	broken := errors.New("syntax error")
	if out, err := stableOutput([]byte("x"), "test", func([]byte) ([]byte, error) { return nil, broken }); out != nil || !errors.Is(err, broken) {
		t.Errorf("got %q, %v", out, err)
	}
}

func TestCheckedOutput(t *testing.T) {
	const src = "x=not not a  # one\n"
	for _, tc := range []struct{ name, out, want string }{
		{"correct", "x = not not a  # one\n", ""},
		{"lost comment", "x = not not a\n", "comments"},
		{"changed operand", "x = not not a + b  # one\n", "operand of not"},
		{"unstable", "again", "does not settle"},
	} {
		n := 0
		out, err := checkedOutput([]byte(src), []byte(tc.out), "test", filekind.KindBzl, func(out []byte) ([]byte, error) {
			if tc.name == "unstable" {
				n++
				return fmt.Appendf(nil, "%d", n), nil
			}
			return out, nil
		})
		if tc.want == "" {
			if err != nil || string(out) != tc.out {
				t.Errorf("%s: got %q, %v", tc.name, out, err)
			}
		} else if out != nil || !errors.Is(err, ErrInvalidFormattedOutput) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %q, %v", tc.name, out, err)
		}
	}
}

// Only the line endings differ, so there is nothing to check.
func TestCheckedOutputOfSameLines(t *testing.T) {
	out, err := checkedOutput([]byte("x = 1\r\n"), []byte("x = 1\n"), "test", filekind.KindBzl, func([]byte) ([]byte, error) {
		t.Error("formatted again")
		return nil, nil
	})
	if err != nil || string(out) != "x = 1\n" {
		t.Errorf("got %q, %v", out, err)
	}
}

func TestVerifyComments(t *testing.T) {
	const src = "x = 1  # one\ny = 2  # two \n# one\n"
	for _, tc := range []struct {
		name, out string
		want      bool
	}{
		{"moved", "# two\n# one\nx = 1\ny = 2  # one\n", true},
		{"lost", "x = 1  # one\ny = 2  # two\n", false},
		{"joined", "x = 1  # one\ny = 2  # two  # one\n", false},
		{"changed", "x = 1  # one\ny = 2  # Two\n# one\n", false},
		{"in a string", "x = 1  # one\ny = \"# two\"\n# one\n", false},
	} {
		if err := verifyComments([]byte(src), []byte(tc.out), "test"); (err == nil) != tc.want || err != nil && !errors.Is(err, ErrInvalidFormattedOutput) {
			t.Errorf("%s: got %v", tc.name, err)
		}
	}
}

func TestSameLines(t *testing.T) {
	for _, tc := range []struct {
		src, out string
		want     bool
	}{
		{"a\nb\n", "a\nb\n", true},
		{"a\r\nb\r\n", "a\nb\n", true},
		{"a\r\nb\r\n", "a\nc\n", false},
		{"a\rb\n", "a\nb\n", false},
		{"a\n", "a\n\n", false},
	} {
		if got := sameLines([]byte(tc.src), []byte(tc.out)); got != tc.want {
			t.Errorf("sameLines(%q, %q) = %v", tc.src, tc.out, got)
		}
	}
}

// The CST engine can turn a file into one that the default way can format. Then
// the next run would change it again, so the default way must continue.
func TestFormatConservatively(t *testing.T) {
	const src = "x = (a if b  # c\n    else d)\n\n\n\ny=1\n"
	for _, tc := range []struct {
		name, first string
		ok          bool
	}{
		{"formatted", "x = (a if b  # c\n    else d)\n\ny = 1\n", true},
		{"comment moved", "x = (a if b else d)  # c\n\ny = 1\n", false},
		{"code changed", "x = (a if b  # c\n    else d)\n\ny = 2\n", false},
	} {
		out, err := formatConservatively([]byte(src), "test", filekind.KindBzl, func([]byte) ([]byte, error) {
			return []byte(tc.first), nil
		})
		if tc.ok && (err != nil || string(out) != tc.first) || !tc.ok && !errors.Is(err, ErrInvalidFormattedOutput) {
			t.Errorf("%s: got %q, %v", tc.name, out, err)
		}
	}
}
