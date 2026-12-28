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
	fields := At(Read(src, hirhost.Of(env)), receiver, env).Fields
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
	if got := At(Read(src, hirhost.Of(env)), receiver, env).Fields; len(got) != 0 {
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
		got := At(Read(src, hirhost.Of(builtins.Environment{LiteralMethods: methods})), receiver, builtins.Environment{LiteralMethods: methods})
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
			got := DictionaryKeys(Read(src, hirhost.Of(builtins.Environment{})), start-1)
			if !slices.Equal(got, tc.want) {
				t.Errorf("DictionaryKeys = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestIndexedFields(t *testing.T) {
	env := builtins.Environment{Names: []string{"struct"}, StructConstructor: "struct"}
	tests := []struct{ name, src, want string }{
		{"first", "xs = [struct(a = 1), struct(b = 2)]\nxs[0]._|", "a"},
		{"second unicode", "# 🍵\nxs = [struct(a = 1), struct(taste = 2)]\nxs[1]._|", "taste"},
		{"local", "def f():\n    xs = [struct(a = 1)]\n    xs[0]._|", "a"},
		{"out of range", "xs = [struct(a = 1)]\nxs[1]._|", ""},
		{"negative", "xs = [struct(a = 1)]\nxs[-1]._|", ""},
		{"hex", "xs = [struct(a = 1)]\nxs[0x0]._|", ""},
		{"dynamic", "xs = [struct(a = 1)]\nxs[n]._|", ""},
		{"slice", "xs = [struct(a = 1)]\nxs[0:]._|", ""},
		{"alias", "ys = [struct(a = 1)]\nxs = ys\nxs[0]._|", ""},
		{"rebind", "xs = [struct(a = 1)]\nxs = [struct(b = 2)]\nxs[0]._|", ""},
		{"mutate", "xs = [struct(a = 1)]\nxs.append(struct(b = 2))\nxs[0]._|", ""},
		{"escape", "xs = [struct(a = 1)]\nf(xs)\nxs[0]._|", ""},
		{"parameter", "def f(xs):\n    xs[0]._|", ""},
		{"early closure", "def mutate():\n    xs.append(1)\nxs = [struct(a = 1)]\nmutate()\nxs[0]._|", ""},
		{"captured", "xs = [struct(a = 1)]\ndef f():\n    xs[0]._|", ""},
		{"loop", "xs = [struct(a = 1)]\nfor x in y:\n    xs[0]._|", ""},
		{"comprehension", "xs = [struct(a = x) for x in ys]\nxs[0]._|", ""},
		{"shadowed", "struct = f\nxs = [struct(a = 1)]\nxs[0]._|", ""},
		{"prior read", "xs = [struct(a = 1)]\nprint(xs)\nxs[0]._|", ""},
		{"other symbol", "xs = [struct(a = 1)]\ndef f(xs):\n    xs.clear()\nxs[0]._|", "a"},
		{"tuple index", "xs = [struct(a = 1)]\nxs[0, 1]._|", ""},
		{"bad argument", "xs = [struct(a = 1, **args)]\nxs[0]._|", ""},
		{"oversized index", "xs = [struct(a = 1)]\nxs[9999999999999999999999999]._|", ""},
		{"leading zero", "xs = [struct(a = 1)]\nxs[00]._|", ""},
		{"lambda", "xs = [struct(a = 1)]\nf = lambda: xs[0]._|", ""},
		{"comprehension result", "xs = [struct(a = 1)]\n[xs[0]._| for item in f(xs)]", ""},
		{"condition runs first", "xs = [struct(a = 1)]\nxs[0]._| if mutate(xs) else 0", ""},
		{"mutation after use", "xs = [struct(a = 1)]\nxs[0]._|\nxs.clear()", "a"},
		{"unclosed outer call", "xs = [struct(a = 1)]\nprint(xs[0]._|", "a"},
		{"bad list", "xs = [struct(a = 1),,]\nxs[0]._|", ""},
		{"bad index", "xs = [struct(a = 1)]\nxs[0._|", ""},
		{"later recovery", "xs = [struct(a = 1)]\nxs[0]._|\ny = [1,,2]", "a"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			src := strings.Replace(tc.src, "|", "", 1)
			dot := strings.LastIndex(src[:strings.Index(tc.src, "|")], ".")
			got := IndexedFields(Read(src, hirhost.Of(env)), dot, env)
			if tc.want == "" {
				if len(got) != 0 {
					t.Fatalf("got %+v, want none", got)
				}
				return
			}
			start := strings.Index(src, tc.want+" =")
			want := Field{Name: tc.want, Span: syntax.Span{Start: start, End: start + len(tc.want)}}
			if len(got) != 1 || got[0] != want {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestSharedFields(t *testing.T) {
	env := builtins.Environment{Names: []string{"struct"}, StructConstructor: "struct"}
	src := "def f(flag):\n    if flag:\n        cup = struct(taste = 1, leaves = 2)\n    else:\n        cup = struct(taste = 3, sugar = 4)\n    return cup.member\n"
	start := strings.LastIndex(src, "cup.member")
	got := At(Read(src, hirhost.Of(env)), syntax.Span{Start: start, End: start + 3}, env)
	a, b := strings.Index(src, "taste = 1"), strings.Index(src, "taste = 3")
	want := SharedField{Name: "taste", Origins: [2]syntax.Span{{Start: a, End: a + 5}, {Start: b, End: b + 5}}}
	if len(got.Fields) != 0 || len(got.SharedFields) != 1 || got.SharedFields[0] != want {
		t.Fatalf("got %+v, want shared %+v", got, want)
	}
}

func TestSharedFieldsRejectUncertainFlow(t *testing.T) {
	env := builtins.Environment{Names: []string{"struct"}, StructConstructor: "struct"}
	cases := map[string]string{
		"elif skips assignments":   "def f(c):\n    if c:\n        x = struct(a=1)\n    elif other:\n        pass\n    else:\n        x = struct(a=2)\n    x.member",
		"elif as first definition": "def f(c):\n    if c:\n        pass\n    elif other:\n        x = struct(a=1)\n    else:\n        x = struct(a=2)\n    x.member",
		"no else":                  "def f(c):\n    if c:\n        x = struct(a=1)\n    x.member",
		"inside arm":               "def f(c):\n    if c:\n        x = struct(a=1)\n        x.member\n    else:\n        x = struct(a=2)",
		"elif":                     "def f(c):\n    if c:\n        x = struct(a=1)\n    elif c:\n        x = struct(a=2)\n    else:\n        x = struct(a=3)\n    x.member",
		"nested":                   "def f(c):\n    if c:\n        if c:\n            x = struct(a=1)\n    else:\n        x = struct(a=2)\n    x.member",
		"extra statement":          "def f(c):\n    if c:\n        x = struct(a=1)\n        return x\n    else:\n        x = struct(a=2)\n    x.member",
		"reassigned":               "def f(c):\n    if c:\n        x = struct(a=1)\n    else:\n        x = struct(a=2)\n    x = struct(a=3)\n    x.member",
		"unknown arm":              "def f(c, y):\n    if c:\n        x = struct(a=1)\n    else:\n        x = y\n    x.member",
		"shadowed constructor":     "def f(c, struct):\n    if c:\n        x = struct(a=1)\n    else:\n        x = struct(a=2)\n    x.member",
		"malformed":                "def f(c):\n    if c:\n        x = struct(a=)\n    else:\n        x = struct(a=2)\n    x.member",
		"global":                   "if c:\n    x = struct(a=1)\nelse:\n    x = struct(a=2)\nx.member",
		"comprehension":            "def f(c):\n    if c:\n        x = struct(a=1)\n    else:\n        x = struct(a=2)\n    [x.member for y in ys]",
		"bad header":               "def f(c):\n    if c\n        x = struct(a=1)\n    else:\n        x = struct(a=2)\n    x.member",
		"semicolon":                "def f(c):\n    if c: x = struct(a=1); pass\n    else: x = struct(a=2)\n    x.member",
		"capture":                  "def f(c):\n    if c:\n        x = struct(a=1)\n    else:\n        x = struct(a=2)\n    def g():\n        x.member",
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			start := strings.Index(src, "x.member")
			got := At(Read(src, hirhost.Of(env)), syntax.Span{Start: start, End: start + 1}, env)
			if len(got.SharedFields) != 0 {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestSharedFieldIntersection(t *testing.T) {
	env := builtins.Environment{Names: []string{"record"}, StructConstructor: "record"}
	for _, tc := range []struct {
		second string
		want   []string
	}{
		{"taste=2, leaves=4", []string{"taste", "leaves"}},
		{"aroma=2, sugar=4", nil},
	} {
		src := "def f(c):\n    if c:\n        x = record(taste=1, leaves=3)\n    else:\n        x = record(" + tc.second + ")\n    x.member"
		start := strings.LastIndex(src, "x.member")
		got := At(Read(src, hirhost.Of(env)), syntax.Span{Start: start, End: start + 1}, env)
		var names []string
		for _, f := range got.SharedFields {
			names = append(names, f.Name)
		}
		if len(got.Fields) != 0 || !slices.Equal(names, tc.want) {
			t.Errorf("%s: got %+v, want %v", tc.second, got, tc.want)
		}
	}
}

func TestProviderFieldOrigins(t *testing.T) {
	const src = "P = schema(keys = {'color': '🍵', 'fl\\x61vor': 'Line 1\\nLine 2'})\nitem = P(flavor = 'tea')\nitem.flavor\n"
	env := builtins.Environment{Names: []string{"schema"}, ProviderFactory: builtins.ProviderFactory{Name: "schema", Fields: "keys"}}
	at := strings.LastIndex(src, "item.")
	receiver := syntax.Span{Start: at, End: at + len("item")}
	got := At(Read(src, hirhost.Of(env)), receiver, env)
	if len(got.ProviderFields) != 1 || len(got.Fields) != 0 {
		t.Fatalf("unexpected members %+v", got)
	}
	f := got.ProviderFields[0]
	if f.Name != "flavor" || f.Doc != "Line 1\nLine 2" || src[f.Span.Start:f.Span.End] != "'fl\\x61vor'" {
		t.Errorf("unexpected field %+v", f)
	}
	env.ProviderFactory = builtins.ProviderFactory{}
	if set := At(Read(src, hirhost.Of(env)), receiver, env); len(set.ProviderFields) != 0 {
		t.Errorf("unexpected fields without capability %+v", set)
	}
}

func TestRuleAttributeOrigins(t *testing.T) {
	const src = "candy=rule(implementation=_impl,attrs={'flavor':attr.string()})\ncandy()"
	start := strings.LastIndex(src, "candy")
	env := builtins.Environment{Names: []string{"rule", "attr"}, RuleFactory: builtins.RuleFactory{Name: "rule", Implementation: "implementation", Attributes: "attrs", Module: "attr"}}
	modules := []builtins.TypeDef{{Name: "attr", Methods: []builtins.Signature{{Name: "string"}}}}
	fields := RuleAttributes(Read(src, hirhost.Of(env)), syntax.Span{Start: start, End: start + 5}, env, modules)
	key := strings.Index(src, "'flavor'")
	want := Field{Name: "flavor", Span: syntax.Span{Start: key, End: key + 8}}
	if len(fields) != 1 || fields[0] != want {
		t.Fatalf("fields = %+v, want %+v", fields, want)
	}
}
