package lsp

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/dialects"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

const nestedMacro = "def my_macro(name):\n    print(name)\n"

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		createTestFile(t, root, name, content)
	}
}

func bundledServer(root string) *Server {
	s := NewServerWithDialect(nil, classifier.NewDefaultClassifier(), dialects.NewProvider())
	s.initialized = true
	s.rootURI = pathToURI(root)
	return s
}

func linkTargets(t *testing.T, s *Server, path, content string) []string {
	t.Helper()
	uri := pathToURI(path)
	openDoc(s, uri, content)
	params, err := json.Marshal(protocol.DocumentLinkParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Handle(t.Context(), &Request{Method: "textDocument/documentLink", ID: rawID(1), Params: params})
	if err != nil {
		t.Fatal(err)
	}
	var targets []string
	for _, link := range got.([]protocol.DocumentLink) {
		targets = append(targets, uriToPath(link.Target))
	}
	return targets
}

// renameParameter renames the parameter of the macro on the first line.
func renameParameter(t *testing.T, s *Server, path, content string) (any, error) {
	t.Helper()
	uri := pathToURI(path)
	openDoc(s, uri, content)
	params, err := json.Marshal(protocol.RenameParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
		Position:     protocol.Position{Character: uint32(strings.Index(content, "(") + 1)}, NewName: "label",
	})
	if err != nil {
		t.Fatal(err)
	}
	return s.Handle(t.Context(), &Request{Method: "textDocument/rename", ID: rawID(1), Params: params})
}

func TestNestedRepositoryNavigation(t *testing.T) {
	for _, marker := range []string{"MODULE.bazel", "REPO.bazel", "WORKSPACE", "WORKSPACE.bazel"} {
		for _, prefix := range []string{"", "@", "@@"} {
			t.Run(marker+prefix, func(t *testing.T) {
				root := t.TempDir()
				build := "load(\"" + prefix + "//:defs.bzl\", \"my_macro\")\nmy_macro(name = \"x\")\n"
				writeFiles(t, root, map[string]string{
					"MODULE.bazel": "", "BUILD.bazel": "", "defs.bzl": "def outer_thing():\n    pass\ndef my_macro():\n    pass\n",
					"examples/" + marker: "", "examples/defs.bzl": nestedMacro, "examples/pkg/BUILD.bazel": build,
				})
				s := bundledServer(root)
				s.buildWorkspaceIndexSync()
				want := filepath.Join(root, "examples", "defs.bzl")
				from := filepath.Join(root, "examples", "pkg", "BUILD.bazel")
				if got := linkTargets(t, s, from, build); len(got) != 1 || got[0] != want {
					t.Errorf("links = %v, want %s", got, want)
				}
				params, err := json.Marshal(protocol.DefinitionParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
					TextDocument: protocol.TextDocumentIdentifier{Uri: pathToURI(from)}, Position: protocol.Position{Line: 1, Character: 1},
				}})
				if err != nil {
					t.Fatal(err)
				}
				got, err := s.Handle(t.Context(), &Request{Method: "textDocument/definition", ID: rawID(2), Params: params})
				loc, ok := got.([]protocol.Location)
				if err != nil || !ok || len(loc) != 1 || uriToPath(loc[0].Uri) != want {
					t.Errorf("definition = %v, %v; want %s", got, err, want)
				}
			})
		}
	}
}

func TestNoLinkToAnotherRepository(t *testing.T) {
	for file, module := range map[string]string{
		"Tiltfile":        "ext://restart_process",
		"app/BUCK":        "prelude//:rules.bzl",
		"app/a.star":      "ext://x",
		"app/BUILD.bazel": "@r//:x.bzl",
	} {
		root := t.TempDir()
		content := "load(\"" + module + "\", \"x\")\n"
		if got := linkTargets(t, bundledServer(root), filepath.Join(root, file), content); len(got) != 0 {
			t.Errorf("%s: %s links to %v", file, module, got)
		}
	}
}

