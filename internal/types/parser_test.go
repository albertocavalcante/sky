package types

import (
	"strings"
	"testing"
)

func TestParseTypeComment_SimpleTypes(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"# type: int", "int"},
		{"# type: str", "str"},
		{"# type: bool", "bool"},
		{"# type: float", "float"},
		{"# type: bytes", "bytes"},
		{"# type: None", "None"},
		{"# type: Any", "Any"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := ParseTypeComment(tt.input)
			if err != nil {
				t.Fatalf("ParseTypeComment(%q) error: %v", tt.input, err)
			}
			if got.String() != tt.want {
				t.Errorf("ParseTypeComment(%q) = %q, want %q", tt.input, got.String(), tt.want)
			}
		})
	}
}

func TestParseTypeComment_GenericTypes(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"# type: list[str]", "list[str]"},
		{"# type: list[int]", "list[int]"},
		{"# type: dict[str, int]", "dict[str, int]"},
		{"# type: dict[str,int]", "dict[str, int]"}, // no space
		{"# type: set[str]", "set[str]"},
		{"# type: tuple[int, str]", "tuple[int, str]"},
		{"# type: tuple[int, str, bool]", "tuple[int, str, bool]"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := ParseTypeComment(tt.input)
			if err != nil {
				t.Fatalf("ParseTypeComment(%q) error: %v", tt.input, err)
			}
			if got.String() != tt.want {
				t.Errorf("ParseTypeComment(%q) = %q, want %q", tt.input, got.String(), tt.want)
			}
		})
	}
}

func TestParseTypeComment_NestedGenerics(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"# type: list[list[int]]", "list[list[int]]"},
		{"# type: dict[str, list[int]]", "dict[str, list[int]]"},
		{"# type: list[dict[str, int]]", "list[dict[str, int]]"},
		{"# type: dict[str, dict[str, int]]", "dict[str, dict[str, int]]"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := ParseTypeComment(tt.input)
			if err != nil {
				t.Fatalf("ParseTypeComment(%q) error: %v", tt.input, err)
			}
			if got.String() != tt.want {
				t.Errorf("ParseTypeComment(%q) = %q, want %q", tt.input, got.String(), tt.want)
			}
		})
	}
}

func TestParseTypeComment_UnionTypes(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"# type: int | None", "int | None"},
		{"# type: str | int", "str | int"},
		{"# type: int | str | None", "int | str | None"},
		{"# type: list[str] | None", "list[str] | None"},
		{"# type: int|None", "int | None"}, // no spaces
		{"# type: int | str | bool", "int | str | bool"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := ParseTypeComment(tt.input)
			if err != nil {
				t.Fatalf("ParseTypeComment(%q) error: %v", tt.input, err)
			}
			if got.String() != tt.want {
				t.Errorf("ParseTypeComment(%q) = %q, want %q", tt.input, got.String(), tt.want)
			}
		})
	}
}

func TestParseTypeComment_Optional(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"# type: Optional[int]", "int | None"},
		{"# type: Optional[str]", "str | None"},
		{"# type: Optional[list[str]]", "list[str] | None"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := ParseTypeComment(tt.input)
			if err != nil {
				t.Fatalf("ParseTypeComment(%q) error: %v", tt.input, err)
			}
			if got.String() != tt.want {
				t.Errorf("ParseTypeComment(%q) = %q, want %q", tt.input, got.String(), tt.want)
			}
		})
	}
}

func TestParseTypeComment_FunctionTypes(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"# type: () -> None", "() -> None"},
		{"# type: () -> int", "() -> int"},
		{"# type: (int) -> str", "(int) -> str"},
		{"# type: (int, str) -> bool", "(int, str) -> bool"},
		{"# type: (int,str)->bool", "(int, str) -> bool"}, // compact
		{"# type: (list[str]) -> int", "(list[str]) -> int"},
		{"# type: (int, str, bool) -> None", "(int, str, bool) -> None"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := ParseTypeComment(tt.input)
			if err != nil {
				t.Fatalf("ParseTypeComment(%q) error: %v", tt.input, err)
			}
			if got.String() != tt.want {
				t.Errorf("ParseTypeComment(%q) = %q, want %q", tt.input, got.String(), tt.want)
			}
		})
	}
}

