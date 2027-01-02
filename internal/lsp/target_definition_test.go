package lsp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
)

func targetRequest(t *testing.T, s *Server, file, text string) protocol.DefinitionParams {
	t.Helper()
	uri := pathToURI(file)
	openDoc(s, uri, text)
	return mappedPosition(uri, 0)
}

func checkTarget(t *testing.T, s *Server, p protocol.DefinitionParams, want string, start, end protocol.Position) {
	t.Helper()
	result, err := lspCall(t, s, "textDocument/definition", p)
	if err != nil {
		t.Fatal(err)
	}
	if want == "" {
		if result != nil {
			t.Errorf("unexpected destination %+v", result)
		}
		return
	}
	loc, ok := result.([]protocol.Location)
	if !ok || len(loc) != 1 || loc[0].Uri != pathToURI(want) || loc[0].Range.Start != start || loc[0].Range.End != end {
		t.Errorf("got %+v, want %s at %+v to %+v", result, want, start, end)
	}
}

func TestTargetDefinition(t *testing.T) {
	s, root := mappedProject(t)
	const call = "emit(name = \"thing\")\n"
	writeFiles(t, root, map[string]string{
		"tools/sub/BUCK":     "# tools\n" + call,
		"tools/sub/thing":    call,
		"vendor/.buckconfig": "[buildfile]\nname = CUSTOM,TARGETS,BUCK\n",
		"vendor/sub/TARGETS": "\n\n" + call,
		"vendor/sub/BUCK":    call,
	})
	const src = "x = \"lib//sub:thing\"\n"
	for _, tc := range []struct {
		file, dest string
		line       uint32
	}{
		{"case/rule.bzl", "tools/sub/BUCK", 1},
		{"app/BUCK", "vendor/sub/TARGETS", 2},
		{"case/BUCK", "tools/sub/BUCK", 1},
	} {
		p := targetRequest(t, s, filepath.Join(root, tc.file), src)
		checkTarget(t, s, p, filepath.Join(root, tc.dest), protocol.Position{Line: tc.line}, protocol.Position{Line: tc.line, Character: uint32(len(call) - 1)})
	}
	caller := filepath.Join(root, "case/BUCK")
	target := filepath.Join(root, "tools/sub/BUCK")
	p := targetRequest(t, s, caller, strings.Replace(src, "thing", "ghost", 1))
	checkTarget(t, s, p, target, protocol.Position{}, protocol.Position{})
	p = targetRequest(t, s, caller, src)
	openDoc(s, pathToURI(target), "\n\n"+call)
	checkTarget(t, s, p, target, protocol.Position{Line: 2}, protocol.Position{Line: 2, Character: uint32(len(call) - 1)})
	for _, content := range []string{call + call, "emit(\n"} {
		openDoc(s, pathToURI(target), content)
		checkTarget(t, s, p, "", protocol.Position{}, protocol.Position{})
	}
}

func TestTargetDefinitionBoundaries(t *testing.T) {
	s, root := mappedProject(t)
	const call = "emit(name = \"thing\")\n"
	createTestFile(t, root, "tools/sub/BUCK", call)
	outside := t.TempDir()
	createTestFile(t, outside, "BUCK", call)
	if os.Symlink(outside, filepath.Join(root, "tools", "escape")) == nil {
		openDoc(s, pathToURI(filepath.Join(root, "tools/escape/BUCK")), call)
	}
	for _, tc := range []struct{ file, label string }{
		{"other/rule.bzl", "lib//sub:thing"}, {"case/tool.star", "lib//sub:thing"},
		{"case/BUCK", "unknown//sub:thing"},
		{"case/BUCK", "lib//escape:thing"},
		{"case/BUCK", "lib//sub/../sub:thing"},
		{"case/BUCK", "lib//sub:thing[abc]"},
		{"case/BUCK", "lib//sub:thing:more"},
		{"case/BUCK", "lib//sub:"},
		{"case/BUCK", "lib//sub:thing text"},
		{"case/BUCK", "lib//sub:thing#debug"},
	} {
		t.Run(tc.file+tc.label, func(t *testing.T) {
			p := targetRequest(t, s, filepath.Join(root, tc.file), "x = \""+tc.label+"\"\n")
			checkTarget(t, s, p, "", protocol.Position{}, protocol.Position{})
		})
	}
}

