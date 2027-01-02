package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/dialects"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

type blockingScanLog struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (w *blockingScanLog) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "workspace scan complete") {
		w.once.Do(func() { close(w.entered) })
		<-w.release
	}
	return len(p), nil
}

// tokenizeDocument tokenizes content as the document at uri.
func (s *Server) tokenizeDocument(uri, content string, overlapping bool) []SemanticToken {
	return s.tokenizeSnapshot(&Document{URI: uri, Content: content}, overlapping)
}

func TestStopBackgroundJoinsScan(t *testing.T) {
	w := &blockingScanLog{entered: make(chan struct{}), release: make(chan struct{})}
	s := NewServerWithDialectAndLogger(nil, nil, nil, log.New(w, "", 0))
	s.rootURI = pathToURI(t.TempDir())
	if _, err := s.handleInitialized(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-w.entered:
	case <-time.After(5 * time.Second):
		close(w.release)
		t.Fatal("scan did not reach logger")
	}
	done := make(chan struct{})
	go func() { s.StopBackground(); close(done) }()
	select {
	case <-done:
		close(w.release)
		t.Fatal("returned before scan finished")
	case <-time.After(50 * time.Millisecond):
	}
	close(w.release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("did not join finished scan")
	}
}

func TestInjectedLoggerCoversSemanticAndConnection(t *testing.T) {
	var output bytes.Buffer
	logger := log.New(&output, "", 0)
	server := NewServerWithDialectAndLogger(nil, nil, nil, logger)
	server.tokenizeDocument("file:///bad.star", "def f(:\n", false)
	if !strings.Contains(output.String(), "semantic tokenize parse error") {
		t.Fatalf("missing semantic log: %q", output.String())
	}
	output.Reset()
	conn := NewConnWithLogger(nil, HandlerFunc(func(context.Context, *Request) (any, error) { panic("boom") }), logger)
	_, _ = conn.safeHandle(context.Background(), &Request{Method: "test"})
	if !strings.Contains(output.String(), "panic handling test: boom") {
		t.Fatalf("missing connection log: %q", output.String())
	}
}

func newBundledServer() *Server {
	return NewServerWithDialect(nil, classifier.NewDefaultClassifier(), dialects.NewProvider())
}

func TestBazelWrapperPrivateImplementationRename(t *testing.T) {
	for _, tc := range []struct {
		name, prefix, constructor, suffix string
		accept                            bool
	}{
		{"builtin rule", "", "rule(implementation = _impl)", "", true},
		{"shadowed rule", "rule = make_factory()\n", "rule(implementation = _impl)", "", false},
		{"unknown factory", "", "make_factory(implementation = _impl)", "", false},
		{"initializer callback", "", "rule(implementation = _impl, initializer = _impl)", "", false},
		{"exported alias", "", "rule(implementation = _impl)", "public = _impl\n", false},
		{"rebound rule object", "", "rule(implementation = _impl)", "_rule = other\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newBundledServer()
			uri := "file:///wrapper.bzl"
			code := tc.prefix + "def _impl(ctx):\n    return ctx\n_rule = " + tc.constructor + "\ndef macro(name, **kwargs):\n    _rule(name = name, **kwargs)\n" + tc.suffix
			openDoc(s, uri, code)
			line := uint32(strings.Count(tc.prefix, "\n"))
			params, _ := json.Marshal(protocol.RenameParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}, Position: protocol.Position{Line: line, Character: 11}, NewName: "context"})
			result, err := s.handleRename(context.Background(), params)
			if tc.accept {
				if err != nil || result == nil {
					t.Fatalf("rename = %v, %v", result, err)
				}
			} else if err == nil {
				t.Fatalf("expected conservative refusal, got %v", result)
			}
		})
	}
}