func TestParseTypeComment_Callable(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"# type: Callable[[], None]", "() -> None"},
		{"# type: Callable[[int], str]", "(int) -> str"},
		{"# type: Callable[[int, str], bool]", "(int, str) -> bool"},
		{"# type: Callable[..., int]", "(...) -> int"}, // variadic
		{"# type: (...) -> int", "(...) -> int"},       // round-trip form
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := ParseTypeComment(tt.input)
			if err != nil {
				t.Fatalf("ParseTypeComment(%q) error: %v", tt.input, err)
			}
			if got.String() != tt.want {
				t.Errorf("ParseTypeComment(%q) = %q, want %q", tt.input, got.String(), tt.want)
			}
		})
	}
}

func TestParseTypeComment_WhitespaceVariations(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"#type:int", "int"},
		{"# type:int", "int"},
		{"# type: int", "int"},
		{"# type:  int", "int"},
		{"# type :int", "int"}, // space before colon
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := ParseTypeComment(tt.input)
			if err != nil {
				t.Fatalf("ParseTypeComment(%q) error: %v", tt.input, err)
			}
			if got.String() != tt.want {
				t.Errorf("ParseTypeComment(%q) = %q, want %q", tt.input, got.String(), tt.want)
			}
		})
	}
}

func TestParseTypeComment_QualifiedNames(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"# type: module.Type", "module.Type"},
		{"# type: pkg.module.Type", "pkg.module.Type"},
		{"# type: list[module.Type]", "list[module.Type]"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := ParseTypeComment(tt.input)
			if err != nil {
				t.Fatalf("ParseTypeComment(%q) error: %v", tt.input, err)
			}
			if got.String() != tt.want {
				t.Errorf("ParseTypeComment(%q) = %q, want %q", tt.input, got.String(), tt.want)
			}
		})
	}
}

func TestParseTypeComment_BazelTypes(t *testing.T) {
	// Common Bazel/Starlark types
	tests := []struct {
		input string
		want  string
	}{
		{"# type: Label", "Label"},
		{"# type: Target", "Target"},
		{"# type: File", "File"},
		{"# type: ctx", "ctx"},
		{"# type: list[Label]", "list[Label]"},
		{"# type: list[File]", "list[File]"},
		{"# type: depset[File]", "depset[File]"},
		{"# type: struct", "struct"},
		{"# type: Provider", "Provider"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := ParseTypeComment(tt.input)
			if err != nil {
				t.Fatalf("ParseTypeComment(%q) error: %v", tt.input, err)
			}
			if got.String() != tt.want {
				t.Errorf("ParseTypeComment(%q) = %q, want %q", tt.input, got.String(), tt.want)
			}
		})
	}
}

func TestParseTypeComment_Errors(t *testing.T) {
	tests := []struct {
		input   string
		wantErr string
	}{
		{"not a type comment", "not a type comment"},
		{"# type:", "empty type"},
		{"# type: ", "empty type"},
		{"# type: list[", "unexpected end"},
		{"# type: list[int", "expected ']'"},
		{"# type: (int) ->", "unexpected end"},
		{"# type: (int ->", "expected ')'"},
		{"# type: |", "expected type name"},
		{"# type: int |", "unexpected end"},
		{"# type: int extra", "unexpected characters"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			_, err := ParseTypeComment(tt.input)
			if err == nil {
				t.Errorf("ParseTypeComment(%q) expected error containing %q", tt.input, tt.wantErr)
				return
			}
			if !contains(err.Error(), tt.wantErr) {
				t.Errorf("ParseTypeComment(%q) error = %q, want error containing %q", tt.input, err.Error(), tt.wantErr)
			}
		})
	}
}

