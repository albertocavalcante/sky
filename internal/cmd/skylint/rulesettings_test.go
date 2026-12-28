package skylint

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// The severity of sky.toml and config.sky reaches the report and the exit code.
func TestProjectRuleSeverity(t *testing.T) {
	for name, config := range map[string]struct{ file, text string }{
		"toml":     {"sky.toml", "[lint.rules.print]\nseverity = \"error\"\n"},
		"starlark": {"config.sky", "def configure():\n    return {\"lint\": {\"rules\": {\"print\": {\"severity\": \"error\"}}}}\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("SKY_CONFIG", "")
			t.Chdir(t.TempDir())
			for path, text := range map[string]string{config.file: config.text, "a.bzl": "def f():\n    print(1)\n"} {
				if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Mkdir(".git", 0o755); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			code := RunWithIO(t.Context(), []string{"--format=compact", "--enable=print", "a.bzl"}, nil, &stdout, &stderr)
			if code == 0 || !strings.Contains(stdout.String(), "error") {
				t.Fatalf("code %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
			}
		})
	}
}
