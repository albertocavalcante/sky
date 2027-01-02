package lsp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/albertocavalcante/sky/internal/protocol"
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

const deployTable = `[dialect]
definitions = ["deploy.pyi"]
`

// deployProject returns a server and the URI of a file of a project with a dialect file.
func deployProject(t *testing.T) (s *Server, out *syncBuffer, base, uri string) {
	t.Helper()
	t.Setenv("SKY_CONFIG", "")
	base = t.TempDir()
	writeFiles(t, base, map[string]string{
		"deploy.pyi": deployDialect,
		"sky.toml":   deployTable,
	})
	s, out = projectServer(t)
	return s, out, base, pathToURI(filepath.Join(base, "Deployfile"))
}

// dialectProjectServer returns a project server rooted at base with an empty workspace cache.
func dialectProjectServer(t *testing.T, base string) *Server {
	t.Helper()
	s, _ := projectServer(t)
	s.mu.Lock()
	s.rootURI = pathToURI(base)
	s.workspace = nil
	s.mu.Unlock()
	return s
}

func hoverAt(t *testing.T, s *Server, uri, text string, line, char int) string {
	t.Helper()
	openDoc(s, uri, text)
	params, err := json.Marshal(protocol.HoverParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position: protocol.Position{
				Line:      uint32(line),
				Character: uint32(char),
			},
		},
	})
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

func docLinks(t *testing.T, s *Server, uri string) []protocol.DocumentLink {
	t.Helper()
	params, err := json.Marshal(protocol.DocumentLinkParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
	})
	if err != nil {
		t.Fatal(err)
	}

	raw, err := s.handleDocumentLink(t.Context(), params, nil)
	if err != nil {
		t.Fatal(err)
	}
	links, _ := raw.([]protocol.DocumentLink)
	return links
}

