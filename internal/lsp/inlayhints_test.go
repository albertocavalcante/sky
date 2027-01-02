package lsp

import (
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/types"
	"github.com/bazel-contrib/buildtools/v10/build"
)

func TestInlayHints_VariableTypes(t *testing.T) {
	content := `x = 42
y = "hello"
z = [1, 2, 3]
config = {"timeout": 30}
flag = True
data = (1, "a")
`
	// Use config with HideForSingleChar=false to show hints for x, y, z
	config := InlayHintConfig{
		ShowVariableTypes:  true,
		ShowParameterTypes: true,
		HideForSingleChar:  false,
		MaxHintLength:      50,
	}
	hints := getInlayHintsWithConfig(t, content, config)

	expected := []struct {
		line  uint32
		label string
	}{
		{0, ": int"},
		{1, ": str"},
		{2, ": list[int]"},
		{3, ": dict[str, int]"},
		{4, ": bool"},
		{5, ": tuple[int, str]"},
	}

	if len(hints) != len(expected) {
		t.Fatalf("got %d hints, want %d", len(hints), len(expected))
	}

	for i, want := range expected {
		got := hints[i]
		if got.Position.Line != want.line {
			t.Errorf("hint[%d] line = %d, want %d", i, got.Position.Line, want.line)
		}
		if got.Label.Value.(string) != want.label {
			t.Errorf("hint[%d] label = %q, want %q", i, got.Label.Value, want.label)
		}
		if got.Kind != protocol.InlayHintKindType {
			t.Errorf("hint[%d] kind = %d, want %d (Type)", i, got.Kind, protocol.InlayHintKindType)
		}
	}
}

func TestInlayHints_TypeComments(t *testing.T) {
	content := `data = get_data()  # type: list[str]
config = load_config()  # type: dict[str, Any]
`
	hints := getInlayHints(t, content)

	expected := []struct {
		line  uint32
		label string
	}{
		{0, ": list[str]"},
		{1, ": dict[str, Any]"},
	}

	if len(hints) != len(expected) {
		t.Fatalf("got %d hints, want %d\nhints: %+v", len(hints), len(expected), hints)
	}

	for i, want := range expected {
		got := hints[i]
		if got.Position.Line != want.line {
			t.Errorf("hint[%d] line = %d, want %d", i, got.Position.Line, want.line)
		}
		if got.Label.Value.(string) != want.label {
			t.Errorf("hint[%d] label = %q, want %q", i, got.Label.Value, want.label)
		}
	}
}

func TestInlayHints_HideShortNames(t *testing.T) {
	content := `x = 1
i = 2
name = "test"
`
	config := InlayHintConfig{
		ShowVariableTypes:  true,
		ShowParameterTypes: true,
		HideForSingleChar:  true,
		MaxHintLength:      50,
	}

	hints := getInlayHintsWithConfig(t, content, config)

	// Should only have hint for "name", not "x" or "i"
	if len(hints) != 1 {
		t.Fatalf("got %d hints, want 1 (only 'name')", len(hints))
	}
	if hints[0].Position.Line != 2 {
		t.Errorf("hint line = %d, want 2", hints[0].Position.Line)
	}
}

func TestInlayHints_ShowShortNames(t *testing.T) {
	content := `x = 1
i = 2
`
	config := InlayHintConfig{
		ShowVariableTypes:  true,
		ShowParameterTypes: true,
		HideForSingleChar:  false, // Show all
		MaxHintLength:      50,
	}

	hints := getInlayHintsWithConfig(t, content, config)

	// Should have hints for both x and i
	if len(hints) != 2 {
		t.Fatalf("got %d hints, want 2", len(hints))
	}
}

func TestInlayHints_NoReassignmentHints(t *testing.T) {
	content := `count = 1
count = 2
count = 3
`
	hints := getInlayHints(t, content)

	// Should only have hint for first assignment
	if len(hints) != 1 {
		t.Fatalf("got %d hints, want 1", len(hints))
	}
	if hints[0].Position.Line != 0 {
		t.Errorf("hint line = %d, want 0", hints[0].Position.Line)
	}
}

