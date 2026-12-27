package members

import (
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/starlark-cst-go/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/hirhost"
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

func TestDictionaryKeys(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []string
	}{
		{"basic", "d = {\"apple\": 1, '🍵': 2, 3: 4, name: 5}\nd[\"|\"]", []string{"apple", "🍵"}},
		{"escapes", `d = {"a\n": 1, '\u0062': 2, r"raw": 3, b"bytes": 4}
d["|"]`, []string{"a\n", "b"}},
		{"local shadow", "d = {'global': 1}\ndef f():\n    d = {'local': 1}\n    d[\"|\"]", []string{"local"}},
		{"parameter", "d = {'global': 1}\ndef f(d):\n    d[\"|\"]", nil},
		{"reassigned", "d = {'a': 1}\nd = {'b': 2}\nd[\"|\"]", nil},
		{"conditional", "if x:\n    d = {'a': 1}\nd[\"|\"]", nil},
		{"later", "d[\"|\"]\nd = {'a': 1}", nil},
		{"dict comprehension", "d = {x: x for x in xs}\nd[\"|\"]", nil},
		{"invalid escape", `d = {"bad\q": 1, "good": 2}
d["|"]`, []string{"good"}},
		{"string expression", "d = {'a' + 'b': 1, 'c': 2}\nd[\"|\"]", []string{"c"}},
		{"list comprehension receiver", "d = {'a': 1}\n[d for d in xs][\"|\"]", nil},
		{"alias", "x = {'a': 1}\nd = x\nd[\"|\"]", nil},
		{"call", "d = make()\nd[\"|\"]", nil},
		{"missing bracket", "d = {'a': 1}\nd[\"|\"", nil},
		{"slice", "d = {'a': 1}\nd[\"|\":]", nil},
		{"call receiver", "d = {'a': 1}\nf(d)[\"|\"]", nil},
		{"comment", "d = {'a': 1}\n# d[\"|\"]", nil},
		{"malformed dictionary", "d = {'a':, 'b': 2}\nd[\"|\"]", nil},
		{"unrelated recovery", "d = {'a': 1}\nd[\"|\"]\nx = [1,,2]", []string{"a"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			start := strings.Index(tc.src, "|")
			src := strings.Replace(tc.src, "|", "", 1)
			// Marker follows the opening quote.
			got := DictionaryKeys([]byte(src), start-1, hirhost.Of(builtins.Environment{}))
			if !slices.Equal(got, tc.want) {
				t.Errorf("DictionaryKeys = %q, want %q", got, tc.want)
			}
		})
	}
}