func TestParseTypeString(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"int", "int"},
		{"list[str]", "list[str]"},
		{"int | None", "int | None"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := ParseTypeString(tt.input)
			if err != nil {
				t.Fatalf("ParseTypeString(%q) error: %v", tt.input, err)
			}
			if got.String() != tt.want {
				t.Errorf("ParseTypeString(%q) = %q, want %q", tt.input, got.String(), tt.want)
			}
		})
	}
}

func TestParseFunctionTypeComment(t *testing.T) {
	tests := []struct {
		input      string
		wantParams int
		wantReturn string
	}{
		{"# type: () -> None", 0, "None"},
		{"# type: (int) -> str", 1, "str"},
		{"# type: (int, str) -> bool", 2, "bool"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := ParseFunctionTypeComment(tt.input)
			if err != nil {
				t.Fatalf("ParseFunctionTypeComment(%q) error: %v", tt.input, err)
			}
			if len(got.Params) != tt.wantParams {
				t.Errorf("got %d params, want %d", len(got.Params), tt.wantParams)
			}
			if got.Return.String() != tt.wantReturn {
				t.Errorf("return = %q, want %q", got.Return.String(), tt.wantReturn)
			}
		})
	}
}

func TestParseFunctionTypeComment_NotFunction(t *testing.T) {
	_, err := ParseFunctionTypeComment("# type: int")
	if err == nil {
		t.Error("expected error for non-function type")
	}
}

func TestParseTypeString_DepthLimit(t *testing.T) {
	// Exactly at maxParseDepth (63 nested list[...] + innermost int = 64 parseType calls) should succeed.
	atCap := strings.Repeat("list[", maxParseDepth-1) + "int" + strings.Repeat("]", maxParseDepth-1)
	if _, err := ParseTypeString(atCap); err != nil {
		t.Fatalf("ParseTypeString(depth %d) unexpected error: %v", maxParseDepth, err)
	}

	// Flat unions with many members should not hit the nesting cap.
	flatUnion := strings.Repeat("int | ", 100) + "str"
	if _, err := ParseTypeString(flatUnion); err != nil {
		t.Fatalf("ParseTypeString(flat union) unexpected error: %v", err)
	}

	// Deeply nested expressions exceeding max depth must fail cleanly.
	cases := []struct {
		name  string
		input string
	}{
		{
			name:  "one over cap",
			input: strings.Repeat("list[", maxParseDepth) + "int" + strings.Repeat("]", maxParseDepth),
		},
		{
			name:  "nested generics",
			input: strings.Repeat("list[", 100) + "int" + strings.Repeat("]", 100),
		},
		{
			name:  "huge unclosed nested generics",
			input: strings.Repeat("list[", 10000),
		},
		{
			name:  "nested parens",
			input: strings.Repeat("(", 100) + "int" + strings.Repeat(")", 100),
		},
		{
			name:  "nested optional",
			input: strings.Repeat("Optional[", 100) + "int" + strings.Repeat("]", 100),
		},
		{
			name:  "nested union",
			input: strings.Repeat("Union[int, ", 100) + "str" + strings.Repeat("]", 100),
		},
		{
			name:  "nested function returns",
			input: strings.Repeat("() -> ", 100) + "int",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseTypeString(tc.input)
			if err == nil {
				t.Fatalf("ParseTypeString(%s) succeeded, want max depth error", tc.name)
			}
			if !strings.Contains(err.Error(), "depth") {
				t.Errorf("ParseTypeString(%s) error = %q, want error mentioning depth", tc.name, err.Error())
			}
		})
	}
}