func TestInlayHints_UnknownTypeSkipped(t *testing.T) {
	content := `unknown_result = unknown_function()
value = 42
`
	hints := getInlayHints(t, content)

	// Should only have hint for value (unknown function returns Unknown)
	if len(hints) != 1 {
		t.Fatalf("got %d hints, want 1", len(hints))
	}
	if hints[0].Label.Value.(string) != ": int" {
		t.Errorf("hint label = %q, want ': int'", hints[0].Label)
	}
}

func TestInlayHints_BuiltinCalls(t *testing.T) {
	content := `length = len([1, 2, 3])
text = str(42)
items = range(10)
`
	hints := getInlayHints(t, content)

	expected := []struct {
		line  uint32
		label string
	}{
		{0, ": int"},
		{1, ": str"},
		{2, ": range"},
	}

	if len(hints) != len(expected) {
		t.Fatalf("got %d hints, want %d", len(hints), len(expected))
	}

	for i, want := range expected {
		got := hints[i]
		if got.Label.Value.(string) != want.label {
			t.Errorf("hint[%d] label = %q, want %q", i, got.Label.Value, want.label)
		}
	}
}

func TestInlayHints_FunctionBody(t *testing.T) {
	content := `def my_func():
    count = 0
    name = "test"
    return count
`
	hints := getInlayHints(t, content)

	expected := []struct {
		line  uint32
		label string
	}{
		{1, ": int"},
		{2, ": str"},
	}

	if len(hints) != len(expected) {
		t.Fatalf("got %d hints, want %d\nhints: %+v", len(hints), len(expected), hints)
	}

	for i, want := range expected {
		got := hints[i]
		if got.Position.Line != want.line {
			t.Errorf("hint[%d] line = %d, want %d", i, got.Position.Line, want.line)
		}
		if got.Label.Value.(string) != want.label {
			t.Errorf("hint[%d] label = %q, want %q", i, got.Label.Value, want.label)
		}
	}
}

func TestInlayHints_ForLoop(t *testing.T) {
	content := `for item in [1, 2, 3]:
    print(item)
`
	config := InlayHintConfig{
		ShowVariableTypes:  true,
		ShowParameterTypes: true,
		HideForSingleChar:  false, // Show loop vars
		MaxHintLength:      50,
	}

	hints := getInlayHintsWithConfig(t, content, config)

	// Should have hint for loop variable "item"
	if len(hints) != 1 {
		t.Fatalf("got %d hints, want 1", len(hints))
	}
	if hints[0].Label.Value.(string) != ": int" {
		t.Errorf("hint label = %q, want ': int'", hints[0].Label)
	}
}

func TestInlayHints_IfStatement(t *testing.T) {
	content := `if True:
    value = 1
else:
    other = "test"
`
	hints := getInlayHints(t, content)

	expected := []struct {
		line  uint32
		label string
	}{
		{1, ": int"},
		{3, ": str"},
	}

	if len(hints) != len(expected) {
		t.Fatalf("got %d hints, want %d", len(hints), len(expected))
	}

	for i, want := range expected {
		got := hints[i]
		if got.Position.Line != want.line {
			t.Errorf("hint[%d] line = %d, want %d", i, got.Position.Line, want.line)
		}
		if got.Label.Value.(string) != want.label {
			t.Errorf("hint[%d] label = %q, want %q", i, got.Label.Value, want.label)
		}
	}
}

func TestInlayHints_TruncateLongTypes(t *testing.T) {
	content := `data = {"very_long_key_name_here": {"nested": {"deep": [1, 2, 3]}}}
`
	config := InlayHintConfig{
		ShowVariableTypes:  true,
		ShowParameterTypes: true,
		HideForSingleChar:  true,
		MaxHintLength:      20,
	}

	hints := getInlayHintsWithConfig(t, content, config)

	if len(hints) != 1 {
		t.Fatalf("got %d hints, want 1", len(hints))
	}

	// Should be truncated
	if len(hints[0].Label.Value.(string)) > 22 { // ": " + 20 chars
		t.Errorf("hint label too long: %q", hints[0].Label.Value)
	}
	if !strings.HasSuffix(hints[0].Label.Value.(string), "...") {
		t.Errorf("truncated label should end with ...: %q", hints[0].Label.Value)
	}
}

