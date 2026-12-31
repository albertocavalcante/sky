package skyquery

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/query/output"
)

func callArgs(t *testing.T, source, query string) [][]output.Arg {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "BUILD"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Results []struct{ Args []output.Arg }
	}
	out := runQuery(t, dir, "json", query)
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	args := make([][]output.Arg, len(got.Results))
	for i, result := range got.Results {
		args[i] = result.Args
	}
	return args
}

func TestRun_JSONHasCallArguments(t *testing.T) {
	got := callArgs(t, `f("pos", -1, name = "app", srcs = ["a.cc"] + select({":x": [B]}), deps = [], *more, **rest)
f()
`, "calls(f, //...)")
	want := [][]output.Arg{
		{
			{Values: []string{"pos"}},
			{Values: []string{"-1"}},
			{Name: "name", Values: []string{"app"}},
			{Name: "srcs", Values: []string{"a.cc", "select", ":x", "B"}},
			{Name: "deps", Values: []string{}},
			{Unpack: "*", Values: []string{"more"}},
			{Unpack: "**", Values: []string{"rest"}},
		},
		{},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("args = %#v\nwant   %#v", got, want)
	}
}

// Calls of one function on one line differ only in their arguments.
func TestRun_JSONKeepsCallsOnOneLineInOrder(t *testing.T) {
	const n = 50
	var mixed []string
	for i := range n {
		arg := "(" + strconv.Itoa(i) + ")"
		mixed = append(mixed, "g"+arg, "f"+arg)
	}
	tests := []struct{ name, source, query string }{
		{"mixed names", "X = [" + strings.Join(mixed, ", ") + "]\n", "calls(f, //...) + calls(g, //...)"},
		{"every call", "X = [" + strings.Join(mixed, ", ") + "]\n", `calls("*", //...)`},
		{"union", "X = [f(n = 0), f(n = 1), f(n = 2)]\n", `attr(n, "2", calls(f, //...)) + calls(f, //...)`},
		{"chain", "X = f(0).f(1).f(2)\n", `calls("*", //...)`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := callArgs(t, tt.source, tt.query)
			if len(got) < 3 {
				t.Fatalf("got %d calls", len(got))
			}
			for i, args := range got {
				want := strconv.Itoa(i % n) // f and g each count from 0
				if len(args) != 1 || !reflect.DeepEqual(args[0].Values, []string{want}) {
					t.Errorf("call %d has args %v, want the value %s", i, args, want)
				}
			}
		})
	}
}

func TestRun_JSONHasArgumentsOnlyForCalls(t *testing.T) {
	if out := runQuery(t, writeFixture(t), "json", "defs(//...)"); strings.Contains(out, `"args"`) {
		t.Errorf("a definition has args:\n%s", out)
	}
}