// The definition of a name from another repository is the name in the load.
func TestDefinitionFromAnotherRepository(t *testing.T) {
	for _, module := range []string{"@r//:x.bzl", "ext://x", "cell//p:x.bzl"} {
		root := t.TempDir()
		s := bundledServer(root)
		s.buildWorkspaceIndexSync()
		uri := pathToURI(filepath.Join(root, "Tiltfile"))
		openDoc(s, uri, "load(\""+module+"\", \"f\")\nf()\n")
		params, err := json.Marshal(protocol.DefinitionParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Line: 1},
		}})
		if err != nil {
			t.Fatal(err)
		}

		got, err := s.Handle(t.Context(), &Request{
			Method: "textDocument/definition",
			ID:     rawID(1),
			Params: params,
		})
		loc, ok := got.([]protocol.Location)
		if err != nil || !ok || len(loc) != 1 || loc[0].Uri != uri || loc[0].Range.Start.Line != 0 {
			t.Errorf("%s: definition = %v, %v; want the load", module, got, err)
		}
	}
}

func TestRepositoryRootBoundaries(t *testing.T) {
	load := "load(\"//:defs.bzl\", \"x\")\n"
	t.Run("directory named like a marker", func(t *testing.T) {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{"defs.bzl": "", "sub/WORKSPACE/x.bzl": ""})
		got := linkTargets(t, bundledServer(root), filepath.Join(root, "sub", "BUILD"), load)
		if want := filepath.Join(root, "defs.bzl"); len(got) != 1 || got[0] != want {
			t.Errorf("links = %v, want %s", got, want)
		}
	})
	t.Run("opened below the repository root", func(t *testing.T) {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{"MODULE.bazel": "", "defs.bzl": "", "pkg/defs.bzl": ""})
		s := bundledServer(filepath.Join(root, "pkg"))
		// The first label is outside the opened folder, the second inside.
		got := linkTargets(t, s, filepath.Join(root, "pkg", "BUILD"), load+"load(\"//pkg:defs.bzl\", \"y\")\n")
		if want := filepath.Join(root, "pkg", "defs.bzl"); len(got) != 1 || got[0] != want {
			t.Errorf("links = %v, want only %s", got, want)
		}
	})
	t.Run("unrelated marker above the opened folder", func(t *testing.T) {
		home := t.TempDir()
		root := filepath.Join(home, "project")
		writeFiles(t, home, map[string]string{"WORKSPACE": "", "project/a/defs.bzl": ""})
		got := linkTargets(t, bundledServer(root), filepath.Join(root, "BUILD"),
			"load(\"//a:defs.bzl\", \"x\")\nload(\"//a:missing.bzl\", \"y\")\n")
		if want := filepath.Join(root, "a", "defs.bzl"); len(got) != 1 || got[0] != want {
			t.Errorf("links = %v, want only %s", got, want)
		}
	})
	t.Run("package lookup stops at the nested root", func(t *testing.T) {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{"BUILD": "", "defs.bzl": "", "sub/MODULE.bazel": "", "sub/defs.bzl": ""})
		got := linkTargets(t, bundledServer(root), filepath.Join(root, "sub", "a.bzl"), "load(\":defs.bzl\", \"x\")\n")
		if want := filepath.Join(root, "sub", "defs.bzl"); len(got) != 1 || got[0] != want {
			t.Errorf("links = %v, want %s", got, want)
		}
	})
}

