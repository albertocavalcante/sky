package lsp

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bazelbuild/buildtools/build"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/dialects"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func newBundledServer() *Server {
	return NewServerWithDialect(nil, classifier.NewDefaultClassifier(), dialects.NewProvider())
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
	if !seen.Load() || len(s.ensureWorkspace().Search("dish")) != 1 {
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
	seen := map[string]bool{}
	cls := classifier.ClassifierFunc(func(path string) (classifier.Classification, error) {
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