func TestGetDialectAndKind_Star(t *testing.T) {
	server := newBundledServer()

	tests := []struct {
		uri      string
		wantDial string
		wantKind string
	}{
		{"file:///test.star", "starlark", "starlark"},
		{"file:///workspace/BUILD", "bazel", "BUILD"},
		{"file:///workspace/BUILD.bazel", "bazel", "BUILD"},
	}

	for _, tt := range tests {
		t.Run(tt.uri, func(t *testing.T) {
			dialect, kind := server.getDialectAndKind(string(tt.uri))
			t.Logf("Uri: %s -> dialect=%s, kind=%s", tt.uri, dialect, kind)
			if string(kind) != tt.wantKind {
				t.Errorf("kind = %q, want %q", kind, tt.wantKind)
			}
			if dialect != tt.wantDial {
				t.Errorf("dialect = %q, want %q", dialect, tt.wantDial)
			}
		})
	}
}

// TestNewServer_InitializesDefaultProvider verifies that NewServer
// initializes a default builtins provider automatically.
func TestNewServer_InitializesDefaultProvider(t *testing.T) {
	server := NewServer(nil)
	if server == nil {
		t.Fatal("NewServer returned nil")
	}

	// The server should have a builtins provider
	if server.builtins == nil {
		t.Fatal("Server.builtins should not be nil - NewServer should create a default provider")
	}
}

func TestNewDefaultProvider_ReturnsBuiltins(t *testing.T) {
	provider := NewDefaultProvider()
	if provider == nil {
		t.Fatal("NewDefaultProvider returned nil")
	}

	// Try to get starlark builtins (use filekind.Kind)
	builtins, err := provider.Builtins("starlark", filekind.KindStarlark)
	if err != nil {
		t.Fatalf("Builtins error: %v", err)
	}

	t.Logf("Got %d functions, %d types, %d globals",
		len(builtins.Functions), len(builtins.Types), len(builtins.Globals))

	if len(builtins.Functions) == 0 {
		t.Error("Expected functions from provider")
	}

	// Check for print
	foundPrint := false
	for _, fn := range builtins.Functions {
		if fn.Name == "print" {
			foundPrint = true
			break
		}
	}
	if !foundPrint {
		t.Error("Expected print function in builtins")
	}
}

func TestPlainServerIgnoresHostFilenames(t *testing.T) {
	s := NewServer(nil)
	for _, uri := range []string{"file:///BUILD", "file:///BUCK", "file:///main.bzl", "file:///main.star"} {
		if dialect, kind := s.getDialectAndKind(uri); dialect != "starlark" || kind != filekind.KindStarlark {
			t.Errorf("%s classified as %s/%s, want plain Starlark", uri, dialect, kind)
		}
		if got := s.getBuiltinHover("len", uri); got == "" {
			t.Errorf("%s lost core documentation", uri)
		}
		if got := s.getBuiltinHover("filegroup", uri); got != "" {
			t.Errorf("%s unexpectedly documents filegroup", uri)
		}
	}
}

func TestInjectedDialectPerDocument(t *testing.T) {
	cls := classifier.ClassifierFunc(func(path string) (classifier.Classification, error) {
		if filepath.Base(path) == "My Recipe.star" {
			return classifier.Classification{Dialect: "recipe", FileKind: "menu"}, nil
		}
		return classifier.Classification{}, errors.New("unknown file")
	})
	provider := builtins.ProviderFunc(func(dialect string, kind filekind.Kind) (builtins.Builtins, error) {
		return builtins.Builtins{Functions: []builtins.Signature{
			{Name: "serve", Doc: dialect + "/" + string(kind)},
		}}, nil
	})
	s := NewServerWithDialect(nil, cls, provider)
	const recipe = "file:///workspace/My%20Recipe.star"
	for _, uri := range []string{recipe, "file:///workspace/BUILD", recipe} {
		want := "starlark/starlark"
		if uri == recipe {
			want = "recipe/menu"
		}
		if got := s.getBuiltinHover("serve", uri); !strings.Contains(got, want) {
			t.Errorf("hover for %s = %q, want %q", uri, got, want)
		}
	}
}

