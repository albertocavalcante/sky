package lsp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

const deployDialect = `dialect(name = "deploy", files = ["Deployfile"], syntax = ["top_level_control", "no_set"])

def service(name: str, *, port: int = 80) -> Service:
    """Start <img src=x> a service."""

def len(x): 
    """Our own."""

env: Env
class Env:
    """The machine."""
    region: str
    """Where it is."""
    path: Path
class Path:
    """Paths."""
    def join(first, /, *parts) -> str: ...
    up: Env
`

const deployTable = "[dialect]\ndefinitions = [\"deploy.pyi\"]\n"

// deployProject returns a server and the URI of a file of a project with a dialect file.
func deployProject(t *testing.T) (s *Server, out *syncBuffer, base, uri string) {
	t.Helper()
	t.Setenv("SKY_CONFIG", "")
	base = t.TempDir()
	createTestFile(t, base, "deploy.pyi", strings.ReplaceAll(deployDialect, ": \n", ":\n"))
	createTestFile(t, base, "sky.toml", deployTable)
	s, out = projectServer(t)
	return s, out, base, pathToURI(filepath.Join(base, "Deployfile"))
}

func TestDefinedDialectCompletion(t *testing.T) {
	s, _, base, uri := deployProject(t)
	for text, want := range map[string]string{
		"serv":                  "service",
		"en":                    "enumerate env", // not env.path
		"env.":                  "path region",
		"env.r":                 "region",
		"env.path.":             "join up",
		"env.path.up.r":         "region",
		"En":                    "", // a class is not a name
		"env.nothing.":          "",
		"env = 1\nx = env.r":    "",
		"env = 1\nenv.path.j":   "",
		"def f(env):\n  env.r":  "",
		"x = le":                "len",
		"x = se":                "service", // there is no set
		"for x in []:\n  servi": "service",
	} {
		want := strings.Fields(want)
		got := labels(complete(t, s, uri, text))
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
	// Another file has none of the names.
	if got := labels(complete(t, s, pathToURI(filepath.Join(base, "a.star")), "serv")); len(got) != 0 {
		t.Errorf("a.star: %q", got)
	}
}

func hoverAt(t *testing.T, s *Server, uri, text string, line, char int) string {
	t.Helper()
	openDoc(s, uri, text)
	params, err := json.Marshal(protocol.HoverParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: uri}, Position: protocol.Position{Line: uint32(line), Character: uint32(char)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.handleHover(t.Context(), params, nil)
	if err != nil {
		t.Fatal(err)
	}
	hover, ok := got.(*protocol.Hover)
	if !ok {
		return ""
	}
	return hover.Contents.Value.(protocol.MarkupContent).Value
}

func TestDefinedDialectHover(t *testing.T) {
	s, _, _, uri := deployProject(t)
	for _, tt := range []struct {
		text       string
		line, char int
		want       string // "" for no hover at all
	}{
		{"service()", 0, 2, "service(name: str, *, port: int = 80) -> Service"},
		{"x = env.region", 0, 5, "env: Env"},
		{"x = env.region", 0, 9, "env.region: str"},
		{"x = env.region", 0, 9, "Where it is."},
		{"x = [env.path.join('a')]", 0, 15, "env.path.join(first, /, *parts) -> str"},
		{"x = env.path", 0, 9, "env.path: Path"},
		{"x = env.path", 0, 9, "Paths."},
		{"x = env.path.up.region", 0, 17, "env.path.up.region: str"},
		{"len('é', env.region)", 0, 14, "env.region: str"},
		{"len([])", 0, 1, "Our own."},
		{"sorted([])", 0, 1, "sorted("}, // from core Starlark
		{"def f(env):\n    return env.region", 1, 17, ""},
		{"x = f().region", 0, 10, ""},
		{"x = env.unknown", 0, 10, ""},
		{"service = 1\nservice", 1, 2, "service: int = 1"},
	} {
		got := hoverAt(t, s, uri, tt.text, tt.line, tt.char)
		if !strings.Contains(got, tt.want) || tt.want == "" && got != "" && !strings.HasPrefix(got, "Local binding") {
			t.Errorf("%q at %d: %q, want %q", tt.text, tt.char, got, tt.want)
		}
	}
	// The description is escaped like a docstring.
	if got := hoverAt(t, s, uri, "service()", 0, 2); strings.Contains(got, "<img") {
		t.Errorf("HTML in %q", got)
	}
}

func undefinedNames(t *testing.T, s *Server, uri, text string) []string {
	t.Helper()
	var found []string
	for _, d := range s.computeDiagnostics(t.Context(), uri, text) {
		if d.Code.Value == "undefined" {
			found = append(found, d.Message)
		}
	}
	return found
}

func TestDefinedDialectDiagnostics(t *testing.T) {
	s, _, _, uri := deployProject(t)
	text := "if env.region:\n    service('a')\nservce(env.regoin, set([]))\n"
	got := strings.Join(undefinedNames(t, s, uri, text), "\n")
	for _, want := range []string{"servce", "env.regoin", "undefined: set"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %q", want, got)
		}
	}
	if strings.Count(got, "undefined") != 3 {
		t.Errorf("got %q", got)
	}
}

// Two projects can use one name for different dialects.
func TestDefinedDialectsOfTwoProjects(t *testing.T) {
	s, _, _, first := deployProject(t)
	other := t.TempDir()
	createTestFile(t, other, "deploy.pyi", "dialect(name = \"deploy\", files = [\"Deployfile\"])\nother: int\n")
	createTestFile(t, other, "sky.toml", deployTable)
	second := pathToURI(filepath.Join(other, "Deployfile"))
	for range 2 {
		if got := undefinedNames(t, s, first, "service"); len(got) != 0 {
			t.Errorf("first: %q", got)
		}
		if got := undefinedNames(t, s, second, "x = other\nservice"); len(got) != 1 {
			t.Errorf("second: %q", got)
		}
	}
}

// A change of the dialect file counts without a change of sky.toml.
func TestDefinedDialectReload(t *testing.T) {
	s, out, base, uri := deployProject(t)
	count := func() int { return len(undefinedNames(t, s, uri, "x = service\ny = later")) }
	if got := count(); got != 1 {
		t.Fatalf("at first: %d", got)
	}
	createTestFile(t, base, "deploy.pyi", "dialect(name = \"deploy\", files = [\"Deployfile\"])\nservice: int\nlater: int\n")
	if got := count(); got != 0 {
		t.Errorf("after a change: %d", got)
	}
	createTestFile(t, base, "deploy.pyi", "dialect(name = \"deploy\")\nlater = 1\n")
	if got := count(); got != 0 {
		t.Errorf("with a mistake the last valid content does not apply: %d", got)
	}
	if got := strings.Join(messages(t, out), "\n"); !strings.Contains(got, "deploy.pyi:2:1: expected later: type") {
		t.Errorf("messages %q", got)
	}
	createTestFile(t, base, "deploy.pyi", "dialect(name = \"deploy\", files = [\"Deployfile\"])\n")
	if got := count(); got != 2 {
		t.Errorf("after the repair: %d", got)
	}
}

// A dialect file that is missing at first is found when it appears.
func TestDefinedDialectMissing(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "sky.toml", deployTable)
	s, out := projectServer(t)
	uri := pathToURI(filepath.Join(base, "Deployfile"))
	if got := undefinedNames(t, s, uri, "later"); len(got) != 1 {
		t.Errorf("without the file: %q", got)
	}
	if got := strings.Join(messages(t, out), "\n"); !strings.Contains(got, "deploy.pyi") {
		t.Errorf("messages %q", got)
	}
	createTestFile(t, base, "deploy.pyi", "dialect(name = \"deploy\", files = [\"Deployfile\"])\nlater: int\n")
	if got := undefinedNames(t, s, uri, "later"); len(got) != 0 {
		t.Errorf("with the file: %q", got)
	}
}

