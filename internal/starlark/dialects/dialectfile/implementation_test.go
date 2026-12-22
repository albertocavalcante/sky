package dialectfile

import (
	"strings"
	"testing"
)

func newSet(t *testing.T, texts ...string) (*Set, error) {
	t.Helper()
	var files []*File
	for i, text := range texts {
		files = append(files, parse(t, string(rune('f'+i)), text))
	}
	return NewSet(files, nil)
}

func TestImplementation(t *testing.T) {
	for _, tt := range []struct {
		texts []string // the last one is looked at
		want  string   // the implementation, or an error with a ":"
	}{
		{[]string{`dialect(name = "a")`}, "go"},
		{[]string{`dialect(name = "a", implementation = "go", syntax = ["set", "while", "top_level_control", "global_reassign", "load_binds_globally", "recursion"])`}, "go"},
		{[]string{`dialect(name = "a", implementation = "java", syntax = ["set", "global_reassign", "load_binds_globally", "recursion"])`}, "java"},
		{[]string{`dialect(name = "a", implementation = "rust", syntax = ["top_level_control"])`}, "rust"},
		{[]string{`dialect(name = "a", implementation = "java")`, `dialect(name = "b", extends = "a")`}, "java"},
		{[]string{`dialect(name = "a", implementation = "java")`, `dialect(name = "b", extends = "a", implementation = "java")`}, "java"},
		// The order of the settings does not matter.
		{[]string{"dialect(name = \"a\",\n  syntax = [\"set\", \"while\"],\n  implementation = \"java\")"}, `f:2:20: syntax "while" does not exist in the java implementation of Starlark`},
		{[]string{`dialect(name = "a", implementation = "rust", syntax = ["while"])`}, `f:1:56: syntax "while" does not exist in the rust implementation`},
		{[]string{`dialect(name = "a", implementation = "java", syntax = ["top_level_control"])`}, `f:1:56: syntax "top_level_control" does not exist in the java`},
		{[]string{`dialect(name = "a", implementation = "java")`, "dialect(name = \"b\", extends = \"a\",\n syntax = [\"while\"])"}, `g:2:12: syntax "while" does not exist in the java`},
		{[]string{`dialect(name = "a")`, "dialect(name = \"b\", extends = \"a\",\n implementation = \"java\")"}, `g:2:1: implementation "java" differs from "go", which dialect "a" has`},
		{[]string{`dialect(name = "a", implementation = "java")`, `dialect(name = "b", extends = "a", implementation = "go")`}, `g:1:1: implementation "go" differs from "java"`},
	} {
		set, err := newSet(t, tt.texts...)
		if err != nil {
			if !strings.Contains(tt.want, ":") || !strings.HasPrefix(err.Error(), tt.want) {
				t.Errorf("%s:\ngot  %v\nwant %s", tt.texts, err, tt.want)
			}
			continue
		}
		names := set.Names()
		if im := set.Dialect(names[len(names)-1]).Implementation; im.Name != tt.want {
			t.Errorf("%s: got %q, want %s", tt.texts, im.Name, tt.want)
		}
	}
}

// Nothing is said about set unless the file has the word no_set.
func TestNoSet(t *testing.T) {
	for _, tt := range []struct {
		texts   []string
		missing bool
	}{
		{[]string{`dialect(name = "a")`}, false},
		{[]string{`dialect(name = "a", syntax = [])`}, false},
		{[]string{`dialect(name = "a", syntax = ["while"])`}, false},
		{[]string{`dialect(name = "a", syntax = ["set"])`}, false},
		{[]string{`dialect(name = "a", syntax = ["while", "no_set"])`}, true},
		{[]string{`dialect(name = "a", syntax = ["no_set"])`, `dialect(name = "b", extends = "a")`}, true},
		{[]string{`dialect(name = "a", syntax = ["no_set"])`, `dialect(name = "b", extends = "a", syntax = ["set"])`}, false},
		{[]string{`dialect(name = "a", syntax = ["set"])`, `dialect(name = "b", extends = "a", syntax = ["no_set"])`}, true},
	} {
		set, err := newSet(t, tt.texts...)
		if err != nil {
			t.Fatal(err)
		}
		names := set.Names()
		if got := set.Dialect(names[len(names)-1]).NoSet; got != tt.missing {
			t.Errorf("%s: set missing = %v", tt.texts, got)
		}
	}
}