func TestInlayHints_RangeFiltering(t *testing.T) {
	content := `line0 = 1
line1 = 2
line2 = 3
line3 = 4
line4 = 5
`
	// Only request hints for lines 1-3
	rng := protocol.Range{
		Start: protocol.Position{Line: 1, Character: 0},
		End:   protocol.Position{Line: 3, Character: 100},
	}

	file, err := build.ParseDefault("test.star", []byte(content))
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	collector := newInlayHintCollector(content, rng, DefaultInlayHintConfig)
	hints := collector.collect(file)

	// Should only have hints for lines 1, 2, 3 (0-based)
	for _, h := range hints {
		if h.Position.Line < 1 || h.Position.Line > 3 {
			t.Errorf("hint at line %d is outside requested range [1, 3]", h.Position.Line)
		}
	}

	if len(hints) != 3 {
		t.Errorf("got %d hints, want 3", len(hints))
	}
}

func TestInlayHints_EmptyFile(t *testing.T) {
	content := ``
	hints := getInlayHints(t, content)

	if len(hints) != 0 {
		t.Errorf("got %d hints, want 0 for empty file", len(hints))
	}
}

func TestInlayHints_CommentOnly(t *testing.T) {
	content := `# This is just a comment
# No actual code
`
	hints := getInlayHints(t, content)

	if len(hints) != 0 {
		t.Errorf("got %d hints, want 0 for comment-only file", len(hints))
	}
}

func TestParseDocstringArgs(t *testing.T) {
	docstring := `Creates a custom target.

    This is a longer description.

    Args:
        name (str): The target name.
        srcs (list[Label]): Source files.
        deps (list[Label], optional): Dependencies.

    Returns:
        Target: The created target.
`

	result := parseDocstringArgs(docstring)

	tests := []struct {
		name     string
		wantType string
	}{
		{"name", "str"},
		{"srcs", "list[Label]"},
		{"deps", "list[Label]"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			typeRef, ok := result[tt.name]
			if !ok {
				t.Fatalf("missing parameter %q", tt.name)
			}
			if typeRef.String() != tt.wantType {
				t.Errorf("type = %q, want %q", typeRef.String(), tt.wantType)
			}
		})
	}
}

// Only the line of an argument gives its type, not the text below it.
func TestParseDocstringArgsText(t *testing.T) {
	for docstring, want := range map[string]string{
		"Args:\n    mode (string, optional): the mode\n":                                                  "string",
		"Args:\n    mode (string,optional): the mode\n":                                                   "string",
		"Args:\n    mode: the mode\n":                                                                     "",
		"Doc.\n\nArgs:\n    mode (list[string]): modes, as in\n        mode (string): the old form.\n":    "list[string]",
		"Doc.\n\n    Args:\n        mode (int): modes, as in\n            mode (string): the old form.\n": "int",
		"Args:\n    mode (int): as in\n        ```\n        mode (string): code\n        ```\n":           "int",
		"```\nArgs:\n    mode (string): code\n```\n":                                                      "",
		"Args:\n    mode (int): the mode\n\nReturns:\n    mode (string): the mode\n":                      "int",
		"Keyword Args:\n    mode (int): the mode\n":                                                       "int",
	} {
		got := ""
		if typ, ok := parseDocstringArgs(docstring)["mode"]; ok {
			got = typ.String()
		}
		if got != want {
			t.Errorf("%q: type %q, want %q", docstring, got, want)
		}
	}
}

// Helper functions

func getInlayHints(t *testing.T, content string) []protocol.InlayHint {
	t.Helper()
	return getInlayHintsWithConfig(t, content, DefaultInlayHintConfig)
}

func getInlayHintsWithConfig(t *testing.T, content string, config InlayHintConfig) []protocol.InlayHint {
	t.Helper()

	file, err := build.ParseDefault("test.star", []byte(content))
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}

	// Request full range
	lines := strings.Count(content, "\n") + 1
	rng := protocol.Range{
		Start: protocol.Position{Line: 0, Character: 0},
		End:   protocol.Position{Line: uint32(lines), Character: 0},
	}

	collector := newInlayHintCollector(content, rng, config)
	return collector.collect(file)
}

