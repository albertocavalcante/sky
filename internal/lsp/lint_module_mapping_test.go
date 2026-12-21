package lsp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/classifier"
)

func TestLintBufferRefreshesWorkspaceRepoName(t *testing.T) {
	root := t.TempDir()
	module := filepath.Join(root, "MODULE.bazel")
	path := filepath.Join(root, "BUILD")
	s := NewServerWithDialect(nil, classifier.NewDefaultClassifier(), nil)
	s.rootURI = pathToURI(root)
	const content = "cc_library(name = \"x\")\n"
	for _, name := range []string{"first_cc", "second_cc"} {
		data := "bazel_dep(name = \"rules_cc\", version = \"1\", repo_name = \"" + name + "\")\n"
		if err := os.WriteFile(module, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
		findings, err := s.lintBuffer(path, content)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, f := range findings {
			if f.Rule != "native-cc-library" {
				continue
			}
			found = true
			if f.Replacement == nil || !strings.Contains(f.Replacement.Content, "@"+name+"//") {
				t.Fatalf("%s: finding=%+v", name, f)
			}
		}
		if !found {
			t.Fatalf("%s: missing native-cc-library finding: %+v", name, findings)
		}
	}
}