func TestTargetDefinitionPendingEdit(t *testing.T) {
	s, root := mappedProject(t)
	createTestFile(t, root, "tools/sub/BUCK", "emit(name = \"thing\")\n")
	p := targetRequest(t, s, filepath.Join(root, "case/BUCK"), "x = \"lib//sub:thing\"\n")
	params, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	req := &Request{ID: rawID(1), Method: "textDocument/definition", Params: params}
	s.PrepareRequest(req)
	openDoc(s, pathToURI(filepath.Join(root, "tools/sub/BUCK")), "\nemit(name = \"thing\")\n")
	result, err := s.Handle(t.Context(), req)
	if re, ok := err.(*ResponseError); !ok || re.Code != CodeContentModified || result != nil {
		t.Fatalf("stale navigation %v, %v", result, err)
	}
}

type fakeTargetProvider struct{ builtins.Provider }

func (fakeTargetProvider) TargetFiles(dialect, root, from, literal string) ([]string, string, string) {
	if dialect != "starlark" || from != filepath.Join(root, "use.star") || literal != "demo" {
		return nil, "", ""
	}
	return []string{filepath.Join(root, "library.star")}, "id", "one"
}

func TestTargetDefinitionProvider(t *testing.T) {
	root := t.TempDir()
	s := NewServerWithDialect(nil, classifier.NewDefaultClassifier(), fakeTargetProvider{NewDefaultProvider()})
	s.initialized = true
	s.rootURI = pathToURI(root)
	s.buildWorkspaceIndexSync()
	file := filepath.Join(root, "library.star")
	openDoc(s, pathToURI(file), "\nmake(title = \"😀\", id = \"one\")\n")
	caller := filepath.Join(root, "use.star")
	p := targetRequest(t, s, caller, "x = [\"😀\", \"demo\"]\n")
	// The closing quote is column 16 in UTF-16 and column 15 in runes.
	p.Position.Character = 16
	checkTarget(t, s, p, file, protocol.Position{Line: 1}, protocol.Position{Line: 1, Character: 30})
	p.Position.Character++
	checkTarget(t, s, p, "", protocol.Position{}, protocol.Position{})
	for _, text := range []string{"x = \"demo\" + suffix\n", "# x = \"demo\"\n"} {
		checkTarget(t, s, targetRequest(t, s, caller, text), "", protocol.Position{}, protocol.Position{})
	}
}

func TestTargetDefinitionFileOrder(t *testing.T) {
	s, root := mappedProject(t)
	const call = "make(name = \"thing\")\n"
	createTestFile(t, root, "tools/sub/BUCK", call)
	p := targetRequest(t, s, filepath.Join(root, "case/BUCK"), "x = \"@lib//sub:thing\"\n")
	for _, bad := range []string{"name = TARGETS", "name = ../BUCK", "name = bad,", "name = BUCK\nname = other", "name = $(config a.b)", "name = BUCK\nextra_for_test = ../file"} {
		createTestFile(t, root, "tools/.buckconfig", "[buildfile]\n"+bad+"\n")
		checkTarget(t, s, p, "", protocol.Position{}, protocol.Position{})
	}
	createTestFile(t, root, "tools/.buckconfig", "[buildfile]\nname = FILE,BUCK\n")
	target := filepath.Join(root, "tools/sub/FILE")
	openDoc(s, pathToURI(target), "\n"+call)
	checkTarget(t, s, p, target, protocol.Position{Line: 1}, protocol.Position{Line: 1, Character: uint32(len(call) - 1)})
	openDoc(s, strings.Replace(pathToURI(target), "file://", "file://localhost", 1), call)
	checkTarget(t, s, p, "", protocol.Position{}, protocol.Position{})
}

