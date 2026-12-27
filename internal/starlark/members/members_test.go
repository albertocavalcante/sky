package members

import (
	"slices"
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
	fields := At([]byte(src), receiver, env).Fields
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
	if got := At([]byte(src), receiver, env).Fields; len(got) != 0 {
		t.Errorf("undeclared constructor produced %v", got)
	}
}

// Detect a literal without relying on the host having a struct constructor.
func TestLiteralMethods(t *testing.T) {
	methods := builtins.LiteralMethods{String: []string{"upper"}, List: []string{"append"}, Dict: []string{"keys"}}
	for _, tc := range []struct {
		value string
		want  []string
	}{
		{"'[]'", methods.String}, {"[{}]", methods.List}, {"{'a': []}", methods.Dict},
		{"b'abc'", nil}, {"1", nil}, {"True", nil}, {"make()", nil}, {"[1,,2]", nil},
	} {
		src := "x = " + tc.value + "\nx.member"
		start := strings.LastIndex(src, "x.member")
		receiver := syntax.Span{Start: start, End: start + 1}
		got := At([]byte(src), receiver, builtins.Environment{LiteralMethods: methods})
		if len(got.Fields) != 0 || !slices.Equal(got.Methods, tc.want) {
			t.Errorf("%s members = %+v, want methods %v", tc.value, got, tc.want)
		}
	}
}