func TestInlayHintsRegression210(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		config        InlayHintConfig
		labels        []string
	}{
		{"scopes", "def f1():\n    result = 1\ndef f2():\n    result = \"x\"\n", InlayHintConfig{ShowVariableTypes: true}, []string{": int", ": str"}},
		{"disabled", "result = 1\nfor key in {\"a\": 1}:\n    pass\n", InlayHintConfig{}, nil},
		{"augmented", "total += 1\n", InlayHintConfig{ShowVariableTypes: true}, nil},
		{"dict iteration", "for key in {\"a\": 1}:\n    pass\n", InlayHintConfig{ShowVariableTypes: true}, []string{": str"}},
		{"function comment", "def func(arg): # type: (str) -> int\n    pass\n", InlayHintConfig{ShowParameterTypes: true}, []string{": str"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hints := getInlayHintsWithConfig(t, tc.content, tc.config)
			var labels []string
			for _, hint := range hints {
				labels = append(labels, hint.Label.Value.(string))
			}
			if !slices.Equal(labels, tc.labels) {
				t.Errorf("got %v, want %v", labels, tc.labels)
			}
		})
	}
}

func TestInlayHintsFormatTypeUnicodeRegression(t *testing.T) {
	typ := &types.NamedType{Name: "ééééé"}
	for _, tc := range []struct {
		limit int
		want  string
	}{{1, "."}, {2, ".."}, {3, "..."}, {4, "é..."}, {5, "ééééé"}} {
		collector := newInlayHintCollector("", protocol.Range{}, InlayHintConfig{MaxHintLength: tc.limit})
		if got := collector.formatType(typ); got != tc.want {
			t.Errorf("limit %d: got %q, want %q", tc.limit, got, tc.want)
		}
	}
}

func TestInlayHintsFunctionScopeOutsideRange(t *testing.T) {
	content := "def f1():\n    result = 1\ndef f2():\n    result = \"x\"\n"
	file, err := build.ParseDefault("test.star", []byte(content))
	if err != nil {
		t.Fatal(err)
	}
	rng := protocol.Range{Start: protocol.Position{Line: 2}, End: protocol.Position{Line: 4}}
	hints := newInlayHintCollector(content, rng, InlayHintConfig{ShowVariableTypes: true}).collect(file)
	if len(hints) != 1 || hints[0].Position.Line != 3 || hints[0].Label.Value != ": str" {
		t.Fatalf("got %+v", hints)
	}
}

func TestInlayHints_ShadowedBuiltinsAndAbs(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		want          []string
	}{
		{"shadowed by def", "def len(x):\n    return \"s\"\naa = len(1)\n", nil},
		{"shadowed by parameter", "def f(len):\n    aa = len(1)\nbb = len(1)\n", []string{": int"}},
		{"shadowed loop iterable", "def f(range):\n    for item in range(3):\n        pass\n", nil},
		{"abs", "def area(radius):\n    delta = abs(radius - 1.5)\n    return delta\nmeasured = 2.5\nerror = abs(measured)\n", []string{": float"}},
		{"optional callback", "callback = f()  # type: ((int) -> str) | None\n", []string{": ((int) -> str) | None"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, hint := range getInlayHints(t, tc.content) {
				got = append(got, hint.Label.Value.(string))
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("hints = %q, want %q", got, tc.want)
			}
		})
	}
}

// The work for a hint depends on the text that is shown, not on the size of the type.
func TestInlayHintDoesNotWriteTheWholeType(t *testing.T) {
	typ := types.Int()
	for range 3 {
		typ = types.Tuple(slices.Repeat([]types.TypeRef{typ}, 40)...)
	}
	collector := newInlayHintCollector("", protocol.Range{}, DefaultInlayHintConfig)

	const want = "tuple[tuple[tuple[int, int, int, int, int, int,..."
	if got := collector.formatType(typ); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if allocs := testing.AllocsPerRun(5, func() { collector.formatType(typ) }); allocs > 30 {
		t.Errorf("%.0f allocations for a text of %d characters", allocs, len(want))
	}
}