// A name of the dialect replaces the core one also if it is of another kind.
func TestDefinedDialectReplacesCoreNames(t *testing.T) {
	s, _, base, uri := deployProject(t)
	createTestFile(t, base, "deploy.pyi", "dialect(name = \"deploy\", files = [\"Deployfile\"])\nlen: int\n")
	s.computeDiagnostics(t.Context(), uri, "") // reads the file again
	if sig := s.getBuiltinSignature("len", uri); sig != nil {
		t.Errorf("signature of the core function: %+v", sig)
	}
	if sig := s.getBuiltinSignature("sorted", uri); sig == nil {
		t.Error("no signature for sorted")
	}
}

// A dialect file that cannot be read can say that a file is not one of Bazel, so the
// editor must not sort it. The last valid content of the file applies, if there was any.
func TestFormatWithUnreadDialectFile(t *testing.T) {
	const good = "dialect(name = \"deploy\", files = [\"BUILD\"])\n"
	t.Setenv("SKY_CONFIG", "")
	for _, broken := range []string{"x", ""} { // the second file is missing
		base := t.TempDir()
		createTestFile(t, base, "sky.toml", deployTable)
		if broken != "" {
			createTestFile(t, base, "deploy.pyi", broken)
		}
		s, _ := projectServer(t)
		uri := pathToURI(filepath.Join(base, "BUILD"))
		if got := editorFormat(t, s, uri, dialectBuildSource); got != dialectBuildSource {
			t.Errorf("%q: formatted as\n%s", broken, got)
		}
		// A long message loses its end, so this comes before the error with its paths.
		problem := s.dialects.lookup(base).problem
		if before, _, ok := strings.Cut(problem, "formats no files"); !ok || strings.Count(before, base) != 1 {
			t.Errorf("%q: %s", broken, problem)
		}
		for _, content := range []string{good, "x = 1"} {
			createTestFile(t, base, "deploy.pyi", content)
			if _, kind, err := s.formatRule(uri); err != nil || kind != filekind.KindStarlark {
				t.Errorf("%q after %q: %q, %v", content, broken, kind, err)
			}
		}
	}
}