// What ":" means depends on the host of the file: Buck2 looks beside the file, and Bazel
// in the package.
func TestPackageDirectoryComesFromTheDialect(t *testing.T) {
	files := map[string]string{
		"BUILD.bazel":      "",
		"defs.bzl":         "x = 'root'\n",
		"pkg/BUCK":         "",
		"pkg/defs.bzl":     "x = 'pkg'\n",
		"pkg/sub/defs.bzl": "x = 'sub'\n",
	}
	const load = "load(\":defs.bzl\", \"x\")\n"
	for _, tc := range []struct {
		name, extra, file, want string
	}{
		{"BUCK", "", "pkg/BUCK", "pkg/defs.bzl"},
		{"BUCK in a Buck2 project", ".buckconfig", "pkg/BUCK", "pkg/defs.bzl"},
		{"BUCK without its own file", "", "other/BUCK", "other/defs.bzl"},
		{"BUILD.bazel", "pkg/BUILD.bazel", "pkg/BUILD.bazel", "pkg/defs.bzl"},
		{"below a Bazel package", "pkg/BUILD.bazel", "pkg/sub/a.bzl", "pkg/defs.bzl"},
		{"BUCK is no Bazel package", "", "pkg/sub/a.bzl", "defs.bzl"},
		{"plain Starlark", "", "pkg/sub/a.star", "defs.bzl"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFiles(t, root, files)
			if tc.extra != "" {
				createTestFile(t, root, tc.extra, "")
			}
			s := bundledServer(root)
			from := filepath.Join(root, filepath.FromSlash(tc.file))
			want := filepath.Join(root, filepath.FromSlash(tc.want))
			if got := linkTargets(t, s, from, load); len(got) != 1 || got[0] != want {
				t.Errorf("links = %v, want %s", got, want)
			}
		})
	}
}

// packagedProvider is a synthetic host whose packages have a file "pkg.cfg".
type packagedProvider struct{ builtins.Provider }

func (packagedProvider) PackageFiles(string) []string { return []string{"pkg.cfg"} }

func TestPackageFilesComeFromTheProvider(t *testing.T) {
	custom := classifier.ClassifierFunc(func(string) (classifier.Classification, error) {
		return classifier.Classification{Dialect: "custom", FileKind: filekind.KindStarlark}, nil
	})
	for _, tc := range []struct {
		name, want string
		server     *Server
	}{
		{"synthetic host", "a", NewServerWithDialect(nil, custom, packagedProvider{NewDefaultProvider()})},
		{"host without the capability", "a/b", NewServerWithDialect(nil, custom, NewDefaultProvider())},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFiles(t, root, map[string]string{
				"a/pkg.cfg":    "",
				"a/b/BUILD":    "",
				"a/b/c/x.star": "",
			})
			tc.server.initialized = true
			tc.server.rootURI = pathToURI(root)
			got := linkTargets(t, tc.server, filepath.Join(root, "a", "b", "c", "a.star"), "load(\":defs.star\", \"x\")\n")
			if want := filepath.Join(root, filepath.FromSlash(tc.want), "defs.star"); len(got) != 1 || got[0] != want {
				t.Errorf("links = %v, want %s", got, want)
			}
		})
	}
}

func TestDefinitionInBuck2Package(t *testing.T) {
	root := t.TempDir()
	const build = "load(\":defs.bzl\", \"x\")\nprint(x)\n"
	writeFiles(t, root, map[string]string{
		"BUILD.bazel":  "",
		"defs.bzl":     "x = 'root'\n",
		"pkg/BUCK":     build,
		"pkg/defs.bzl": "x = 'pkg'\n",
	})
	s := bundledServer(root)
	s.buildWorkspaceIndexSync()
	uri := pathToURI(filepath.Join(root, "pkg", "BUCK"))
	openDoc(s, uri, build)
	params, err := json.Marshal(protocol.DefinitionParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
		Position: protocol.Position{
			Line:      1,
			Character: 6,
		},
	}})
	if err != nil {
		t.Fatal(err)
	}

	got, err := s.Handle(t.Context(), &Request{
		Method: "textDocument/definition",
		ID:     rawID(1),
		Params: params,
	})
	loc, ok := got.([]protocol.Location)
	if want := filepath.Join(root, "pkg", "defs.bzl"); err != nil || !ok || len(loc) != 1 || uriToPath(loc[0].Uri) != want {
		t.Errorf("definition = %v, %v; want %s", got, err, want)
	}
}

// markedProvider is a synthetic host whose repositories are marked by project.cfg.
type markedProvider struct{ builtins.Provider }

func (markedProvider) RepositoryMarkers(dialect string) []string {
	if dialect == "custom" {
		return []string{"project.cfg"}
	}
	return nil
}

