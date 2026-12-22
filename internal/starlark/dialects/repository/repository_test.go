package repository

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestBazelName(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"name", "module(name = \"rules_x\", version = \"1\")\n", "rules_x"},
		{"repo_name wins", "module(name = \"rules_x\", repo_name = \"com_x\")\n", "com_x"},
		{"empty repo_name", "module(name = \"rules_x\", repo_name = \"\")\n", "rules_x"},
		{"after a comment and a dependency", "# module(name = \"no\")\nbazel_dep(name = \"dep\")\nmodule(name = \"yes\")\n", "yes"},
		{"byte order mark", "\xef\xbb\xbfmodule(name = \"bom\")\n", "bom"},
		{"no name", "module()\n", ""},
		{"no module call", "bazel_dep(name = \"dep\", version = \"1\")\n", ""},
		{"computed name", "module(name = \"a\" + \"b\")\n", ""},
		{"computed repo_name", "module(name = \"a\", repo_name = X)\n", ""},
		{"arguments behind a dict", "module(name = \"a\", **extra)\n", ""},
		{"not a string", "module(name = 1)\n", ""},
		{"syntax error", "module(name = \"a\"\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "MODULE.bazel"), []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			if got := BazelName(dir); got != tc.want {
				t.Errorf("BazelName = %q, want %q", got, tc.want)
			}
		})
	}
	if got := BazelName(t.TempDir()); got != "" {
		t.Errorf("without MODULE.bazel: %q", got)
	}
}

func TestBazelNameStaysInsideTheDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	outside := filepath.Join(t.TempDir(), "MODULE.bazel")
	if err := os.WriteFile(outside, []byte("module(name = \"secret\")\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "MODULE.bazel")); err != nil {
		t.Fatal(err)
	}
	if got := BazelName(dir); got != "" {
		t.Errorf("BazelName followed a link out of the directory: %q", got)
	}
}
