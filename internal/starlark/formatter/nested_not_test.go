package formatter_test

import (
	"fmt"
	"strings"
	"testing"

	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// starlarkTree renders the expressions of x = <expr> as starlark-go groups
// them, without the parentheses of the source. It is the oracle here because
// buildtools itself groups "not" wrongly (issue #413).
func starlarkTree(src []byte) (string, error) {
	f, err := (&syntax.FileOptions{}).Parse("x.star", src, 0)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	var closers []string
	syntax.Walk(f, func(n syntax.Node) bool {
		closer := ")"
		switch n := n.(type) {
		case nil:
			last := len(closers) - 1
			out.WriteString(closers[last])
			closers = closers[:last]
			return true
		case *syntax.ParenExpr:
			closer = ""
		case *syntax.UnaryExpr:
			fmt.Fprintf(&out, "(unary %s", n.Op)
		case *syntax.BinaryExpr:
			fmt.Fprintf(&out, "(binary %s", n.Op)
		case *syntax.Ident:
			fmt.Fprintf(&out, "(%s", n.Name)
		case *syntax.Literal:
			fmt.Fprintf(&out, "(%s", n.Raw)
		default:
			fmt.Fprintf(&out, "(%T", n)
		}
		closers = append(closers, closer)
		return true
	})
	return out.String(), nil
}

// Every expression that Starlark accepts must keep its tree. The combinations
// put chains of unary operators in front of, and after, every binary operator.
func TestFormatPreservesOperatorGrouping(t *testing.T) {
	unary := []string{"not ", "-", "+", "~"}
	prefixes := append([]string{"", "not not not ", "not not -"}, unary...)
	for _, outer := range unary {
		for _, inner := range unary {
			prefixes = append(prefixes, outer+inner)
		}
	}
	binary := []string{
		"or", "and", "in", "not in", "==", "!=", "<", ">", "<=", ">=",
		"|", "^", "&", "<<", ">>", "+", "-", "*", "/", "//", "%",
	}
	var exprs []string
	for _, prefix := range prefixes {
		exprs = append(exprs, prefix+"a", prefix+"a.b", prefix+"a[0](c)")
		for _, op := range binary {
			exprs = append(exprs,
				prefix+"a "+op+" b",
				prefix+"a.b "+op+" -b",
				prefix+"(not a) "+op+" b",
				prefix+"(a "+op+" b)",
				prefix+"a * b "+op+" c",
				prefix+"a "+op+" b in c",
				"a "+op+" "+prefix+"b in c",
				prefix+"a "+op+" b if "+prefix+"c "+op+" d else "+prefix+"e "+op+" f",
				"lambda: "+prefix+"a "+op+" b",
				"[v for v in a if "+prefix+"v "+op+" b]",
				"f(k = "+prefix+"a "+op+" b)",
			)
		}
	}
	for _, engine := range engineList() {
		t.Run(engine.Name(), func(t *testing.T) {
			checked, failed := 0, 0
			for _, expr := range exprs {
				src := []byte("x = " + expr + "\n")
				want, err := starlarkTree(src)
				if err != nil {
					continue // not Starlark, such as "a + not b"
				}
				checked++
				out, err := checkIdempotent(t, engine, src, filekind.KindBzl)
				if err == nil {
					var got string
					if got, err = starlarkTree(out); err == nil && got != want {
						err = fmt.Errorf("grouping changed from %s to %s", want, got)
					}
				}
				if err != nil {
					if failed++; failed <= 20 {
						t.Errorf("%q -> %q: %v", src, out, err)
					}
				}
			}
			t.Logf("%d of %d expressions are Starlark; %d failed", checked, len(exprs), failed)
			if checked < 3000 {
				t.Errorf("only %d expressions checked", checked)
			}
		})
	}
}

func TestFormatNestedNotOutput(t *testing.T) {
	tests := []struct{ name, src, want string }{
		{"remainder", "x = not not 2 % 2\n", "x = not not 2 % 2\n"},
		{"sum", "x = not not 1+1\n", "x = not not 1 + 1\n"},
		{"membership", "x = not not 1 in [1]\n", "x = not not 1 in [1]\n"},
		{"three", "x = not not not a in b\n", "x = not not not a in b\n"},
		{"inside a sum", "x = not not a + 1 in b\n", "x = not not a + 1 in b\n"},
		{"explicit group", "x = not (not a) in b\n", "x = not (not a) in b\n"},
		// Without an operator the buildifier layout is correct and stays.
		{"no operator", "x = not not a\n", "x = not (not a)\n"},
		{"and", "x = not not a and b\n", "x = not (not a) and b\n"},
		{
			"line break",
			"x = (\n    not not a in\n    b\n)\n",
			"x = (\n    not not a in\n    b\n)\n",
		},
		{
			"comment before the inner not",
			"x = f(\n    k = not\n    # why\n    not a + b,\n)\n",
			"x = f(\n    k = not not\n    # why\n    a + b,\n)\n",
		},
		{
			"comments",
			"x = (\n    # one\n    not  # two\n    # three\n    not  # four\n    # five\n    a in b  # six\n)\n",
			// Upstream moves the comments that follow "not" to the top.
			"x = (\n    # one\n    # two\n    # four\n    not not\n    # three\n    # five\n    a in b  # six\n)\n",
		},
	}
	for _, tt := range tests {
		for _, k := range propertyKinds {
			t.Run(tt.name+"/"+string(k.kind), func(t *testing.T) {
				out, err := checkIdempotent(t, formatter.Buildtools, []byte(tt.src), k.kind)
				if err != nil {
					t.Fatal(err)
				}
				if string(out) != tt.want {
					t.Errorf("got:\n%s\nwant:\n%s", out, tt.want)
				}
			})
		}
	}
}

// Puts nothing, a comment line or a trailing comment in every gap.
func TestFormatNestedNotKeepsComments(t *testing.T) {
	tokens := []string{"not", "not", "not", "a", "+", "b", ""}
	combinations := 1
	for range tokens {
		combinations *= 3
	}
	for c := range combinations {
		var src strings.Builder
		var comments []string
		src.WriteString("x = (")
		for i, token := range tokens {
			comment := fmt.Sprintf("# c%d", i)
			switch c % 3 {
			case 0:
				src.WriteString(" ")
			case 1:
				src.WriteString("\n    " + comment + "\n    ")
				comments = append(comments, comment)
			case 2:
				src.WriteString("  " + comment + "\n    ")
				comments = append(comments, comment)
			}
			src.WriteString(token)
			c /= 3
		}
		src.WriteString(")\n")
		out, err := checkIdempotent(t, formatter.Buildtools, []byte(src.String()), filekind.KindBzl)
		if err != nil {
			t.Fatalf("%q: %v", src.String(), err)
		}
		for _, comment := range comments {
			if n := strings.Count(string(out), comment); n != 1 {
				t.Fatalf("%q -> %q: %s occurs %d times", src.String(), out, comment, n)
			}
		}
	}
}

// The check of "not" uses the parser of go.starlark.net, which rejects some
// files that buildifier reads.
func TestFormatAcceptsBazelSyntaxWithNot(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"octal escape", "x=\"caf\\303\\251\"\ny=not a\n", "x = \"caf\\303\\251\"\ny = not a\n"},
		{"async parameter", "def f(async = False): return not async\n", "def f(async = False):\n    return not async\n"},
		{"await attribute", "x=not a.await\n", "x = not a.await\n"},
		{"old octal number", "x=not 0644\n", "x = not 0o644\n"},
		{"float with a leading zero", "x=not 00.5\n", "x = not 0.5\n"},
		{"float out of range", "x=not 1e400\n", "x = not 1e400\n"},
		{"load", "load(\":a.bzl\",\"b\",c=\"d\")\nx=not b\n", "load(\":a.bzl\", \"b\", c = \"d\")\n\nx = not b\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := checkIdempotent(t, formatter.Buildtools, []byte(tc.src), filekind.KindBzl)
			if err != nil || string(out) != tc.want {
				t.Fatalf("got\n%s(%v)\nwant\n%s", out, err, tc.want)
			}
		})
	}
}