func TestInjectedClassifierReachesWorkspace(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "defs.star")
	var seen atomic.Bool
	cls := classifier.ClassifierFunc(func(file string) (classifier.Classification, error) {
		if file == path {
			seen.Store(true)
		}
		return classifier.Classification{Dialect: "recipe", FileKind: "menu"}, nil
	})
	s := NewServerWithDialect(nil, cls, nil)
	s.rootURI = pathToURI(root)
	s.indexSavedDocument(pathToURI(path), "dish = 1")
	if seen.Load() {
		t.Fatal("saved symbols were parsed before a workspace query")
	}
	results := s.ensureWorkspace().Search("dish")
	if !seen.Load() || len(results) != 1 || results[0].Name != "dish" || results[0].Location.Uri != pathToURI(path) {
		t.Fatal("workspace did not classify and index the saved file")
	}
}

func TestDefaultProviderOnlyServesCore(t *testing.T) {
	p := NewDefaultProvider()
	if got := p.SupportedDialects(); len(got) != 1 || got[0] != "starlark" {
		t.Errorf("unexpected dialects: %v", got)
	}
	if _, err := p.Builtins("starlark", filekind.KindSkyI); err == nil {
		t.Error("plain provider accepted a non-core file kind")
	}
	if _, err := p.Builtins("bazel", filekind.KindBUILD); err == nil {
		t.Error("plain provider accepted host metadata")
	}
}

func TestInjectedClassificationAcrossRequests(t *testing.T) {
	root := t.TempDir()
	main := filepath.Join(root, "main.star")
	target := filepath.Join(root, "defs.star")
	// References are searched in several files at the same time.
	var mu sync.Mutex
	seen := map[string]bool{}
	cls := classifier.ClassifierFunc(func(path string) (classifier.Classification, error) {
		mu.Lock()
		defer mu.Unlock()
		seen[path] = true
		return classifier.Classification{Dialect: "recipe", FileKind: filekind.KindBUILD}, nil
	})
	s := NewServerWithDialect(nil, cls, nil)
	s.rootURI = pathToURI(root)
	s.ensureWorkspace()
	openDoc(s, pathToURI(main), "load('defs.star', 'dish')\nx = dish\ndef cook(food):\n    return food\ny = cook(1)\n")
	openDoc(s, pathToURI(target), "dish = 42\n")
	tree, err := parseDefinitionFile(s.classifier, main, "x = 1")
	if err != nil || tree.Type != build.TypeBuild {
		t.Fatalf("classifier did not select the requested parser: %v, %v", tree, err)
	}

	for _, tc := range []struct {
		method          string
		line, character uint32
	}{
		{"documentSymbol", 0, 0},
		{"references", 1, 5},
		{"signatureHelp", 4, 9},
		{"definition", 1, 5},
	} {
		t.Run(tc.method, func(t *testing.T) {
			clear(seen)
			params, err := json.Marshal(protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{Uri: pathToURI(main)},
				Position:     protocol.Position{Line: tc.line, Character: tc.character},
			})
			if err != nil {
				t.Fatal(err)
			}
			req := &Request{Method: "textDocument/" + tc.method, ID: rawID(1), Params: params}
			s.PrepareRequest(req)
			result, err := s.Handle(t.Context(), req)
			if err != nil || result == nil || !seen[main] {
				t.Fatalf("result %v, error %v, classified %v", result, err, seen)
			}
			if tc.method == "definition" {
				loc, ok := result.([]protocol.Location)
				if !seen[target] || !ok || len(loc) != 1 || loc[0].Uri != pathToURI(target) {
					t.Errorf("expected classified open target, got %v, classified %v", result, seen)
				}
			}
		})
	}
}

func TestCustomProviderClassification(t *testing.T) {
	const uri = "file:///workspace/BUILD"
	provider := builtins.ProviderFunc(func(dialect string, kind filekind.Kind) (builtins.Builtins, error) {
		if dialect == "bazel" && kind == filekind.KindBUILD {
			return builtins.Builtins{Functions: []builtins.Signature{{Name: "custom_rule"}}}, nil
		}
		return builtins.Builtins{}, nil
	})
	plain := NewServerWithProvider(nil, provider)
	bundled := NewServerWithDialect(nil, classifier.NewDefaultClassifier(), provider)
	if plain.getBuiltinHover("custom_rule", uri) != "" || bundled.getBuiltinHover("custom_rule", uri) == "" {
		t.Error("custom provider should receive host classification only when explicitly configured")
	}
}