func TestParseTypeString_UTF8AndDottedNames(t *testing.T) {
	valid := []struct {
		input string
		want  string
	}{
		{"α", "α"},
		{"list[α]", "list[α]"},
		{"модуль.Тип", "модуль.Тип"},
		{"α | β", "α | β"},
		{"int\u00a0|\u00a0str", "int | str"}, // non-breaking space
		{"_priv.Type_1", "_priv.Type_1"},
	}

	for _, tc := range valid {
		t.Run("valid/"+tc.input, func(t *testing.T) {
			got, err := ParseTypeString(tc.input)
			if err != nil {
				t.Fatalf("ParseTypeString(%q) error: %v", tc.input, err)
			}
			if got.String() != tc.want {
				t.Errorf("ParseTypeString(%q) = %q, want %q", tc.input, got.String(), tc.want)
			}
		})
	}

	invalid := []string{
		"int.",
		"a..b",
		"a.b.",
		".a",
		"a.1",
		"list[int.]",
		"int. | str",
		"§",
		"\xff",
		"a.\xff",
	}

	for _, input := range invalid {
		t.Run("invalid/"+input, func(t *testing.T) {
			got, err := ParseTypeString(input)
			if err == nil {
				t.Errorf("ParseTypeString(%q) = %q, want error", input, got.String())
			}
		})
	}
}

func TestParseType_UnionSyntax(t *testing.T) {
	got, err := ParseTypeString("Union[int, str]")
	if err != nil {
		t.Fatalf("ParseTypeString(Union[int, str]) error: %v", err)
	}
	u, ok := got.(*UnionType)
	if !ok {
		t.Fatalf("ParseTypeString(Union[int, str]) type = %T, want *UnionType", got)
	}
	if !u.Equal(Union(Int(), Str())) {
		t.Errorf("got %q, want %q", u.String(), "int | str")
	}

	// Single-arg Union unwraps
	single, err := ParseTypeString("Union[int]")
	if err != nil {
		t.Fatalf("ParseTypeString(Union[int]) error: %v", err)
	}
	if !single.Equal(Int()) {
		t.Errorf("ParseTypeString(Union[int]) = %q, want int", single.String())
	}

	// Nested Union flattens
	nested, err := ParseTypeString("Union[int, Union[str, None]]")
	if err != nil {
		t.Fatalf("ParseTypeString(nested Union) error: %v", err)
	}
	if !nested.Equal(Union(Int(), Str(), None())) {
		t.Errorf("got %q, want int | str | None", nested.String())
	}

	// Empty Union is an error
	if _, err := ParseTypeString("Union[]"); err == nil {
		t.Error("ParseTypeString(Union[]) succeeded, want error")
	}
}

func TestParseType_CallableEllipsisDistinct(t *testing.T) {
	variadic, err := ParseTypeString("Callable[..., int]")
	if err != nil {
		t.Fatalf("ParseTypeString(Callable[..., int]) error: %v", err)
	}
	zeroArg, err := ParseTypeString("Callable[[], int]")
	if err != nil {
		t.Fatalf("ParseTypeString(Callable[[], int]) error: %v", err)
	}
	if variadic.Equal(zeroArg) {
		t.Errorf("Callable[..., int] should not equal Callable[[], int] (both %q)", variadic.String())
	}
	if variadic.String() == zeroArg.String() {
		t.Errorf("Callable[..., int].String() == Callable[[], int].String() == %q", variadic.String())
	}

	// Round-trip String() back through ParseTypeString
	roundTripped, err := ParseTypeString(variadic.String())
	if err != nil {
		t.Fatalf("ParseTypeString(%q) round-trip error: %v", variadic.String(), err)
	}
	if !variadic.Equal(roundTripped) {
		t.Errorf("round-trip mismatch: got %q, want %q", roundTripped.String(), variadic.String())
	}
}

func TestParseType_ParenthesizedTypes(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"(int)", "int"},
		{"(int | str)", "int | str"},
		{"((int | str))", "int | str"},
		{"(int | str) | None", "int | str | None"},
		{"list[(int | str)]", "list[int | str]"},
		{"(int | str) -> bool", "(int | str) -> bool"},
		{"((int) -> str) | None", "((int) -> str) | None"},
		{"(int) -> (str | None)", "(int) -> str | None"},
		{"((int) -> str) -> bool", "((int) -> str) -> bool"},
	}

	for _, tc := range tests {
		t.Run(tc.input, func(t *testing.T) {
			got, err := ParseTypeString(tc.input)
			if err != nil {
				t.Fatalf("ParseTypeString(%q) error: %v", tc.input, err)
			}
			if got.String() != tc.want {
				t.Errorf("ParseTypeString(%q) = %q, want %q", tc.input, got.String(), tc.want)
			}
		})
	}

	invalid := []string{
		"()",
		"(...)",
		"(int, str)",
	}
	for _, input := range invalid {
		t.Run("invalid/"+input, func(t *testing.T) {
			if got, err := ParseTypeString(input); err == nil {
				t.Errorf("ParseTypeString(%q) = %q, want error", input, got.String())
			}
		})
	}
}

