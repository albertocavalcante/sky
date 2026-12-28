package lsp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/dialects"
)

const labelCall = `cc_library(name = "mylib")` + "\n"

func labelProject(t *testing.T, files map[string]string) (*Server, string) {
	t.Helper()
	t.Setenv("SKY_CONFIG", "")
	root := t.TempDir()
	writeFiles(t, root, files)
	s, err := NewProjectServer(nil, dialects.NewProvider(), nil)
	if err != nil {
		t.Fatal(err)
	}
	s.initialized = true
	s.rootURI = pathToURI(root)
	s.buildWorkspaceIndexSync()
	return s, root
}

// checkLabel puts the cursor inside a string holding label in file, and expects
// the target call, the start of a file, or nothing when want is "". A file that
// is its own destination keeps the call above the string.
func checkLabel(t *testing.T, s *Server, file, label, want string, line, end uint32) {
	t.Helper()
	src, at := `x = "`+label+`"`+"\n", protocol.Position{Character: 5}
	if file == want {
		src, at.Line = labelCall+src, 1
	}
	p := targetRequest(t, s, file, src)
	p.Position = at
	checkTarget(t, s, p, want, protocol.Position{Line: line}, protocol.Position{Line: line, Character: end})
}

func TestBazelLabelDefinition(t *testing.T) {
	s, root := labelProject(t, map[string]string{
		"MODULE.bazel":       `module(name = "mod", repo_name = "me")` + "\n",
		"BUILD.bazel":        labelCall,
		"pkg/BUILD.bazel":    "# pkg\n" + labelCall + `filegroup(name = "a/b")` + "\n" + `cc_library(name = "pkg")` + "\n",
		"pkg/BUILD":          "",
		"pkg/a.cc":           "int a;\n",
		"pkg/sub/x.bzl":      "",
		"pkg/a/note.txt":     "",
		"old/BUILD":          "\n\n" + labelCall,
		"old/code/rule.bzl":  "",
		"plain/loose.txt":    "",
		"tmpl/BUILD.bazel":   "",
		"tmpl/BUILD.zlib":    "",
		"tmpl/BUILD.zlib.cc": "",
		"x/build/BUILD":      `cc_library(name = "build")` + "\n",
	})
	call := uint32(len(labelCall) - 1)
	at := func(name string) string { return filepath.Join(root, filepath.FromSlash(name)) }
	for _, tc := range []struct {
		from, label, want string
		line, end         uint32
	}{
		{"main.bzl", "//pkg:mylib", "pkg/BUILD.bazel", 1, call},
		{"BUILD.bazel", "//pkg:mylib", "pkg/BUILD.bazel", 1, call},
		{"BUILD.bazel", ":mylib", "BUILD.bazel", 0, call},
		{"old/code/rule.bzl", ":mylib", "old/BUILD", 2, call},
		{"BUILD.bazel", "@//pkg:mylib", "pkg/BUILD.bazel", 1, call},
		{"BUILD.bazel", "@@//pkg:mylib", "pkg/BUILD.bazel", 1, call},
		{"BUILD.bazel", "@me//pkg:mylib", "pkg/BUILD.bazel", 1, call},
		{"BUILD.bazel", "//pkg", "pkg/BUILD.bazel", 3, 24},
		{"BUILD.bazel", "//pkg:a/b", "pkg/BUILD.bazel", 2, 23},
		{"BUILD.bazel", "//pkg:a.cc", "pkg/a.cc", 0, 0},
		{"BUILD.bazel", "//pkg:sub/x.bzl", "pkg/sub/x.bzl", 0, 0},
		{"pkg/BUILD.bazel", ":a.cc", "pkg/a.cc", 0, 0},
		{"pkg/BUILD.bazel", "a.cc", "pkg/a.cc", 0, 0},
		{"pkg/BUILD.bazel", "sub/x.bzl", "pkg/sub/x.bzl", 0, 0},
		// Where case is ignored, "build" must not be read as the file BUILD.
		{"BUILD.bazel", "//x/build", "x/build/BUILD", 0, 26},
		// A macro may make the target: the package is still known.
		{"BUILD.bazel", "//pkg:generated", "pkg/BUILD.bazel", 0, 0},

		{"BUILD.bazel", "@mod//pkg:mylib", "", 0, 0},
		{"BUILD.bazel", "@other//pkg:mylib", "", 0, 0},
		{"BUILD.bazel", "@@me//pkg:mylib", "", 0, 0},
		{"BUILD.bazel", "@me", "", 0, 0},
		{"BUILD.bazel", "//plain:loose.txt", "", 0, 0},
		{"BUILD.bazel", "//pkg/...", "", 0, 0},
		{"BUILD.bazel", "//...", "", 0, 0},
		{"BUILD.bazel", "//", "", 0, 0},
		{"pkg/BUILD.bazel", "mylib", "", 0, 0},
		{"pkg/BUILD.bazel", "a", "", 0, 0},
		{"pkg/BUILD.bazel", "echo a.cc", "", 0, 0},
		{"main.bzl", "pkg/a.cc", "", 0, 0},
		{"tmpl/BUILD.zlib", "BUILD.zlib.cc", "", 0, 0},
	} {
		t.Run(tc.from+" "+tc.label, func(t *testing.T) {
			want := tc.want
			if want != "" {
				want = at(want)
			}
			checkLabel(t, s, at(tc.from), tc.label, want, tc.line, tc.end)
		})
	}
}

