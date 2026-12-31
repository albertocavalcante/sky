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

func callArgs(t *testing.T, source, function string) [][]output.Arg {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "BUILD"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Results []struct{ Args []output.Arg }
	}
	out := runQuery(t, dir, "json", "calls("+function+", //...)")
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
`, "f")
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
		nil,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("args = %#v\nwant   %#v", got, want)
	}
}

// Calls of one function on one line differ only in their arguments, so sorting by
// position and name must not reorder them.
func TestRun_JSONKeepsCallsOnOneLineInOrder(t *testing.T) {
	const n = 50
	var calls []string
	var want [][]output.Arg
	for i := range n {
		calls = append(calls, "g("+strconv.Itoa(i)+")", "f("+strconv.Itoa(i)+")")
	}
	for range 2 { // all of f, then all of g
		for i := range n {
			want = append(want, []output.Arg{{Values: []string{strconv.Itoa(i)}}})
		}
	}
	got := callArgs(t, "X = ["+strings.Join(calls, ", ")+"]\n", "*")
	if !reflect.DeepEqual(got, want) {
		t.Errorf("args = %v\nwant   %v", got, want)
	}
}
