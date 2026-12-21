//go:build ignore

// Run with: go test gen_unions.go gen_unions_check_test.go
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGeneratorNullabilityOfBuiltinsAndArrays(t *testing.T) {
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chdir(old); err != nil {
			t.Error(err)
		}
	}()
	source := strings.Join([]string{
		"package protocol",
		"import \"encoding/json\"",
		"type A struct { Small int8 `json:\"small\"`; Byte byte `json:\"byte\"`; Rune rune `json:\"rune\"`; Uintptr uintptr `json:\"uintptr\"`; Fixed [2]int `json:\"fixed\"`; Slice []int `json:\"slice\"`; Ptr *int `json:\"ptr\"` }",
		"type B struct { B string `json:\"b\"` }",
		"type Or_A_B struct { Value any }",
		"func (t *Or_A_B) UnmarshalJSON(x []byte) error {",
		"\tif string(x) == \"null\" {",
		"\t\tt.Value = nil",
		"\t\treturn nil",
		"\t}",
		"\tvar h0 A",
		"\tif err := json.Unmarshal(x, &h0); err == nil { t.Value = h0; return nil }",
		"\tvar h1 B",
		"\tif err := json.Unmarshal(x, &h1); err == nil { t.Value = h1; return nil }",
		"\treturn nil",
		"}", "",
	}, "\n")
	if err := os.WriteFile(filepath.Join(dir, "protocol.go"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	main()
	generated, err := os.ReadFile(filepath.Join(dir, "protocol.go"))
	if err != nil {
		t.Fatal(err)
	}
	want := `keySet{[]string{"byte", "fixed", "ptr", "rune", "slice", "small", "uintptr"}, nil, []string{"byte", "fixed", "rune", "small", "uintptr"}}`
	if !strings.Contains(string(generated), want) {
		t.Fatalf("missing correct required/non-null keys:\n%s", generated)
	}
}