func TestRepositoryMarkersComeFromTheDialect(t *testing.T) {
	custom := classifier.ClassifierFunc(func(string) (classifier.Classification, error) {
		return classifier.Classification{Dialect: "custom", FileKind: filekind.KindStarlark}, nil
	})
	for _, tc := range []struct {
		name, want string
		server     *Server
		file       string
	}{
		{"synthetic host", "custom", NewServerWithDialect(nil, custom, markedProvider{NewDefaultProvider()}), "a.star"},
		{"host without the capability", "", NewServerWithDialect(nil, custom, NewDefaultProvider()), "a.star"},
		{"plain server", "", NewServer(nil), "BUILD"},
		{"nil provider", "", NewServerWithProvider(nil, nil), "BUILD"},
		{"plain file in the bundled server", "", NewServerWithDialect(nil, classifier.NewDefaultClassifier(), dialects.NewProvider()), "a.star"},
		{"Buck2 file in the bundled server", "", NewServerWithDialect(nil, classifier.NewDefaultClassifier(), dialects.NewProvider()), "BUCK"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFiles(t, root, map[string]string{"custom/project.cfg": "", "custom/bazel/MODULE.bazel": ""})
			tc.server.initialized = true
			tc.server.rootURI = pathToURI(root)
			got := linkTargets(t, tc.server, filepath.Join(root, "custom", "bazel", tc.file), "load(\"//:defs.bzl\", \"x\")\n")
			if want := filepath.Join(root, tc.want, "defs.bzl"); len(got) != 1 || got[0] != want {
				t.Errorf("links = %v, want %s", got, want)
			}
		})
	}
}