func TestTargetDefinitionWithoutCell(t *testing.T) {
	s, root := mappedProject(t)
	writeFiles(t, root, map[string]string{
		"BUCK":               "\nemit(name = \"thing\")\n",
		"sub/BUCK":           "\nemit(name = \"thing\")\n",
		"tools/BUCK":         "\nemit(name = \"thing\")\n",
		"tools/sub/BUCK":     "\nemit(name = \"thing\")\n",
		"vendor/.buckconfig": "[buildfile]\nname = TARGETS,BUCK\n",
		"vendor/sub/TARGETS": "\nemit(name = \"thing\")\n",
		"vendor/deep/BUCK":   "",
		"app/.buckconfig":    "[buildfile]\nname = TARGETS\n",
		"app/sub/TARGETS":    "\nemit(name = \"thing\")\n",
	})
	for _, tc := range []struct{ file, label, dest string }{
		{"case/BUCK", "//sub:thing", "sub/BUCK"},
		{"case/BUCK", "//:thing", "BUCK"},
		{"tools/sub/BUCK", "//sub:thing", "tools/sub/BUCK"},
		{"tools/sub/BUCK", "//:thing", "tools/BUCK"},
		{"tools/sub/defs.bzl", "//sub:thing", "tools/sub/BUCK"},
		{"vendor/deep/BUCK", "//sub:thing", "vendor/sub/TARGETS"},
		{"BUCK", ":thing", "BUCK"},
		{"sub/BUCK", ":thing", "sub/BUCK"},
		{"tools/BUCK", ":thing", "tools/BUCK"},
		{"tools/sub/BUCK", ":thing", "tools/sub/BUCK"},
		{"vendor/sub/BUCK", ":thing", "vendor/sub/TARGETS"},
		// The package of an extension is that of its caller, which is not known.
		{"tools/sub/defs.bzl", ":thing", ""},
		// Not a build file in this cell.
		{"app/sub/BUCK", ":thing", ""},
		// The root cell does not own the folder of another cell.
		{"case/BUCK", "//tools/sub:thing", ""},
		{"case/BUCK", "//sub/../sub:thing", ""},
		{"case/BUCK", "///sub:thing", ""},
		{"case/BUCK", "//sub", ""},
		{"case/BUCK", "thing", ""},
		{"sub/BUCK", "::thing", ""},
		{"sub/BUCK", ":", ""},
		{"sub/BUCK", ":thing[abc]", ""},
	} {
		t.Run(tc.file+" "+tc.label, func(t *testing.T) {
			// Keep the declaration on its line in case the caller is the destination.
			src := "x = \"" + tc.label + "\"          \nemit(name = \"thing\")\n"
			p := targetRequest(t, s, filepath.Join(root, tc.file), src)
			// On the first character of the label.
			p.Position.Character = 5
			if tc.dest == "" {
				checkTarget(t, s, p, "", protocol.Position{}, protocol.Position{})
				return
			}
			checkTarget(t, s, p, filepath.Join(root, tc.dest), protocol.Position{Line: 1}, protocol.Position{Line: 1, Character: 20})
		})
	}
	// A name that no call has opens the package file, as with an explicit cell.
	p := targetRequest(t, s, filepath.Join(root, "case/BUCK"), "x = \"//sub:ghost\"\n")
	p.Position.Character = 5
	checkTarget(t, s, p, filepath.Join(root, "sub/BUCK"), protocol.Position{}, protocol.Position{})
}

func TestTargetDefinitionWithoutCellInNestedProject(t *testing.T) {
	s, root := mappedProject(t)
	const call = "emit(name = \"thing\")\n"
	writeFiles(t, root, map[string]string{
		"nested/.buckroot":    "",
		"nested/.buckconfig":  "[cells]\nmain = .\nalso = .\nlib = lib\n",
		"nested/sub/BUCK":     call,
		"nested/lib/sub/BUCK": call,
		"sub/BUCK":            call,
	})
	for _, tc := range []struct{ file, label, dest string }{
		{"nested/sub/BUCK", ":thing", "nested/sub/BUCK"},
		{"nested/BUCK", "//sub:thing", "nested/sub/BUCK"},
		{"nested/lib/sub/BUCK", ":thing", "nested/lib/sub/BUCK"},
		{"nested/lib/BUCK", "//sub:thing", "nested/lib/sub/BUCK"},
	} {
		t.Run(tc.file+" "+tc.label, func(t *testing.T) {
			p := targetRequest(t, s, filepath.Join(root, tc.file), call+"x = \""+tc.label+"\"\n")
			p.Position = protocol.Position{Line: 1, Character: 5}
			checkTarget(t, s, p, filepath.Join(root, tc.dest), protocol.Position{}, protocol.Position{Character: 20})
		})
	}
}
