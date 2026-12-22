package dialectnames

import (
	"reflect"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/dialectfile"
)

func dialect(t *testing.T, text string) *dialectfile.Dialect {
	t.Helper()
	f, err := dialectfile.Parse("x", []byte("dialect(name = \"a\")\n"+text))
	if err != nil {
		t.Fatal(err)
	}
	set, err := dialectfile.NewSet([]*dialectfile.File{f}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return set.Dialect("a")
}

func TestBuiltinsAndModules(t *testing.T) {
	d := dialect(t, `limit: int
"""The limit."""
def run(cmd: str) -> Os:
    """Run it."""
os: Os
class Os:
    """The system."""
    name: str
    def exit(): ...
    path: Path
    """Paths of the system."""
class Path:
    """Paths."""
    def join(*parts): ...
    os: Os
`)
	want := builtins.Builtins{
		Functions: []builtins.Signature{{Name: "run", Doc: "Run it.", ReturnType: "Os", Params: []builtins.Param{{Name: "cmd", Type: "str", Required: true}}}},
		Globals:   []builtins.Field{{Name: "limit", Type: "int", Doc: "The limit."}},
	}
	if got := Builtins(d); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	os := builtins.TypeDef{
		Name: "os", Doc: "The system.",
		Fields:  []builtins.Field{{Name: "name", Type: "str"}, {Name: "path", Type: "Path", Doc: "Paths of the system."}},
		Methods: []builtins.Signature{{Name: "exit"}},
	}
	if got := Modules(d); !reflect.DeepEqual(got, []builtins.TypeDef{os}) {
		t.Errorf("got  %+v\nwant %+v", got, os)
	}
	os.Name = "os.path.os"
	if got, ok := Module(d, "os.path.os"); !ok || !reflect.DeepEqual(got, os) {
		t.Errorf("got  %+v\nwant %+v", got, os)
	}
	for _, name := range []string{"run", "limit", "os.name", "os.exit", "gone", "run.path", ""} {
		if got, ok := Module(d, name); ok {
			t.Errorf("%q is a module: %+v", name, got)
		}
	}
	for name, want := range map[string]string{"run": "run", "os": "os", "os.path.join": "join", "os.join": "", "run.x": "", "": "", "os.": ""} {
		if n, ok := Lookup(d, name); n.Name != want || ok != (want != "") {
			t.Errorf("Lookup(%q) = %q, %v", name, n.Name, ok)
		}
	}
}

func TestSignature(t *testing.T) {
	for params, want := range map[string]string{
		"":                    "",
		"a, /":                "a /",
		"a, /, b":             "a / b",
		"a, *, b, c":          "a * b c",
		"a, /, *, b, **c":     "a / * b c",
		"*a, b":               "a b",
		"a, /, b, *c, d, **e": "a / b c d e",
		"**a":                 "a",
	} {
		got := ""
		for _, p := range Signature(dialect(t, "def f("+params+"): ...").Names[0]).Params {
			if got != "" {
				got += " "
			}
			got += p.Name
		}
		if got != want {
			t.Errorf("(%s): %q, want %q", params, got, want)
		}
	}
}