// Stopping early must not change what is shown.
func TestInlayHintIsTheStartOfTheType(t *testing.T) {
	typ := types.Union(types.Dict(types.Str(), types.Int()), types.Func(nil, types.None()), types.None())
	all := typ.String()
	for limit := range len(all) + 3 {
		want := all
		if limit > 0 && limit < len(all) {
			want = all[:max(limit-3, 0)] + "..."[:min(limit, 3)]
		}
		collector := newInlayHintCollector("", protocol.Range{}, InlayHintConfig{MaxHintLength: limit})
		if got := collector.formatType(typ); got != want {
			t.Errorf("limit %d: got %q, want %q", limit, got, want)
		}
	}
}

func TestInlayHints_UnknownTupleLoopMemberSkipped(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		want          []string
	}{
		{
			name:    "enumerate unknown element",
			content: "def f(srcs):\n    for idx, src in enumerate(srcs):\n        pass\n",
			want:    []string{": int"},
		},
		{
			name:    "dict items unknown value",
			content: "for key, value in {\"a\": foo()}.items():\n    pass\n",
			want:    []string{": str"},
		},
		{
			name:    "unknown tuple member does not block later typed assignment",
			content: "def f(srcs):\n    for idx, src in enumerate(srcs):\n        src = \"known\"\n",
			want:    []string{": int", ": str"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, hint := range getInlayHints(t, tc.content) {
				got = append(got, hint.Label.Value.(string))
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("hints = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestInlayHints_TypeSourcesRegressions(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    []string
	}{
		{
			name:    "bare star does not shift function type comment",
			content: "def f(name, *, deps):  # type: (str, list[str]) -> None\n    pass\n",
			want:    []string{": str", ": list[str]"},
		},
		{
			name:    "type ignore comment produces no hint",
			content: "count = compute()  # type: ignore\nother = compute()  # type: ignore[attr]\n",
			want:    nil,
		},
		{
			name: "docstring Attributes section does not leak into Args",
			content: strings.Join([]string{
				`def k(name, deps):`,
				`    """Do.`,
				``,
				`    Args:`,
				`        name (str): the name.`,
				``,
				`    Attributes:`,
				`        deps (dict): not a param doc.`,
				`    """`,
				`    pass`,
			}, "\n") + "\n",
			want: []string{": str"},
		},
		{
			name: "docstring Notes section does not leak into Args",
			content: strings.Join([]string{
				`def k(name, deps):`,
				`    """Do.`,
				``,
				`    Args:`,
				`        name (str): the name.`,
				``,
				`    Notes:`,
				`        deps (dict): not a param doc.`,
				`    """`,
				`    pass`,
			}, "\n") + "\n",
			want: []string{": str"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, hint := range getInlayHints(t, tc.content) {
				got = append(got, hint.Label.Value.(string))
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("hints = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestInlayHints_EmptyAndUnknownContainers(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    []string
	}{
		{"empty list", "aa = []\n", []string{": list"}},
		{"empty dict", "bb = {}\n", []string{": dict"}},
		{"dict with empty list value", "gg = {\"a\": []}\n", []string{": dict[str, list]"}},
		{"conditional empty then typed", "ee = [] if True else [1]\n", []string{": list[int]"}},
		{"conditional typed then empty", "jj = [1] if True else []\n", []string{": list[int]"}},
		{"list of empty and typed lists", "ff = [[], [1]]\n", []string{": list[list[int]]"}},
		{"concat empty and typed", "ii = [] + [1]\n", []string{": list[int]"}},
		{"conditional unknown element not dropped", "hh = [foo()] if cond else [1]\n", nil},
		{"list of unknown elements hidden", "kk = [foo()]\n", nil},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hints := getInlayHints(t, tc.content)
			var got []string
			for _, hint := range hints {
				label := hint.Label.Value.(string)
				if strings.Contains(label, "Unknown") {
					t.Errorf("hint %q contains Unknown", label)
				}
				got = append(got, label)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("hints = %q, want %q", got, tc.want)
			}
		})
	}
}