// Formatting does not need the names, so a mistake in them does not stop it.
func TestFormatWithBrokenDialectFile(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "sky.toml", deployTable+"[[dialect.rules]]\npaths = [\"lib\"]\nuse = \"deploy\"\n")
	createTestFile(t, base, "deploy.pyi", "dialect(name = \"deploy\")\nx: Optional[str]\n")
	s, _ := projectServer(t)
	for name, want := range map[string]filekind.Kind{"BUILD": filekind.KindBUILD, "lib/BUILD": filekind.KindStarlark} {
		if _, got, err := s.formatRule(pathToURI(filepath.Join(base, filepath.FromSlash(name)))); err != nil || got != want {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}

// The formatter gets the extension while, which is not in the Starlark spec, from the
// dialect. Without it, a file with while stays as it is.
func TestFormatWhile(t *testing.T) {
	const src = "def f(a):\n    while a:\n        a -= 1   \n"
	for _, tc := range []struct{ syntax, want, tabs string }{
		{"\"while\"", strings.ReplaceAll(src, "   \n", "\n"), "cleans only spaces"},
		{"", src, "changes nothing"},
	} {
		s, _, base, uri := deployProject(t)
		createTestFile(t, base, "deploy.pyi", "dialect(name = \"deploy\", files = [\"Deployfile\"], syntax = ["+tc.syntax+"])\n")
		if got := editorFormat(t, s, uri, src); got != tc.want {
			t.Errorf("syntax [%s]: %q", tc.syntax, got)
		}
		found := s.indentationDiagnostics(uri, strings.ReplaceAll(src, "    ", "\t"))
		if len(found) != 1 || !strings.Contains(found[0].Message, tc.tabs) {
			t.Errorf("syntax [%s], tabs: %+v", tc.syntax, found)
		}
	}
}

// The formatter matches the style that the dialect names.
func TestFormatStyle(t *testing.T) {
	const src, want = "f(\n    **a,\n)\n", "f(\n    **a\n)\n"
	for style, want := range map[string]string{", format_style = \"lucicfg\"": want, "": src} {
		s, _, base, uri := deployProject(t)
		createTestFile(t, base, "deploy.pyi", "dialect(name = \"deploy\", files = [\"Deployfile\"]"+style+")\n")
		if got := editorFormat(t, s, uri, src); got != want {
			t.Errorf("%q: %q", style, got)
		}
	}
}

// The editor decides in the same order as the commands: a definition wins over project
// files such as .buckconfig and is certain, and other files still go by those.
func TestDefinedDialectAndMarkers(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	for name, text := range map[string]string{
		"deploy.pyi": "dialect(name = \"deploy\", files = [\"*.bzl\", \"BUCK\", \"PACKAGE\"])\nregion: str\n", "sky.toml": deployTable,
		".buckconfig": "", "both/.buckconfig": "", "both/MODULE.bazel": "",
	} {
		createTestFile(t, base, name, text)
	}
	s, _ := projectServer(t)
	for name, want := range map[string]classifier.Classification{
		"a.bzl":      {Dialect: "deploy", Reason: classifier.Reason{By: "definition"}},
		"both/a.bzl": {Dialect: "deploy", Reason: classifier.Reason{By: "definition"}},
		"BUCK":       {Dialect: "deploy", Reason: classifier.Reason{By: "definition"}},
		"PACKAGE":    {Dialect: "deploy", Reason: classifier.Reason{By: "definition"}},
		"BUCK_TREE":  {Dialect: "buck2", Reason: classifier.Reason{By: "marker"}},
		"BUILD":      {Dialect: "buck2", Reason: classifier.Reason{By: "marker"}},
		"both/BUILD": {Dialect: "bazel", Reason: classifier.Reason{By: "name"}, Unsure: true},
	} {
		got := classify(s.classifier, filepath.Join(base, filepath.FromSlash(name)))
		if got.Dialect != want.Dialect || got.Reason.By != want.Reason.By || got.Unsure != want.Unsure {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
	for _, name := range []string{"a.bzl", "both/a.bzl", "BUCK", "PACKAGE"} {
		if got := undefinedNames(t, s, pathToURI(filepath.Join(base, filepath.FromSlash(name))), "x = region\ny = rule\n"); len(got) != 1 || !strings.Contains(got[0], "rule") {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// Project files such as .buckconfig also count where the table gives no answer, because
// a dialect file has a mistake or the configuration is in Starlark.
func TestMarkersBesideOtherConfigs(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"broken dialect file": {"sky.toml": deployTable, "deploy.pyi": "dialect(name = \"deploy\")\nx: Optional[str]\n"},
		"config.sky":          {"config.sky": "def configure():\n    return {}\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("SKY_CONFIG", "")
			base := t.TempDir()
			createTestFile(t, base, ".buckconfig", "")
			for file, text := range files {
				createTestFile(t, base, file, text)
			}
			s, _ := projectServer(t)
			path := filepath.Join(base, "BUILD")
			if _, got, err := s.formatRule(pathToURI(path)); err != nil || got != filekind.KindBUCK {
				t.Errorf("formatted as %q, %v", got, err)
			}
			if got := classify(s.classifier, path); got.Dialect != "buck2" || got.Reason.By != "marker" {
				t.Errorf("classified as %+v", got)
			}
		})
	}
}

func TestBuiltinHoverExplainsDialect(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, ".git", "")
	s, _ := projectServer(t)
	s.rootURI = pathToURI(base)
	uri := pathToURI(filepath.Join(base, "defs.bzl"))
	openDoc(s, uri, "len([])")
	check := func(want string) {
		t.Helper()
		got, err := lspCall(t, s, "textDocument/hover", protocol.HoverParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri}, Position: protocol.Position{Character: 1},
		}})
		h, ok := got.(*protocol.Hover)
		if err != nil || !ok || h == nil {
			t.Fatalf("hover = %v, %v", got, err)
		}
		content, ok := h.Contents.Value.(protocol.MarkupContent)
		if !ok {
			t.Fatalf("expected Markdown, got %T", h.Contents.Value)
		}
		text := content.Value
		if !strings.Contains(text, want) || strings.Contains(text, base) {
			t.Errorf("hover = %q, want %q and no absolute path", text, want)
		}
	}
	change := func(name, contents string) {
		t.Helper()
		path := filepath.Join(base, name)
		kind := 1
		if contents == "" {
			kind = 3
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		} else {
			createTestFile(t, base, name, contents)
		}
		if _, err := lspCall(t, s, "workspace/didChangeWatchedFiles", map[string]any{
			"changes": []map[string]any{{"uri": pathToURI(path), "type": kind}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	check("Sky assumes Bazel from the file name")
	change("MODULE.bazel", "# project")
	check("Sky chose Bazel from `MODULE.bazel`")
	change(".buckconfig", "# cell")
	check("`.buckconfig` and `MODULE.bazel` conflict")
	change("sky.toml", "[[dialect.rules]]\npaths = [\"*.bzl\"]\nuse = \"buck2\"\n")
	check("Sky chose Buck2 from `dialect.rules[0]`")
	change("sky.toml", "")
	check("`.buckconfig` and `MODULE.bazel` conflict")
	change("MODULE.bazel", "")
	check("Sky chose Buck2 from `.buckconfig`")
	change("sky.toml", "[dialect]\ndefault = \"bazel\"\n")
	check("Sky chose Bazel from `dialect.default`")
	if got := hoverAt(t, s, uri, "attr.label_list_dict()", 0, 8); !strings.Contains(got, "Sky chose Bazel") {
		t.Errorf("missing module provenance: %q", got)
	}
	if got := hoverAt(t, s, pathToURI(filepath.Join(base, "BUILD.bazel")), "len([])", 0, 1); strings.Contains(got, "Sky chose") {
		t.Errorf("host-specific name has a note: %q", got)
	}
	if got := hoverAt(t, s, uri, "len = 1\nlen", 1, 1); strings.Contains(got, "Sky chose") {
		t.Errorf("local hover claims a host: %q", got)
	}
}

func TestBuiltinHoverWithoutProjectEvidence(t *testing.T) {
	base := t.TempDir()
	createTestFile(t, base, ".buckconfig", "")
	createTestFile(t, base, "MODULE.bazel", "")
	t.Setenv("SKY_CONFIG", filepath.Join(base, "missing.toml"))
	s, _ := projectServer(t)
	got := hoverAt(t, s, pathToURI(filepath.Join(base, "defs.bzl")), "len([])", 0, 1)
	if !strings.Contains(got, "Check the dialect configuration") || !strings.Contains(got, "`.buckconfig` and `MODULE.bazel` conflict") {
		t.Errorf("hover = %q, want both configuration and marker warnings", got)
	}
	got = hoverAt(t, s, "untitled:defs.bzl", "len([])", 0, 1)
	if !strings.Contains(got, "cannot check project markers") || strings.Contains(got, ".buckconfig") {
		t.Errorf("untitled hover = %q, want unavailable project markers", got)
	}
}

// A label is relative to the nearest root file and not to the opened folder, also if
// projects are nested.
func TestDefinedDialectRootFiles(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	const load = "load(\"//lib.conf\", \"a\")\n"
	createTestFile(t, base, "sky.toml", "[dialect]\ndefinitions = [\"app.pyi\"]\n")
	createTestFile(t, base, "app.pyi", `dialect(name = "app", files = ["*.conf"], root_files = ["ROOT.conf"])`)
	for _, dir := range []string{"", "outer", "outer/inner"} {
		createTestFile(t, base, filepath.Join(filepath.FromSlash(dir), "lib.conf"), "a = 1\n")
	}
	createTestFile(t, base, filepath.Join("outer", "ROOT.conf"), "")
	createTestFile(t, base, filepath.Join("outer", "inner", "ROOT.conf"), "")

	s, _ := projectServer(t)
	s.mu.Lock()
	s.rootURI = pathToURI(base)
	s.workspace = nil
	s.mu.Unlock()
	for from, want := range map[string]string{
		"main.conf":                 "lib.conf", // no root file: the opened folder
		"outer/main.conf":           "outer/lib.conf",
		"outer/sub/dir/main.conf":   "outer/lib.conf",
		"outer/inner/main.conf":     "outer/inner/lib.conf",
		"outer/inner/sub/main.conf": "outer/inner/lib.conf",
	} {
		createTestFile(t, base, filepath.FromSlash(from), load)
		uri := pathToURI(filepath.Join(base, filepath.FromSlash(from)))
		openDoc(s, uri, load)
		params, err := json.Marshal(protocol.DocumentLinkParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := s.handleDocumentLink(t.Context(), params, nil)
		if err != nil {
			t.Fatal(err)
		}
		links, _ := raw.([]protocol.DocumentLink)
		if target := pathToURI(filepath.Join(base, filepath.FromSlash(want))); len(links) != 1 || links[0].Target != target {
			t.Errorf("%s: %+v, want %s", from, links, target)
		}
	}
}

// Calls of the functions in load_functions name files as load() does.
func TestDefinedDialectLoadFunctions(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "sky.toml", "[dialect]\ndefinitions = [\"app.pyi\"]\n")
	createTestFile(t, base, "app.pyi", `dialect(name = "app", files = ["*.conf"], load_functions = ["run"])`)
	createTestFile(t, base, filepath.Join("sub", "lib.conf"), "a = 1\n")
	const src = `load("sub/lib.conf", "a")
run("//sub/lib.conf")
b = [run("./sub/lib.conf").a, run(a), run(), run("@other//sub/lib.conf")]
skip("//sub/lib.conf")
x.run("//sub/lib.conf")
def f(run):
    run("//sub/lib.conf")
`
	createTestFile(t, base, "main.conf", src)
	s, _ := projectServer(t)
	s.mu.Lock()
	s.rootURI = pathToURI(base)
	s.workspace = nil
	s.mu.Unlock()
	uri := pathToURI(filepath.Join(base, "main.conf"))
	target := pathToURI(filepath.Join(base, "sub", "lib.conf"))
	openDoc(s, uri, src)

	params, err := json.Marshal(protocol.DocumentLinkParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := s.handleDocumentLink(t.Context(), params, nil)
	if err != nil {
		t.Fatal(err)
	}
	var lines []uint32
	links, _ := raw.([]protocol.DocumentLink)
	for _, link := range links {
		lines = append(lines, link.Range.Start.Line)
		if link.Target != target {
			t.Errorf("line %d: %s, want %s", link.Range.Start.Line, link.Target, target)
		}
	}
	if !slices.Equal(lines, []uint32{0, 1, 2}) {
		t.Errorf("links on the lines %v, want 0, 1 and 2", lines)
	}

	// The paths still open while another line is incomplete.
	broken := pathToURI(filepath.Join(base, "broken.conf"))
	createTestFile(t, base, "broken.conf", src+"x = (\n")
	openDoc(s, broken, src+"x = (\n")
	for _, tc := range []struct {
		uri   string
		line  uint32
		found bool
	}{{uri, 1, true}, {uri, 3, false}, {uri, 4, false}, {uri, 6, false}, {broken, 1, true}, {broken, 3, false}, {broken, 6, false}} {
		params, err := json.Marshal(protocol.DefinitionParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: tc.uri},
			Position:     protocol.Position{Line: tc.line, Character: 12},
		}})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := s.handleDefinition(t.Context(), params, nil)
		if err != nil {
			t.Fatal(err)
		}
		locations, _ := raw.([]protocol.Location)
		if got := len(locations) == 1 && locations[0].Uri == target; got != tc.found {
			t.Errorf("definition on line %d of %s: %+v, want the file: %t", tc.line, tc.uri, raw, tc.found)
		}
	}
}

func TestDefinedDialectLoadSuffix(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	copybaraStub := `dialect(
    format = 1,
    name = "copybara",
    extends = "starlark",
    files = ["copy.bara.sky", "*.bara.sky"],
    implementation = "java",
    load_suffix = ".bara.sky",
    syntax = ["global_reassign", "load_binds_globally"],
)
`
	createTestFile(t, base, "copybara.pyi", copybaraStub)
	createTestFile(t, base, "sky.toml", "[dialect]\ndefinitions = [\"copybara.pyi\"]\n")
	commonPath := filepath.Join(base, "common.bara.sky")
	createTestFile(t, base, "common.bara.sky", "def helper():\n    return 1\n")
	subPath := filepath.Join(base, "sub", "shared.bara.sky")
	createTestFile(t, base, filepath.Join("sub", "shared.bara.sky"), "VALUE = 2\n")
	mainPath := filepath.Join(base, "copy.bara.sky")
	mainContent := strings.Join([]string{
		`load("common", "helper")`,
		`load("//sub/shared", "VALUE")`,
		`load("common.bara.sky", h = "helper")`,
		`x = helper()`,
	}, "\n") + "\n"
	createTestFile(t, base, "copy.bara.sky", mainContent)

	s, _ := projectServer(t)
	s.mu.Lock()
	s.rootURI = pathToURI(base)
	s.workspace = nil
	s.mu.Unlock()

	mainURI := pathToURI(mainPath)
	openDoc(s, mainURI, mainContent)

	params, err := json.Marshal(protocol.DocumentLinkParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: mainURI},
	})
	if err != nil {
		t.Fatal(err)
	}
	rawLinks, err := s.handleDocumentLink(t.Context(), params, nil)
	if err != nil {
		t.Fatal(err)
	}
	links, ok := rawLinks.([]protocol.DocumentLink)
	if !ok {
		t.Fatalf("expected []protocol.DocumentLink, got %T", rawLinks)
	}
	wantTargets := []string{
		pathToURI(commonPath),
		pathToURI(subPath),
		pathToURI(commonPath),
	}
	if len(links) != len(wantTargets) {
		t.Fatalf("got %d links (%+v), want %d", len(links), links, len(wantTargets))
	}
	for i, want := range wantTargets {
		if links[i].Target != want {
			t.Errorf("link[%d].Target = %q, want %q", i, links[i].Target, want)
		}
	}

	// Go-to-definition on helper() also resolves through load_suffix.
	defParams, err := json.Marshal(protocol.DefinitionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: mainURI},
			Position:     protocol.Position{Line: 3, Character: 5},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rawDef, err := s.handleDefinition(t.Context(), defParams, nil)
	if err != nil {
		t.Fatal(err)
	}
	locs, ok := rawDef.([]protocol.Location)
	if !ok || len(locs) != 1 {
		t.Fatalf("definition = %T (%v), want 1 []protocol.Location", rawDef, rawDef)
	}
	if locs[0].Uri != pathToURI(commonPath) {
		t.Errorf("definition URI = %q, want %q", locs[0].Uri, pathToURI(commonPath))
	}
}