func TestBazelLabelDefinitionBoundaries(t *testing.T) {
	s, root := labelProject(t, map[string]string{
		"MODULE.bazel":              "",
		"BUILD.bazel":               "",
		"pkg/BUILD.bazel":           "",
		"pkg/sub/BUILD":             labelCall,
		"pkg/sub/f.txt":             "",
		"nested/MODULE.bazel":       "",
		"nested/BUILD.bazel":        labelCall,
		"nested/f.txt":              "",
		"nested/in/BUILD.bazel":     labelCall,
		"nested/in/rule.bzl":        "",
		"nested/other/BUILD.bazel":  "",
		"nested/other/caller.bzl":   "",
		"pkg/dir/inner/placeholder": "",
	})
	outside := t.TempDir()
	writeFiles(t, outside, map[string]string{"BUILD.bazel": labelCall, "secret.txt": ""})
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "pkg", "link.txt")); err != nil {
		t.Fatal(err)
	}
	up, err := filepath.Rel(root, outside)
	if err != nil {
		t.Fatal(err)
	}
	up = filepath.ToSlash(up)
	main := filepath.Join(root, "BUILD.bazel")
	for _, label := range []string{
		"//escape:mylib", "//escape:secret.txt", "//pkg:link.txt", "//" + up + ":mylib",
		"//pkg:../" + up + "/secret.txt", "//pkg/../pkg:sub", "//:" + filepath.ToSlash(outside) + "/secret.txt",
		filepath.ToSlash(outside) + "/secret.txt", up + "/secret.txt", `//pkg:sub\f.txt`,
		"//pkg:.",
		// A subpackage owns its files and targets.
		"//pkg:sub/f.txt", "pkg/sub/f.txt",
		// A nested repository is not part of this one.
		"//nested:mylib", "//nested:f.txt", "//nested/in:mylib", "nested/f.txt",
	} {
		t.Run(label, func(t *testing.T) { checkLabel(t, s, main, label, "", 0, 0) })
	}
	// Inside the nested repository "//" is its own root.
	checkLabel(t, s, filepath.Join(root, "nested/other/caller.bzl"), "//in:mylib",
		filepath.Join(root, "nested/in/BUILD.bazel"), 0, uint32(len(labelCall)-1))
}

