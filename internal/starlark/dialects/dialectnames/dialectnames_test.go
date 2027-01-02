package dialectnames

import (
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/dialectfile"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func TestEnvironment(t *testing.T) {
	var files []*dialectfile.File
	for _, text := range []string{
		`dialect(name = "a", syntax = ["no_set", "while", "top_level_control", "global_reassign", "load_binds_globally"])
os: Os
other: Os
part: Part
free: Any
def make() -> Os: ...
class Os:
    path: Path
    name: str
class Path:
    os: Os
class Part:
    os: Os
    ...
`,
		"dialect(name = \"b\")\n...",
	} {
		f, err := dialectfile.Parse("x", []byte(text))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	set, err := dialectfile.NewSet(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := Provider{Set: set}
	env, ok := p.Environment("a", filekind.KindStarlark)
	if !ok || !slices.Equal(env.Names, []string{"os", "other", "part", "free", "make"}) || env.Openness != 0 {
		t.Errorf("got %+v, %v", env, ok)
	}
	if !env.While || !env.TopLevelControl || !env.GlobalReassign || !env.LoadBindsGlobally || !slices.Equal(env.MissingCore, []string{"set"}) {
		t.Errorf("syntax: %+v", env)
	}
	os := env.Namespaces["os"]
	if len(env.Namespaces) != 3 || os == nil || os.Open || len(os.Members) != 2 || os.Members["name"] != nil {
		t.Fatalf("namespaces: %+v", env.Namespaces)
	}
	if os.Members["path"].Members["os"] != os || env.Namespaces["other"] != os {
		t.Error("a type is not the same everywhere")
	}
	if part := env.Namespaces["part"]; !part.Open || part.Members["os"] != os {
		t.Errorf("part: %+v", part)
	}

	env, _ = p.Environment("b", filekind.KindStarlark)
	if env.Openness != builtins.Open || env.While || env.TopLevelControl || env.GlobalReassign || env.LoadBindsGlobally || env.MissingCore != nil {
		t.Errorf("b: %+v", env)
	}
	for _, p := range []Provider{p, {}} {
		if env, ok := p.Environment("bazel", filekind.KindBUILD); !ok || !slices.Contains(env.Names, "cc_library") && !slices.Contains(env.Names, "glob") {
			t.Errorf("bazel: %v %d names", ok, len(env.Names))
		}
	}
}

// The checker reports wrong arguments of the functions in a dialect file, and nothing
// that it cannot know.
func TestCallArguments(t *testing.T) {
	f, err := dialectfile.Parse("x", []byte(`dialect(name = "a")
os: Os
def make(name, deps = None, *, mode): ...
def first(a, /, b = None): ...
def many(a, *rest, last = None): ...
def any(*args, **kwargs): ...
class Os:
    path: Path
    run: Callable
    def exec(cmd, *, env = None): ...
class Path:
    os: Os
    def join(a, *more): ...
`))
	if err != nil {
		t.Fatal(err)
	}
	set, err := dialectfile.NewSet([]*dialectfile.File{f}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := checker.New(checker.OptionsFor(Provider{Set: set}, "a", filekind.KindStarlark))
	for src, want := range map[string]string{
		`make("n", mode = 1)`:                     "",
		`make("n", None, mode = 1)`:               "",
		`make(name = "n", mod = 1, mode = 1)`:     `make: unexpected keyword argument "mod"`,
		`make("n")`:                               `make: missing required argument "mode"`,
		`make("n", None, 1, mode = 1)`:            "make: too many positional arguments",
		`make(**{})`:                              "",
		`first(1, b = 2)`:                         "",
		`first()`:                                 `first: missing required argument "a"`,
		`many(1, 2, 3, last = 4)`:                 "",
		`many(1, 2, lst = 4)`:                     `many: unexpected keyword argument "lst"`,
		`any(1, a = 2)`:                           "",
		`os.exec("a", env = {})`:                  "",
		`os.exec("a", envv = {})`:                 `os.exec: unexpected keyword argument "envv"`,
		`os.path.os.exec()`:                       `os.path.os.exec: missing required argument "cmd"`,
		`os.path.join("a", "b", "c")`:             "",
		`os.run(1, a = 2)`:                        "",
		"def f(os):\n    os.exec(envv = 1)\nf(1)": "",
	} {
		diags, err := c.CheckFile("x.star", []byte(src+"\n"))
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, d := range diags {
			got = append(got, d.Message)
		}
		if strings.Join(got, "; ") != want {
			t.Errorf("%s: %q, want %q", src, got, want)
		}
	}
}

func TestEnvironmentMissingCoreFromImplementation(t *testing.T) {
	var files []*dialectfile.File
	for _, text := range []string{
		`dialect(name = "java_host", implementation = "java")`,
		`dialect(name = "java_noset", implementation = "java", syntax = ["no_set"])`,
		`dialect(name = "rust_host", implementation = "rust")`,
		`dialect(name = "go_host", implementation = "go")`,
	} {
		f, err := dialectfile.Parse("x", []byte(text))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	set, err := dialectfile.NewSet(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := Provider{Set: set}

	env, ok := p.Environment("java_host", filekind.KindStarlark)
	if !ok {
		t.Fatal("java_host missing")
	}
	for _, name := range []string{"bytes", "chr", "ord"} {
		if !slices.Contains(env.MissingCore, name) {
			t.Errorf("java_host MissingCore = %v, want %q included", env.MissingCore, name)
		}
	}

	env, ok = p.Environment("java_noset", filekind.KindStarlark)
	if !ok {
		t.Fatal("java_noset missing")
	}
	for _, name := range []string{"set", "bytes", "chr", "ord"} {
		if !slices.Contains(env.MissingCore, name) {
			t.Errorf("java_noset MissingCore = %v, want %q included", env.MissingCore, name)
		}
	}

	for _, name := range []string{"rust_host", "go_host"} {
		env, ok := p.Environment(name, filekind.KindStarlark)
		if !ok {
			t.Fatalf("%s missing", name)
		}
		if len(env.MissingCore) != 0 {
			t.Errorf("%s MissingCore = %v, want empty", name, env.MissingCore)
		}
	}
}