// A library can have a different dialect from the file that loads it.
func TestDefinedDialectClosedLibrary(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	root := t.TempDir()
	createTestFile(t, root, "sky.toml", "[dialect]\ndefinitions = [\"app.pyi\", \"lib.pyi\"]\n")
	createTestFile(t, root, "app.pyi", `dialect(name = "app", files = ["*.app"])`)
	createTestFile(t, root, "lib.pyi", `dialect(name = "library", files = ["*.lib"])`)
	createTestFile(t, root, "tools.lib", "def run(name): pass\n")
	s, _ := projectServer(t)
	s.rootURI = pathToURI(root)
	w := s.ensureWorkspace()
	main := filepath.Join(root, "main.app")
	lib := pathToURI(filepath.Join(root, "tools.lib"))
	uri := pathToURI(main)
	const src = "load(\"tools.lib\", \"run\")\nrun(|)\n"
	openDoc(s, uri, strings.ReplaceAll(src, "|", ""))

	want := func(line, col int, target string, row uint32) {
		t.Helper()
		got := callLSP(t, s, "textDocument/definition", map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": line, "character": col},
		})
		locs, ok := got.([]protocol.Location)
		if !ok || len(locs) != 1 || locs[0].Uri != target || locs[0].Range.Start.Line != row {
			t.Errorf("definition at %d:%d = %+v, want %s line %d", line, col, got, target, row)
		}
	}
	want(0, 8, lib, 0)
	want(1, 1, lib, 0)
	checkLoadedCall(t, s, main, src, "run(name)", 0)
	createTestFile(t, root, "tools.lib", "# moved\ndef run(name): pass\n")
	want(1, 1, lib, 1)
	openDoc(s, lib, "# unsaved\n# edit\ndef run(title): pass\n")
	want(1, 1, lib, 2)
	checkLoadedCall(t, s, main, src, "run(title)", 0)
	callLSP(t, s, "textDocument/didClose", map[string]any{"textDocument": map[string]any{"uri": lib}})
	want(1, 1, lib, 1)
	checkLoadedCall(t, s, main, src, "run(name)", 0)

	for _, path := range []string{
		filepath.Join(root, ".hidden", "tools.lib"),
		filepath.Join(root, "notes.txt"),
		filepath.Join(t.TempDir(), "tools.lib"),
	} {
		if w.loadable(path) {
			t.Errorf("unexpected source %s", path)
		}
	}

	if got := w.Search("run"); len(got) != 0 {
		t.Errorf("explicit load populated workspace symbols: %v", got)
	}
	changed := func(name string) {
		t.Helper()
		callLSP(t, s, "workspace/didChangeWatchedFiles", map[string]any{
			"changes": []map[string]any{{"uri": pathToURI(filepath.Join(root, name)), "type": 2}},
		})
	}
	// A change in the definition file alone can withdraw the pattern.
	createTestFile(t, root, "lib.pyi", `dialect(name = "library", files = ["*.other"])`)
	changed("lib.pyi")
	want(1, 1, uri, 0)
	if got := w.Search("run"); len(got) != 0 {
		t.Errorf("symbols after withdrawing pattern: %v", got)
	}
	checkLoadedCall(t, s, main, src, "", 0)

	createTestFile(t, root, "tools.lib", "def other(): pass\n")
	changed("tools.lib")
	createTestFile(t, root, "lib.pyi", `dialect(name = "library", files = ["*.lib"])`)
	changed("lib.pyi")
	if got := w.Search("run"); len(got) != 0 {
		t.Errorf("stale symbols after restoring pattern: %v", got)
	}
	want(1, 1, uri, 0)
	createTestFile(t, root, "tools.lib", "def run(restored): pass\n")
	want(1, 1, lib, 0)
	checkLoadedCall(t, s, main, src, "run(restored)", 0)
}