func TestBazelWorkspaceName(t *testing.T) {
	s, root := labelProject(t, map[string]string{
		"WORKSPACE":       `workspace(name = "legacy_ws")` + "\n",
		"BUILD.bazel":     labelCall,
		"lib.bzl":         "def foo():\n    pass\n",
		"new/WORKSPACE":   `workspace(name = "shadowed")` + "\n",
		"new/BUILD.bazel": labelCall,
		// With WORKSPACE.bazel, Bazel does not read WORKSPACE.
		"new/WORKSPACE.bazel": `workspace(name = "new_ws")` + "\n",
	})
	at := func(name string) string { return filepath.Join(root, filepath.FromSlash(name)) }
	end := uint32(len(labelCall) - 1)
	checkLabel(t, s, at("BUILD.bazel"), "@legacy_ws//:mylib", at("BUILD.bazel"), 0, end)
	checkLabel(t, s, at("new/BUILD.bazel"), "@new_ws//:mylib", at("new/BUILD.bazel"), 0, end)
	checkLabel(t, s, at("new/BUILD.bazel"), "@shadowed//:mylib", "", 0, 0)

	const src = `load("@legacy_ws//:lib.bzl", "foo")` + "\nfoo()\n"
	p := targetRequest(t, s, at("main.bzl"), src)
	p.Position = protocol.Position{Line: 1, Character: 1}
	checkTarget(t, s, p, at("lib.bzl"), protocol.Position{Line: 0, Character: 4}, protocol.Position{Line: 0, Character: 7})
	p.Position = protocol.Position{Line: 0, Character: uint32(strings.Index(src, "lib"))}
	checkTarget(t, s, p, at("lib.bzl"), protocol.Position{}, protocol.Position{})
}

// A rule shadows a source file of its name, such as a binary left by a build.
func TestBazelLabelRuleShadowsFile(t *testing.T) {
	s, root := labelProject(t, map[string]string{
		"MODULE.bazel":   "",
		"BUILD.bazel":    "",
		"cmd/tool/BUILD": `go_binary(name = "tool")` + "\n",
		"cmd/tool/tool":  "binary",
	})
	for _, label := range []string{"//cmd/tool", "//cmd/tool:tool"} {
		checkLabel(t, s, filepath.Join(root, "BUILD.bazel"), label, filepath.Join(root, "cmd/tool/BUILD"), 0, 24)
	}
}

// Bazel names are case-sensitive, also where the file system is not.
func TestBazelLabelCase(t *testing.T) {
	s, root := labelProject(t, map[string]string{
		"MODULE.bazel":    "",
		"BUILD.bazel":     "",
		"pkg/BUILD.bazel": labelCall,
		"pkg/sub/f.txt":   "",
	})
	for _, label := range []string{"//PKG:mylib", "//pkg:SUB/f.txt", "//pkg:sub/F.txt"} {
		t.Run(label, func(t *testing.T) {
			p := targetRequest(t, s, filepath.Join(root, "BUILD.bazel"), `x = "`+label+`"`+"\n")
			p.Position.Character = 5
			result, err := lspCall(t, s, "textDocument/definition", p)
			if err != nil {
				t.Fatal(err)
			}
			// A wrong name in the package declines; a wrong file name is read
			// as a target that may not exist.
			if loc, ok := result.([]protocol.Location); ok && strings.HasSuffix(loc[0].Uri, ".txt") || label == "//PKG:mylib" && result != nil {
				t.Errorf("unexpected destination %+v", result)
			}
		})
	}
}

// An opened subfolder does not hide the rest of its repository.
func TestBazelLabelNestedFolders(t *testing.T) {
	s, root := labelProject(t, map[string]string{
		"MODULE.bazel":    "",
		"pkg/BUILD.bazel": labelCall,
		"inner/x/a.bzl":   "",
	})
	s.workspace = NewWorkspaceIndex(root, filepath.Join(root, "inner"))
	checkLabel(t, s, filepath.Join(root, "inner/x/a.bzl"), "//pkg:mylib",
		filepath.Join(root, "pkg/BUILD.bazel"), 0, uint32(len(labelCall)-1))
}

func TestBazelLabelUnsavedPackage(t *testing.T) {
	s, root := labelProject(t, map[string]string{"MODULE.bazel": ""})
	file := filepath.Join(root, "unsaved", "BUILD.bazel")
	checkLabel(t, s, file, ":mylib", file, 0, uint32(len(labelCall)-1))
}
