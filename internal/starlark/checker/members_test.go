package checker

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
)

func messages(t *testing.T, env builtins.Environment, src string) []string {
	t.Helper()
	found, err := New(DefaultOptions().WithEnvironment(env)).CheckFile("a.star", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, d := range found {
		got = append(got, d.Pos.String()+" "+d.Code+" "+d.Message)
	}
	return got
}

func TestUnknownMembers(t *testing.T) {
	path := &builtins.Namespace{Members: map[string]*builtins.Namespace{"join": nil}}
	env := builtins.Environment{
		Names: []string{"os", "open", "part"},
		Namespaces: map[string]*builtins.Namespace{
			"os":   {Members: map[string]*builtins.Namespace{"getcwd": nil, "path": path}},
			"part": {Open: true, Members: map[string]*builtins.Namespace{"path": path}},
		},
	}
	path.Members["path"] = path // a type can have members of its own type
	for src, want := range map[string][]string{
		"x = os.getcwd()":                       {},
		"x = os.getcwdd()":                      {"a.star:1:8 undefined undefined: os.getcwdd (did you mean os.getcwd?)"},
		"x = os.path.join('a')":                 {},
		"x = os.path.joinn('a')":                {"a.star:1:13 undefined undefined: os.path.joinn (did you mean os.path.join?)"},
		"x = os.zzzzzz.y.z":                     {"a.star:1:8 undefined undefined: os.zzzzzz"},
		"x = open.anything.at.all":              {},
		"def f(os):\n  return os.other":         {},
		"def f():\n  os = 1\n  return os.other": {},
		"os = struct\nx = os.other":             {"a.star:1:6 undefined undefined: struct"},
		"x = [os.gone for y in (os.lost,)]":     {"a.star:1:9 undefined undefined: os.gone", "a.star:1:27 undefined undefined: os.lost"},
		"x = os.getcwd().whatever":              {},
		"x = part.anything":                     {},
		"x = part.path.gone":                    {"a.star:1:15 undefined undefined: part.path.gone"},
		"x = (os).path.path.path.gone":          {"a.star:1:25 undefined undefined: os.path.path.path.gone"},
		// A file that asks for a member can use it.
		"x = os.new if hasattr(os, 'new') else 1":                            {},
		"x = os.path.new if hasattr(os.path.path, 'new') else 1":             {},
		"x = os.new if hasattr(os.path, 'new') else 1":                       {"a.star:1:8 undefined undefined: os.new"},
		"x = os.new if hasattr(os, 'neww') else 1":                           {"a.star:1:8 undefined undefined: os.new"},
		"def hasattr(a, b): return a == b\nx = hasattr(os, 'new') or os.new": {"a.star:2:30 undefined undefined: os.new"},
	} {
		if got := messages(t, env, src); !slices.Equal(got, want) {
			t.Errorf("%s\ngot  %q\nwant %q", src, got, want)
		}
	}
}

// A long chain takes time in proportion to its length.
func TestUnknownMembersInLongChain(t *testing.T) {
	env := builtins.Environment{Names: []string{"os"}, Namespaces: map[string]*builtins.Namespace{"os": {Members: map[string]*builtins.Namespace{"a": nil}}}}
	if got := messages(t, env, "x = os"+strings.Repeat(".a", 2_000)); len(got) != 0 {
		t.Errorf("got %q", got)
	}
}

// Looking for a similar name in a long list takes time, so a file with many mistakes
// gets suggestions for the first ones only.
func TestManyUnknownMembers(t *testing.T) {
	members := map[string]*builtins.Namespace{}
	for i := range 10_000 {
		members[fmt.Sprintf("member_number_%d", i)] = nil
	}
	env := builtins.Environment{Names: []string{"os"}, Namespaces: map[string]*builtins.Namespace{"os": {Members: members}}}
	var src strings.Builder
	for i := range 20_000 {
		fmt.Fprintf(&src, "os.membr_number_%d\nmembr_number_%[1]d\n", i)
	}
	for i := range 10_000 {
		env.Names = append(env.Names, fmt.Sprintf("member_number_%d", i))
	}
	start := time.Now()
	got := messages(t, env, src.String())
	if took := time.Since(start); took > time.Minute { // it is a second without the race detector
		t.Errorf("took %v", took)
	}
	if len(got) != 40_000 || !strings.HasSuffix(got[0], "(did you mean os.member_number_0?)") || strings.Contains(got[len(got)-1], "did you mean") {
		t.Errorf("%d findings: %q ... %q", len(got), got[0], got[len(got)-1])
	}
}

func TestEnvironmentAllowsSyntax(t *testing.T) {
	const src = "for i in [1]:\n    pass\ndef f():\n    while True:\n        pass\n"
	if got := messages(t, builtins.Environment{}, src); len(got) != 2 {
		t.Errorf("plain Starlark: %q", got)
	}
	if got := messages(t, builtins.Environment{While: true, TopLevelControl: true}, src); len(got) != 0 {
		t.Errorf("both allowed: %q", got)
	}
	if got := messages(t, builtins.Environment{While: true}, src); len(got) != 1 {
		t.Errorf("while allowed: %q", got)
	}
	if got := messages(t, builtins.Environment{MissingCore: []string{"set"}}, "x = set([1])"); len(got) != 1 || !strings.Contains(got[0], "undefined: set") {
		t.Errorf("without set: %q", got)
	}
}

func TestUnknownMembersDepthBound(t *testing.T) {
	// Build a self-referential namespace chain to verify maxNamespaceDepth bounds lookup.
	ns := &builtins.Namespace{Members: map[string]*builtins.Namespace{}}
	ns.Members["sub"] = ns
	env := builtins.Environment{
		Names:      []string{"root"},
		Namespaces: map[string]*builtins.Namespace{"root": ns},
	}
	// Within depth bound: unknown leaf is reported.
	within := "x = root" + strings.Repeat(".sub", maxNamespaceDepth-2) + ".missing\n"
	if got := messages(t, env, within); len(got) != 1 || !strings.Contains(got[0], "missing") {
		t.Errorf("within depth bound: got %q, want missing diagnostic", got)
	}
	// Beyond depth bound: lookup stops safely without reporting.
	beyond := "x = root" + strings.Repeat(".sub", maxNamespaceDepth) + ".missing\n"
	if got := messages(t, env, beyond); len(got) != 0 {
		t.Errorf("beyond depth bound: got %q, want none", got)
	}
}