type failedWithHoverFallback struct{}

func (failedWithHoverFallback) Builtins(string, filekind.Kind) (builtins.Builtins, error) {
	return builtins.Builtins{}, errors.New("missing")
}
func (failedWithHoverFallback) SupportedDialects() []string { return nil }
func (failedWithHoverFallback) HoverFallback(_ string, _ filekind.Kind, name string) builtins.Builtins {
	return builtins.Builtins{Functions: []builtins.Signature{{Name: name, Doc: "fallback docs"}}}
}
func TestHoverFallbackAfterProviderError(t *testing.T) {
	server := NewServerWithProvider(nil, failedWithHoverFallback{})
	if got := server.getBuiltinHover("x", "file:///test.star"); !strings.Contains(got, "fallback docs") {
		t.Errorf("got %q", got)
	}
}

func TestBuck2CoreHover(t *testing.T) {
	s := newBundledServer()
	if got := s.getBuiltinHover("len", "file:///tools.bxl"); !strings.Contains(got, "length") {
		t.Errorf("missing Buck2 core hover: %q", got)
	}
}

func TestDiagnosticsDialectEnvironment(t *testing.T) {
	server := newBundledServer()
	for _, tc := range []struct {
		path, source, code string
		severity           checker.Severity
	}{
		{"/ws/BUILD.bazel", `cc_library(name = "x")`, "", 0},
		{"/ws/MODULE.bazel", `module(name = "x")`, "", 0},
		{"/ws/WORKSPACE", `workspace(name = "x")`, "", 0},
		{"/ws/REPO.bazel", `repo()`, "", 0},
		{"/ws/defs.bzl", `x = rule(implementation = None)`, "", 0},
		{"/ws/BUILD.bazel", `cc_libary(name = "x")`, "unknown-name", checker.SeverityWarning},
		{"/ws/plain.star", `cc_library(name = "x")`, "undefined", checker.SeverityError},
		// The plain file comes first, so a cached plain checker must not serve
		// the test file.
		{"/ws/helpers.star", `assert.eq(1, 1)`, "undefined", checker.SeverityError},
		{"/ws/o_test.star", `assert.eq(1, 1)`, "", 0},
		{"/ws/conftest.star", `assert.eq(1, 1)`, "", 0},
		{"/ws/config.sky", `x = getenv("CI", host_os)`, "", 0},
		{"/ws/other.sky", `x = getenv("CI")`, "undefined", checker.SeverityError},
	} {
		t.Run(tc.path+tc.code, func(t *testing.T) {
			diagnostics, err := server.checkerFor(tc.path).CheckFile(tc.path, []byte(tc.source))
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range diagnostics {
				if d.Code == "undefined" || d.Code == "unknown-name" {
					if d.Code != tc.code || d.Severity != tc.severity {
						t.Errorf("unexpected %+v", d)
					}
					return
				}
			}
			if tc.code != "" {
				t.Errorf("missing %s: %+v", tc.code, diagnostics)
			}
		})
	}
}

func TestDiagnosticsProviderWithoutEnvironment(t *testing.T) {
	server := NewServerWithProvider(nil, &mockProvider{})
	diagnostics, err := server.checkerFor("/ws/BUILD.bazel").CheckFile("/ws/BUILD.bazel", []byte(`cc_library(name = "x")`))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diagnostics {
		if d.Code == "undefined" && d.Severity == checker.SeverityError {
			return
		}
	}
	t.Fatalf("expected generic undefined error: %+v", diagnostics)
}

func TestDiagnosticsCheckerCacheConcurrent(t *testing.T) {
	server := newBundledServer()
	var wg sync.WaitGroup
	results := make([]*checker.Checker, 32)
	for i := range results {
		wg.Add(1)
		go func() { defer wg.Done(); results[i] = server.checkerFor("/ws/BUILD.bazel") }()
	}
	wg.Wait()
	for _, got := range results {
		if got != results[0] {
			t.Fatal("same environment returned different cached checkers")
		}
	}
	if server.checkerFor("/ws/MODULE.bazel") == results[0] {
		t.Fatal("distinct kinds share a checker")
	}
}