// TestUnionString_FunctionMembersRoundTrip checks that printing a type and
// parsing the result gives the same type. "->" extends over a following "|",
// so a function member of a union needs parentheses.
func TestUnionString_FunctionMembersRoundTrip(t *testing.T) {
	tests := []struct{ input, want string }{
		{"((int) -> str) | None", "((int) -> str) | None"},
		{"(int) -> (str | None)", "(int) -> str | None"},
		{"None | ((int) -> str)", "None | ((int) -> str)"},
		{"((int) -> str) | ((str) -> int)", "((int) -> str) | ((str) -> int)"},
		{"Optional[Callable[..., int]]", "((...) -> int) | None"},
		{"((int) -> (str | None)) | bool", "((int) -> str | None) | bool"},
		{"list[((int) -> str) | None]", "list[((int) -> str) | None]"},
		{"(((int) -> str) | None) -> bool", "(((int) -> str) | None) -> bool"},
		{"(int) -> (((str) -> bool) | None)", "(int) -> ((str) -> bool) | None"},
	}
	for _, tc := range tests {
		t.Run(tc.input, func(t *testing.T) {
			first, err := ParseTypeString(tc.input)
			if err != nil {
				t.Fatalf("ParseTypeString(%q) error: %v", tc.input, err)
			}
			printed := first.String()
			if printed != tc.want {
				t.Errorf("ParseTypeString(%q) prints %q, want %q", tc.input, printed, tc.want)
			}
			second, err := ParseTypeString(printed)
			if err != nil {
				t.Fatalf("ParseTypeString(%q) error: %v", printed, err)
			}
			if !first.Equal(second) {
				t.Errorf("%q printed as %q, which parses as a different type", tc.input, printed)
			}
		})
	}
}

func TestParseTypeComment_TrailingComment(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"# type: int  # count", "int"},
		{"# type: list[str] # list of names", "list[str]"},
		{"# type: (int, str) -> bool  # predicate", "(int, str) -> bool"},
		{"# type: int#no-space", "int"},
	}

	for _, tc := range tests {
		t.Run(tc.input, func(t *testing.T) {
			got, err := ParseTypeComment(tc.input)
			if err != nil {
				t.Fatalf("ParseTypeComment(%q) error: %v", tc.input, err)
			}
			if got.String() != tc.want {
				t.Errorf("ParseTypeComment(%q) = %q, want %q", tc.input, got.String(), tc.want)
			}
		})
	}

	if _, err := ParseTypeComment("# type: # empty"); err == nil {
		t.Error("ParseTypeComment(\"# type: # empty\") succeeded, want error")
	}
}

func TestParseTypeComment_TypeIgnoreRejected(t *testing.T) {
	for _, comment := range []string{
		"# type: ignore",
		"# type: ignore[attr]",
		"# type: ignore[attr, misc]",
		"# type: ignore  # reason",
		"#type: ignore",
	} {
		if got, err := ParseTypeComment(comment); err == nil {
			t.Errorf("ParseTypeComment(%q) = %v, want error", comment, got)
		}
	}
	// A type whose name merely starts with "ignore" is still allowed.
	if got, err := ParseTypeComment("# type: ignored_result"); err != nil || got.String() != "ignored_result" {
		t.Errorf("ParseTypeComment(# type: ignored_result) = %v, %v", got, err)
	}
}

// Helper function
func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(substr) == 0 ||
		(len(s) > 0 && len(substr) > 0 && findSubstring(s, substr)))
}

func findSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
