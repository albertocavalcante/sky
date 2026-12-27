package structfields

import (
	"strings"
	"testing"

	"github.com/albertocavalcante/starlark-cst-go/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
)

func TestFieldOrigins(t *testing.T) {
	const src = "other = record(taste = 0)\n" +
		"tea = record(\n    # first\n    strength = \"🍵\", taste = f(taste = 1),\n)\n" +
		"x = tea.taste\n"
	env := builtins.Environment{Names: []string{"record"}, StructConstructor: "record"}
	at := strings.Index(src, "tea.taste")
	receiver := syntax.Span{Start: at, End: at + 3}
	fields := At([]byte(src), receiver, env)
	if len(fields) != 2 {
		t.Fatalf("fields: %+v", fields)
	}
	for i, tc := range []struct {
		name  string
		start int
	}{
		{"strength", strings.Index(src, "strength =")},
		{"taste", strings.Index(src, "taste = f")},
	} {
		field := fields[i]
		want := syntax.Span{Start: tc.start, End: tc.start + len(tc.name)}
		if field.Name != tc.name || field.Span != want {
			t.Errorf("field %d = %+v, want %s at %v", i, field, tc.name, want)
		}
	}
	env.Names = nil
	if got := At([]byte(src), receiver, env); len(got) != 0 {
		t.Errorf("undeclared constructor produced %v", got)
	}
}