func TestPublishedDiagnosticsUseDialectEnvironment(t *testing.T) {
	for _, tc := range []struct{ uri, source, code string }{
		{"file:///ws/BUILD.bazel", `cc_library(name = "x")`, ""},
		{"file:///ws/BUILD.bazel", `cc_libary(name = "x")`, "unknown-name"},
		{"file:///ws/MODULE.bazel", `module(name = "x")`, ""},
		{"file:///ws/plain.star", `cc_library(name = "x")`, "undefined"},
		{"file:///ws/BUILD.bazel", "def f():\n    pass\n", "rejected-syntax"},
		{"file:///ws/plain.star", "def f():\n    pass\n", ""},
	} {
		t.Run(tc.uri+tc.code, func(t *testing.T) {
			server, out := publishRecorder(t)
			server.classifier = classifier.NewDefaultClassifier()
			server.builtins = dialects.NewProvider()
			server.publishDiagnostics(context.Background(), tc.uri, tc.source)
			messages := decodeResponses(t, out.String())
			if len(messages) != 1 {
				t.Fatalf("messages = %v", messages)
			}
			var params protocol.PublishDiagnosticsParams
			if err := json.Unmarshal(messages[0]["params"], &params); err != nil {
				t.Fatal(err)
			}
			found := ""
			for _, diag := range params.Diagnostics {
				if diag.Source == "skycheck" {
					if code, ok := diag.Code.Value.(string); ok && (code == "undefined" || code == "unknown-name" || code == "rejected-syntax") {
						found = code
					}
				}
			}
			if found != tc.code {
				t.Errorf("got %q, want %q: %+v", found, tc.code, params.Diagnostics)
			}
		})
	}
}

// The diagnostic linter must honor the host classifier, not just filename.
func TestLintUsesInjectedDialect(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "BUILD")
	src := "java_library(name = \"a\", srcs = [\"A.java\"])\n"
	for _, tc := range []struct {
		name, dialect string
		want          bool
	}{{"bazel", "bazel", true}, {"buck2", "buck2", false}, {"generic", "starlark", false}} {
		t.Run(tc.name, func(t *testing.T) {
			cls := classifier.ClassifierFunc(func(string) (classifier.Classification, error) {
				return classifier.Classification{Dialect: tc.dialect, FileKind: filekind.KindBUILD}, nil
			})
			s := NewServerWithDialect(nil, cls, nil)
			s.rootURI = pathToURI(root)
			findings, err := s.lintBuffer(path, src)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, f := range findings {
				if f.Rule == "native-java-library" {
					found = true
				}
			}
			if found != tc.want {
				t.Fatalf("native warning=%v, want %v: %+v", found, tc.want, findings)
			}
		})
	}
}

type testProjectProvider struct{ builtins.Provider }

func (p testProjectProvider) ForProject(root string) builtins.Provider {
	return builtins.ProviderFunc(func(string, filekind.Kind) (builtins.Builtins, error) {
		return builtins.Builtins{Functions: []builtins.Signature{{Name: "custom", Doc: filepath.Base(root)}}}, nil
	})
}

func TestProjectProviderUsesSelectedRoot(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "MODULE.bazel", "")
	createTestFile(t, base, "sub/.buckconfig", "")
	createTestFile(t, base, "sub/sky.toml", "[dialect]\ndefault = \"bazel\"\n")
	s, _ := projectServer(t)
	s.builtins = testProjectProvider{builtins.ProviderFunc(func(string, filekind.Kind) (builtins.Builtins, error) {
		return builtins.Builtins{}, nil
	})}
	for path, want := range map[string]bool{"lib/x.bzl": true, "sub/x.bzl": false, "lib/x.star": false} {
		got := hoverAt(t, s, pathToURI(filepath.Join(base, path)), "custom()", 0, 1)
		if strings.Contains(got, filepath.Base(base)) != want {
			t.Errorf("%s: got %q, want project provider %v", path, got, want)
		}
	}
}