func TestDefinedDialectPendingLibrary(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	root := t.TempDir()
	createTestFile(t, root, "sky.toml", "[dialect]\ndefinitions = [\"lib.pyi\"]\n")
	createTestFile(t, root, "lib.pyi", `dialect(name = "library", files = ["*.lib"])`)
	createTestFile(t, root, "tools.lib", "def run(name): pass\n")
	s, _ := projectServer(t)
	s.rootURI = pathToURI(root)
	s.ensureWorkspace()
	uri := pathToURI(filepath.Join(root, "main.star"))
	lib := pathToURI(filepath.Join(root, "tools.lib"))
	openDoc(s, uri, "load(\"tools.lib\", \"run\")\nrun()\n")

	for method, column := range map[string]int{"textDocument/definition": 1, "textDocument/signatureHelp": 4} {
		for _, event := range []string{"change", "save", "unrelated"} {
			params, err := json.Marshal(map[string]any{
				"textDocument": map[string]any{"uri": uri},
				"position":     map[string]any{"line": 1, "character": column},
			})
			must(t, err)
			req := &Request{Method: method, ID: rawID(1), Params: params}
			s.PrepareRequest(req)
			if event == "save" {
				openDoc(s, lib, "def run(new): pass\n")
				doc := map[string]any{"textDocument": map[string]any{"uri": lib}}
				callLSP(t, s, "textDocument/didSave", doc)
				callLSP(t, s, "textDocument/didClose", doc)
			} else {
				target := lib
				if event == "unrelated" {
					target = pathToURI(filepath.Join(root, "other.lib"))
				}
				callLSP(t, s, "workspace/didChangeWatchedFiles", map[string]any{
					"changes": []map[string]any{{"uri": target, "type": 2}},
				})
			}
			got, err := s.Handle(t.Context(), req)
			if event == "unrelated" {
				if err != nil || got == nil {
					t.Errorf("%s after unrelated edit = %v, %v", method, got, err)
				}
			} else if e, ok := err.(*ResponseError); !ok || e.Code != CodeContentModified || got != nil {
				t.Errorf("%s after %s = %v, %v, want ContentModified", method, event, got, err)
			}
		}
	}
}