func TestRenameNestedRepository(t *testing.T) {
	call := "load(\"//:defs.bzl\", \"my_macro\")\nmy_macro(name = \"x\")\n"
	outer := "def outer_thing():\n    pass\n"
	for _, tc := range []struct {
		name, target string
		files        map[string]string
		unsaved      string // marker open in the editor but not on disk
		importer     string // empty when the rename is safe
	}{
		{
			name: "caller in the nested repository", target: "examples/defs.bzl", importer: "examples/BUILD.bazel",
			files: map[string]string{"defs.bzl": outer, "examples/MODULE.bazel": "", "examples/BUILD.bazel": call},
		},
		{
			// Built from the outer directory, // may mean the outer root.
			name: "outer macro and nested caller", target: "defs.bzl", importer: "examples/BUILD.bazel",
			files: map[string]string{"examples/MODULE.bazel": "", "examples/defs.bzl": outer, "examples/BUILD.bazel": call},
		},
		{
			name: "caller below an intermediate root", target: "a/defs.bzl", importer: "a/b/BUILD.bazel",
			files: map[string]string{"a/REPO.bazel": "", "a/b/WORKSPACE": "", "a/b/defs.bzl": outer, "a/b/BUILD.bazel": call},
		},
		{
			name: "caller of another dialect", target: "examples/defs.bzl", importer: "examples/script.star",
			files: map[string]string{"defs.bzl": outer, "examples/MODULE.bazel": "", "examples/script.star": call},
		},
		{
			name: "unsaved marker", target: "examples/defs.bzl", unsaved: "examples/MODULE.bazel", importer: "examples/BUILD.bazel",
			files: map[string]string{"defs.bzl": outer, "examples/BUILD.bazel": call},
		},
		{
			name: "package label under an outer package", target: "examples/defs.bzl", importer: "examples/use.bzl",
			files: map[string]string{
				"BUILD": "", "defs.bzl": outer, "examples/MODULE.bazel": "",
				"examples/use.bzl": "load(\":defs.bzl\", \"my_macro\")\n",
			},
		},
		{
			// No marker describes a Buck2 cell, so nothing tells the server
			// where the nested root is.
			name: "caller in a nested Buck2 cell", target: "cell/defs.bzl", importer: "cell/app/BUCK",
			files: map[string]string{"defs.bzl": outer, "cell/.buckconfig": "", "cell/app/BUCK": call},
		},
		{
			// @// names the main repository, which need not be above the importer.
			name: "main repository label outside the nested module", target: "examples/defs.bzl", importer: "lib.bzl",
			files: map[string]string{
				"defs.bzl": nestedMacro, "examples/MODULE.bazel": "",
				"lib.bzl": "load(\"@//:defs.bzl\", \"my_macro\")\n",
			},
		},
		{
			name: "canonical main repository label in a sibling module", target: "a/sub/defs.bzl", importer: "b/lib.bzl",
			files: map[string]string{
				"a/MODULE.bazel": "", "b/MODULE.bazel": "", "b/sub/defs.bzl": nestedMacro,
				"b/lib.bzl": "load(\"@@//sub:defs.bzl\", \"my_macro\")\n",
			},
		},
		{
			name: "build file overlay for another directory", target: "vendored/defs.bzl", importer: "third_party/x.BUILD",
			files: map[string]string{"defs.bzl": nestedMacro, "third_party/x.BUILD": call},
		},
		{
			name: "label path that only ends like the file name", target: "examples/my_defs.bzl",
			files: map[string]string{"defs.bzl": nestedMacro, "lib.bzl": "load(\"//:defs.bzl\", \"my_macro\")\n"},
		},
		{
			name: "caller spelled in another case", target: "examples/defs.bzl", importer: "examples/BUILD.bazel",
			files: map[string]string{
				"Defs.bzl": outer, "examples/MODULE.bazel": "",
				"examples/BUILD.bazel": "load(\"//:Defs.bzl\", \"my_macro\")\n",
			},
		},
		{
			name: "unrelated macro of the same name", target: "examples/defs.bzl",
			files: map[string]string{
				"examples/MODULE.bazel": "", "examples/other.bzl": nestedMacro,
				"examples/BUILD.bazel": "load(\"//:other.bzl\", \"my_macro\")\n",
			},
		},
		{
			name: "unrelated nested load", target: "examples/defs.bzl",
			files: map[string]string{
				"defs.bzl": outer, "examples/MODULE.bazel": "", "examples/other.bzl": outer,
				"examples/BUILD.bazel": "load(\"//:other.bzl\", \"outer_thing\")\n",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tc.files["MODULE.bazel"] = "module(name = \"outer\")\n"
			tc.files[tc.target] = nestedMacro
			writeFiles(t, root, tc.files)
			s := bundledServer(root)
			s.buildWorkspaceIndexSync()
			if tc.unsaved != "" {
				openDoc(s, pathToURI(filepath.Join(root, filepath.FromSlash(tc.unsaved))), "")
			}
			got, err := renameParameter(t, s, filepath.Join(root, filepath.FromSlash(tc.target)), nestedMacro)
			if tc.importer == "" {
				if err != nil || got == nil {
					t.Fatalf("safe rename refused: %v, %v", got, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("rename accepted with a caller in %s: %+v", tc.importer, got)
			}
			if want := filepath.Join(root, filepath.FromSlash(tc.importer)); !strings.Contains(err.Error(), want) {
				t.Errorf("error %q does not name %s", err, want)
			}
		})
	}
}

func TestRenameBelowTheRepositoryRoot(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"MODULE.bazel": "", "BUILD": "load(\"//pkg:defs.bzl\", \"my_macro\")\nmy_macro(name = \"x\")\n",
		"pkg/defs.bzl": nestedMacro, "pkg/o.bzl": "def other():\n    pass\n", "pkg/BUILD": "load(\"//pkg:o.bzl\", \"other\")\n",
	})
	got, err := renameParameter(t, bundledServer(filepath.Join(root, "pkg")), filepath.Join(root, "pkg", "defs.bzl"), nestedMacro)
	if err == nil {
		t.Fatalf("rename accepted with a caller above the opened folder: %+v", got)
	}
	if want := "open " + root + " "; !strings.Contains(err.Error(), want) {
		t.Errorf("error %q does not contain %q", err, want)
	}
}