func defLocations(t *testing.T, s *Server, uri string, line, char uint32) []protocol.Location {
	t.Helper()
	params, err := json.Marshal(protocol.DefinitionParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position: protocol.Position{
				Line:      line,
				Character: char,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	raw, err := s.handleDefinition(t.Context(), params, nil)
	if err != nil {
		t.Fatal(err)
	}
	locs, _ := raw.([]protocol.Location)
	return locs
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

func TestDefinedDialectCompletion(t *testing.T) {
	s, _, base, uri := deployProject(t)

	cases := []struct {
		text string
		want []string
	}{
		{
			text: "serv",
			want: []string{"service"},
		},
		{
			text: "en",
			want: []string{"enumerate", "env"}, // not env.path
		},
		{
			text: "env.",
			want: []string{"path", "region"},
		},
		{
			text: "env.r",
			want: []string{"region"},
		},
		{
			text: "env.path.",
			want: []string{"join", "up"},
		},
		{
			text: "env.path.up.r",
			want: []string{"region"},
		},
		{
			text: "En", // a class is not a name
			want: []string{},
		},
		{
			text: "env.nothing.",
			want: []string{},
		},
		{
			text: dedent(`
				env = 1
				x = env.r`),
			want: []string{},
		},
		{
			text: dedent(`
				env = 1
				env.path.j`),
			want: []string{},
		},
		{
			text: dedent(`
				def f(env):
				  env.r`),
			want: []string{},
		},
		{
			text: "x = le",
			want: []string{"len"},
		},
		{
			text: "x = se", // there is no set
			want: []string{"service"},
		},
		{
			text: dedent(`
				for x in []:
				  servi`),
			want: []string{"service"},
		},
	}

	for _, tc := range cases {
		got := labels(complete(t, s, uri, tc.text))
		slices.Sort(got)
		if diff := cmp.Diff(tc.want, got); diff != "" {
			t.Errorf("%q completion mismatch (-want +got):\n%s", tc.text, diff)
		}
	}

	// Another file has none of the names.
	otherURI := pathToURI(filepath.Join(base, "a.star"))
	if got := labels(complete(t, s, otherURI, "serv")); len(got) != 0 {
		t.Errorf("a.star: %q", got)
	}
}

func TestDefinedDialectHover(t *testing.T) {
	s, _, _, uri := deployProject(t)

	cases := []struct {
		text string
		line int
		char int
		want string // "" for no hover at all
	}{
		{
			text: "service()",
			line: 0,
			char: 2,
			want: "service(name: str, *, port: int = 80) -> Service",
		},
		{
			text: "x = env.region",
			line: 0,
			char: 5,
			want: "env: Env",
		},
		{
			text: "x = env.region",
			line: 0,
			char: 9,
			want: "env.region: str",
		},
		{
			text: "x = env.region",
			line: 0,
			char: 9,
			want: "Where it is.",
		},
		{
			text: "x = [env.path.join('a')]",
			line: 0,
			char: 15,
			want: "env.path.join(first, /, *parts) -> str",
		},
		{
			text: "x = env.path",
			line: 0,
			char: 9,
			want: "env.path: Path",
		},
		{
			text: "x = env.path",
			line: 0,
			char: 9,
			want: "Paths.",
		},
		{
			text: "x = env.path.up.region",
			line: 0,
			char: 17,
			want: "env.path.up.region: str",
		},
		{
			text: "len('é', env.region)",
			line: 0,
			char: 14,
			want: "env.region: str",
		},
		{
			text: "len([])",
			line: 0,
			char: 1,
			want: "Our own.",
		},
		{
			text: "sorted([])",
			line: 0,
			char: 1,
			want: "sorted(", // from core Starlark
		},
		{
			text: dedent(`
				def f(env):
				    return env.region`),
			line: 1,
			char: 17,
			want: "",
		},
		{
			text: "x = f().region",
			line: 0,
			char: 10,
			want: "",
		},
		{
			text: "x = env.unknown",
			line: 0,
			char: 10,
			want: "",
		},
		{
			text: dedent(`
				service = 1
				service`),
			line: 1,
			char: 2,
			want: "service: int = 1",
		},
	}

	for _, tc := range cases {
		got := hoverAt(t, s, uri, tc.text, tc.line, tc.char)
		unexpectedHover := tc.want == "" && got != "" && !strings.HasPrefix(got, "Local binding")
		if !strings.Contains(got, tc.want) || unexpectedHover {
			t.Errorf("%q at %d: %q, want %q", tc.text, tc.char, got, tc.want)
		}
	}

	// The description is escaped like a docstring.
	if got := hoverAt(t, s, uri, "service()", 0, 2); strings.Contains(got, "<img") {
		t.Errorf("HTML in %q", got)
	}
}

func TestDefinedDialectDiagnostics(t *testing.T) {
	s, _, _, uri := deployProject(t)
	text := dedent(`
		if env.region:
		    service('a')
		servce(env.regoin, set([]))
	`)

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
	writeFiles(t, other, map[string]string{
		"deploy.pyi": dedent(`
			dialect(name = "deploy", files = ["Deployfile"])
			other: int
		`),
		"sky.toml": deployTable,
	})
	second := pathToURI(filepath.Join(other, "Deployfile"))
	secondSrc := dedent(`
		x = other
		service`)

	for range 2 {
		if got := undefinedNames(t, s, first, "service"); len(got) != 0 {
			t.Errorf("first: %q", got)
		}
		if got := undefinedNames(t, s, second, secondSrc); len(got) != 1 {
			t.Errorf("second: %q", got)
		}
	}
}

// A change of the dialect file counts without a change of sky.toml.
func TestDefinedDialectReload(t *testing.T) {
	s, out, base, uri := deployProject(t)
	src := dedent(`
		x = service
		y = later`)
	count := func() int {
		return len(undefinedNames(t, s, uri, src))
	}

	if got := count(); got != 1 {
		t.Fatalf("at first: %d", got)
	}

	createTestFile(t, base, "deploy.pyi", dedent(`
		dialect(name = "deploy", files = ["Deployfile"])
		service: int
		later: int
	`))
	if got := count(); got != 0 {
		t.Errorf("after a change: %d", got)
	}

	createTestFile(t, base, "deploy.pyi", dedent(`
		dialect(name = "deploy")
		later = 1
	`))
	if got := count(); got != 0 {
		t.Errorf("with a mistake the last valid content does not apply: %d", got)
	}
	if got := strings.Join(messages(t, out), "\n"); !strings.Contains(got, "deploy.pyi:2:1: expected later: type") {
		t.Errorf("messages %q", got)
	}

	createTestFile(t, base, "deploy.pyi", dedent(`
		dialect(name = "deploy", files = ["Deployfile"])
	`))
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

	createTestFile(t, base, "deploy.pyi", dedent(`
		dialect(name = "deploy", files = ["Deployfile"])
		later: int
	`))
	if got := undefinedNames(t, s, uri, "later"); len(got) != 0 {
		t.Errorf("with the file: %q", got)
	}
}

// A name of the dialect replaces the core one also if it is of another kind.
func TestDefinedDialectReplacesCoreNames(t *testing.T) {
	s, _, base, uri := deployProject(t)
	createTestFile(t, base, "deploy.pyi", dedent(`
		dialect(name = "deploy", files = ["Deployfile"])
		len: int
	`))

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
	const good = `dialect(name = "deploy", files = ["BUILD"])` + "\n"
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
	writeFiles(t, base, map[string]string{
		"sky.toml": deployTable + dedent(`
			[[dialect.rules]]
			paths = ["lib"]
			use = "deploy"
		`),
		"deploy.pyi": dedent(`
			dialect(name = "deploy")
			x: Optional[str]
		`),
	})
	s, _ := projectServer(t)

	cases := []struct {
		path string
		want filekind.Kind
	}{
		{path: "BUILD", want: filekind.KindBUILD},
		{path: "lib/BUILD", want: filekind.KindStarlark},
	}

	for _, tc := range cases {
		uri := pathToURI(filepath.Join(base, filepath.FromSlash(tc.path)))
		if _, got, err := s.formatRule(uri); err != nil || got != tc.want {
			t.Errorf("%s: %q, %v", tc.path, got, err)
		}
	}
}

// The formatter gets the extension while, which is not in the Starlark spec, from the
// dialect. Without it, a file with while stays as it is.
func TestFormatWhile(t *testing.T) {
	const src = "def f(a):\n    while a:\n        a -= 1   \n"

	cases := []struct {
		syntax string
		want   string
		tabs   string
	}{
		{
			syntax: `"while"`,
			want:   strings.ReplaceAll(src, "   \n", "\n"),
			tabs:   "cleans only spaces",
		},
		{
			syntax: "",
			want:   src,
			tabs:   "changes nothing",
		},
	}

	for _, tc := range cases {
		s, _, base, uri := deployProject(t)
		stub := fmt.Sprintf("dialect(name = \"deploy\", files = [\"Deployfile\"], syntax = [%s])\n", tc.syntax)
		createTestFile(t, base, "deploy.pyi", stub)

		if got := editorFormat(t, s, uri, src); got != tc.want {
			t.Errorf("syntax [%s]: %q", tc.syntax, got)
		}

		tabbed := strings.ReplaceAll(src, "    ", "\t")
		found := s.indentationDiagnostics(uri, tabbed)
		if len(found) != 1 || !strings.Contains(found[0].Message, tc.tabs) {
			t.Errorf("syntax [%s], tabs: %+v", tc.syntax, found)
		}
	}
}

// The formatter matches the style that the dialect names.
func TestFormatStyle(t *testing.T) {
	src := dedent(`
		f(
		    **a,
		)
	`)
	lucicfgWant := dedent(`
		f(
		    **a
		)
	`)

	cases := []struct {
		style string
		want  string
	}{
		{style: `, format_style = "lucicfg"`, want: lucicfgWant},
		{style: "", want: src},
	}

	for _, tc := range cases {
		s, _, base, uri := deployProject(t)
		stub := fmt.Sprintf(`dialect(name = "deploy", files = ["Deployfile"]%s)`+"\n", tc.style)
		createTestFile(t, base, "deploy.pyi", stub)

		if got := editorFormat(t, s, uri, src); got != tc.want {
			t.Errorf("%q: %q", tc.style, got)
		}
	}
}

// The editor decides in the same order as the commands: a definition wins over project
// files such as .buckconfig and is certain, and other files still go by those.
func TestDefinedDialectAndMarkers(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	writeFiles(t, base, map[string]string{
		"deploy.pyi": dedent(`
			dialect(name = "deploy", files = ["*.bzl", "BUCK", "PACKAGE"])
			region: str
		`),
		"sky.toml":          deployTable,
		".buckconfig":       "",
		"both/.buckconfig":  "",
		"both/MODULE.bazel": "",
	})
	s, _ := projectServer(t)

	type dialectExpectation struct {
		Dialect string
		By      string
		Unsure  bool
	}

	cases := []struct {
		path    string
		dialect string
		by      string
		unsure  bool
	}{
		{path: "a.bzl", dialect: "deploy", by: "definition"},
		{path: "both/a.bzl", dialect: "deploy", by: "definition"},
		{path: "BUCK", dialect: "deploy", by: "definition"},
		{path: "PACKAGE", dialect: "deploy", by: "definition"},
		{path: "BUCK_TREE", dialect: "buck2", by: "marker"},
		{path: "BUILD", dialect: "buck2", by: "marker"},
		{path: "both/BUILD", dialect: "bazel", by: "name", unsure: true},
	}

	for _, tc := range cases {
		c := classify(s.classifier, filepath.Join(base, filepath.FromSlash(tc.path)))
		want := dialectExpectation{
			Dialect: tc.dialect,
			By:      tc.by,
			Unsure:  tc.unsure,
		}
		got := dialectExpectation{
			Dialect: c.Dialect,
			By:      c.Reason.By,
			Unsure:  c.Unsure,
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("%s classification mismatch (-want +got):\n%s", tc.path, diff)
		}
	}

	src := dedent(`
		x = region
		y = rule
	`)
	for _, name := range []string{"a.bzl", "both/a.bzl", "BUCK", "PACKAGE"} {
		uri := pathToURI(filepath.Join(base, filepath.FromSlash(name)))
		if got := undefinedNames(t, s, uri, src); len(got) != 1 || !strings.Contains(got[0], "rule") {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// Project files such as .buckconfig also count where the table gives no answer, because
// a dialect file has a mistake or the configuration is in Starlark.
func TestMarkersBesideOtherConfigs(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
	}{
		{
			name: "broken dialect file",
			files: map[string]string{
				"sky.toml": deployTable,
				"deploy.pyi": dedent(`
					dialect(name = "deploy")
					x: Optional[str]
				`),
			},
		},
		{
			name: "config.sky",
			files: map[string]string{
				"config.sky": dedent(`
					def configure():
					    return {}
				`),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SKY_CONFIG", "")
			base := t.TempDir()
			createTestFile(t, base, ".buckconfig", "")
			writeFiles(t, base, tc.files)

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

	s := dialectProjectServer(t, base)
	uri := pathToURI(filepath.Join(base, "defs.bzl"))
	openDoc(s, uri, "len([])")

	check := func(want string) {
		t.Helper()
		params := protocol.HoverParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
				Position:     protocol.Position{Character: 1},
			},
		}
		got, err := lspCall(t, s, "textDocument/hover", params)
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
		sendFileEvents(t, s, kind, path)
	}

	check("Sky assumes Bazel from the file name")

	change("MODULE.bazel", "# project")
	check("Sky chose Bazel from `MODULE.bazel`")

	change(".buckconfig", "# cell")
	check("`.buckconfig` and `MODULE.bazel` conflict")

	change("sky.toml", dedent(`
		[[dialect.rules]]
		paths = ["*.bzl"]
		use = "buck2"
	`))
	check("Sky chose Buck2 from `dialect.rules[0]`")

	change("sky.toml", "")
	check("`.buckconfig` and `MODULE.bazel` conflict")

	change("MODULE.bazel", "")
	check("Sky chose Buck2 from `.buckconfig`")

	change("sky.toml", dedent(`
		[dialect]
		default = "bazel"
	`))
	check("Sky chose Bazel from `dialect.default`")

	if got := hoverAt(t, s, uri, "attr.label_list_dict()", 0, 8); !strings.Contains(got, "Sky chose Bazel") {
		t.Errorf("missing module provenance: %q", got)
	}

	buildURI := pathToURI(filepath.Join(base, "BUILD.bazel"))
	if got := hoverAt(t, s, buildURI, "len([])", 0, 1); strings.Contains(got, "Sky chose") {
		t.Errorf("host-specific name has a note: %q", got)
	}

	shadowed := dedent(`
		len = 1
		len`)
	if got := hoverAt(t, s, uri, shadowed, 1, 1); strings.Contains(got, "Sky chose") {
		t.Errorf("local hover claims a host: %q", got)
	}
}

func TestBuiltinHoverWithoutProjectEvidence(t *testing.T) {
	base := t.TempDir()
	writeFiles(t, base, map[string]string{
		".buckconfig":  "",
		"MODULE.bazel": "",
	})
	t.Setenv("SKY_CONFIG", filepath.Join(base, "missing.toml"))
	s, _ := projectServer(t)

	defsURI := pathToURI(filepath.Join(base, "defs.bzl"))
	got := hoverAt(t, s, defsURI, "len([])", 0, 1)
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
	const load = `load("//lib.conf", "a")` + "\n"

	writeFiles(t, base, map[string]string{
		"sky.toml": dedent(`
			[dialect]
			definitions = ["app.pyi"]
		`),
		"app.pyi":               `dialect(name = "app", files = ["*.conf"], root_files = ["ROOT.conf"])`,
		"lib.conf":              "a = 1\n",
		"outer/lib.conf":        "a = 1\n",
		"outer/inner/lib.conf":  "a = 1\n",
		"outer/ROOT.conf":       "",
		"outer/inner/ROOT.conf": "",
	})
	s := dialectProjectServer(t, base)

	cases := []struct {
		from string
		want string
	}{
		{from: "main.conf", want: "lib.conf"}, // no root file: the opened folder
		{from: "outer/main.conf", want: "outer/lib.conf"},
		{from: "outer/sub/dir/main.conf", want: "outer/lib.conf"},
		{from: "outer/inner/main.conf", want: "outer/inner/lib.conf"},
		{from: "outer/inner/sub/main.conf", want: "outer/inner/lib.conf"},
	}

	for _, tc := range cases {
		relFrom := filepath.FromSlash(tc.from)
		createTestFile(t, base, relFrom, load)
		uri := pathToURI(filepath.Join(base, relFrom))
		openDoc(s, uri, load)

		links := docLinks(t, s, uri)
		target := pathToURI(filepath.Join(base, filepath.FromSlash(tc.want)))
		if len(links) != 1 || links[0].Target != target {
			t.Errorf("%s: %+v, want %s", tc.from, links, target)
		}
	}
}

// Calls of the functions in load_functions name files as load() does.
func TestDefinedDialectLoadFunctions(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	src := dedent(`
		load("sub/lib.conf", "a")
		run("//sub/lib.conf")
		b = [run("./sub/lib.conf").a, run(a), run(), run("@other//sub/lib.conf")]
		skip("//sub/lib.conf")
		x.run("//sub/lib.conf")
		def f(run):
		    run("//sub/lib.conf")
	`)
	writeFiles(t, base, map[string]string{
		"sky.toml": dedent(`
			[dialect]
			definitions = ["app.pyi"]
		`),
		"app.pyi":      `dialect(name = "app", files = ["*.conf"], load_functions = ["run"])`,
		"sub/lib.conf": "a = 1\n",
		"main.conf":    src,
	})

	s := dialectProjectServer(t, base)
	uri := pathToURI(filepath.Join(base, "main.conf"))
	target := pathToURI(filepath.Join(base, "sub", "lib.conf"))
	openDoc(s, uri, src)

	var lines []uint32
	for _, link := range docLinks(t, s, uri) {
		lines = append(lines, link.Range.Start.Line)
		if link.Target != target {
			t.Errorf("line %d: %s, want %s", link.Range.Start.Line, link.Target, target)
		}
	}
	if diff := cmp.Diff([]uint32{0, 1, 2}, lines); diff != "" {
		t.Errorf("link lines mismatch (-want +got):\n%s", diff)
	}

	// The paths still open while another line is incomplete.
	broken := pathToURI(filepath.Join(base, "broken.conf"))
	brokenSrc := src + "x = (\n"
	createTestFile(t, base, "broken.conf", brokenSrc)
	openDoc(s, broken, brokenSrc)

	defCases := []struct {
		uri   string
		line  uint32
		found bool
	}{
		{uri: uri, line: 1, found: true},
		{uri: uri, line: 3, found: false},
		{uri: uri, line: 4, found: false},
		{uri: uri, line: 6, found: false},
		{uri: broken, line: 1, found: true},
		{uri: broken, line: 3, found: false},
		{uri: broken, line: 6, found: false},
	}

	for _, tc := range defCases {
		locations := defLocations(t, s, tc.uri, tc.line, 12)
		got := len(locations) == 1 && locations[0].Uri == target
		if got != tc.found {
			t.Errorf("definition on line %d of %s: %+v, want the file: %t", tc.line, tc.uri, locations, tc.found)
		}
	}
}

func TestDefinedDialectLoadSuffix(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()

	mainContent := dedent(`
		load("common", "helper")
		load("//sub/shared", "VALUE")
		load("common.bara.sky", h = "helper")
		x = helper()
	`)
	writeFiles(t, base, map[string]string{
		"copybara.pyi": dedent(`
			dialect(
			    format = 1,
			    name = "copybara",
			    extends = "starlark",
			    files = ["copy.bara.sky", "*.bara.sky"],
			    implementation = "java",
			    load_suffix = ".bara.sky",
			    syntax = ["global_reassign", "load_binds_globally"],
			)
		`),
		"sky.toml": dedent(`
			[dialect]
			definitions = ["copybara.pyi"]
		`),
		"common.bara.sky": dedent(`
			def helper():
			    return 1
		`),
		"sub/shared.bara.sky": "VALUE = 2\n",
		"copy.bara.sky":       mainContent,
	})

	commonPath := filepath.Join(base, "common.bara.sky")
	subPath := filepath.Join(base, "sub", "shared.bara.sky")
	mainPath := filepath.Join(base, "copy.bara.sky")

	s := dialectProjectServer(t, base)
	mainURI := pathToURI(mainPath)
	openDoc(s, mainURI, mainContent)

	links := docLinks(t, s, mainURI)
	gotTargets := make([]string, 0, len(links))
	for _, link := range links {
		gotTargets = append(gotTargets, link.Target)
	}
	wantTargets := []string{
		pathToURI(commonPath),
		pathToURI(subPath),
		pathToURI(commonPath),
	}
	if diff := cmp.Diff(wantTargets, gotTargets); diff != "" {
		t.Errorf("documentLink targets mismatch (-want +got):\n%s", diff)
	}

	// Go-to-definition on helper() also resolves through load_suffix.
	locs := defLocations(t, s, mainURI, 3, 5)
	if len(locs) != 1 {
		t.Fatalf("definition = %+v, want 1 location", locs)
	}
	if locs[0].Uri != pathToURI(commonPath) {
		t.Errorf("definition URI = %q, want %q", locs[0].Uri, pathToURI(commonPath))
	}
}

// A library can have a different dialect from the file that loads it.
func TestDefinedDialectClosedLibrary(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"sky.toml": dedent(`
			[dialect]
			definitions = ["app.pyi", "lib.pyi"]
		`),
		"app.pyi":   `dialect(name = "app", files = ["*.app"])`,
		"lib.pyi":   `dialect(name = "library", files = ["*.lib"])`,
		"tools.lib": "def run(name): pass\n",
	})

	s := dialectProjectServer(t, root)
	w := s.ensureWorkspace()
	main := filepath.Join(root, "main.app")
	lib := pathToURI(filepath.Join(root, "tools.lib"))
	uri := pathToURI(main)
	src := dedent(`
		load("tools.lib", "run")
		run(|)
	`)
	openDoc(s, uri, strings.ReplaceAll(src, "|", ""))

	wantDef := func(line, col uint32, target string, row uint32) {
		t.Helper()
		locs := defLocations(t, s, uri, line, col)
		if len(locs) != 1 || locs[0].Uri != target || locs[0].Range.Start.Line != row {
			t.Errorf("definition at %d:%d = %+v, want %s line %d", line, col, locs, target, row)
		}
	}

	wantDef(0, 8, lib, 0)
	wantDef(1, 1, lib, 0)
	checkLoadedCall(t, s, main, src, "run(name)", 0)

	createTestFile(t, root, "tools.lib", dedent(`
		# moved
		def run(name): pass
	`))
	wantDef(1, 1, lib, 1)

	openDoc(s, lib, dedent(`
		# unsaved
		# edit
		def run(title): pass
	`))
	wantDef(1, 1, lib, 2)
	checkLoadedCall(t, s, main, src, "run(title)", 0)

	callLSP(t, s, "textDocument/didClose", map[string]any{
		"textDocument": map[string]any{"uri": lib},
	})
	wantDef(1, 1, lib, 1)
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
		sendFileEvents(t, s, 2, filepath.Join(root, name))
	}

	// A change in the definition file alone can withdraw the pattern.
	createTestFile(t, root, "lib.pyi", `dialect(name = "library", files = ["*.other"])`)
	changed("lib.pyi")
	wantDef(1, 1, uri, 0)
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
	wantDef(1, 1, uri, 0)

	createTestFile(t, root, "tools.lib", "def run(restored): pass\n")
	wantDef(1, 1, lib, 0)
	checkLoadedCall(t, s, main, src, "run(restored)", 0)
}

func TestDefinedDialectPendingLibrary(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"sky.toml": dedent(`
			[dialect]
			definitions = ["lib.pyi"]
		`),
		"lib.pyi":   `dialect(name = "library", files = ["*.lib"])`,
		"tools.lib": "def run(name): pass\n",
	})

	s := dialectProjectServer(t, root)
	s.ensureWorkspace()

	uri := pathToURI(filepath.Join(root, "main.star"))
	libPath := filepath.Join(root, "tools.lib")
	lib := pathToURI(libPath)
	openDoc(s, uri, dedent(`
		load("tools.lib", "run")
		run()
	`))

	methods := []struct {
		method string
		column int
	}{
		{method: "textDocument/definition", column: 1},
		{method: "textDocument/signatureHelp", column: 4},
	}

	for _, m := range methods {
		for _, event := range []string{"change", "save", "unrelated"} {
			params, err := json.Marshal(map[string]any{
				"textDocument": map[string]any{"uri": uri},
				"position":     map[string]any{"line": 1, "character": m.column},
			})
			must(t, err)

			req := &Request{
				Method: m.method,
				ID:     rawID(1),
				Params: params,
			}
			s.PrepareRequest(req)

			if event == "save" {
				openDoc(s, lib, "def run(new): pass\n")
				doc := map[string]any{"textDocument": map[string]any{"uri": lib}}
				callLSP(t, s, "textDocument/didSave", doc)
				callLSP(t, s, "textDocument/didClose", doc)
			} else {
				target := libPath
				if event == "unrelated" {
					target = filepath.Join(root, "other.lib")
				}
				sendFileEvents(t, s, 2, target)
			}

			got, err := s.Handle(t.Context(), req)
			if event == "unrelated" {
				if err != nil || got == nil {
					t.Errorf("%s after unrelated edit = %v, %v", m.method, got, err)
				}
			} else if e, ok := err.(*ResponseError); !ok || e.Code != CodeContentModified || got != nil {
				t.Errorf("%s after %s = %v, %v, want ContentModified", m.method, event, got, err)
			}
		}
	}
}
