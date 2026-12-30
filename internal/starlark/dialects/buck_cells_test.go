package dialects

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBuckMappedLoads(t *testing.T) {
	root := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(".buckconfig", "[cells]\nroot = .\napp = app\ntools = tools\nvendor = vendor\n[cell_aliases]\nlib = tools\n")
	write("app/.buckconfig", "[cell_aliases]\nlib = vendor\n")
	write("app/BUCK", "")
	write("tools/.buckconfig", "")
	write("vendor/.buckconfig", "")
	resolve := (provider{}).MappedLoads("buck2", root, filepath.Join(root, "app/BUCK"))
	if resolve == nil {
		t.Fatal("expected resolver")
	}
	for module, want := range map[string]string{"lib//sub:defs.bzl": filepath.Join(root, "vendor/sub/defs.bzl"), "@tools//sub:defs.bzl": filepath.Join(root, "tools/sub/defs.bzl"), "//sub:defs.bzl": "", "lib//../x:defs.bzl": "", "unknown//x:y.bzl": ""} {
		if got := resolve(module); got != want {
			t.Errorf("%q = %q, want %q", module, got, want)
		}
	}
	if got := (provider{}).MappedLoads("bazel", root, filepath.Join(root, "app/BUCK")); got != nil {
		t.Fatal("unexpected bazel resolver")
	}
}

func TestBuckMappedLoadsRejectsUnsafeConfig(t *testing.T) {
	cases := map[string]string{
		"include":   "[cells]\nroot = .\n<file:other>\n",
		"traversal": "[cells]\nroot = .\nx = ../outside\n",
		"duplicate": "[cells]\nroot = .\nroot = .\n",
		"external":  "[cells]\nroot = .\n[external_cells]\nx = git\n",
		"mixed":     "[cells]\nroot = .\n[repositories]\nx = .\n",
		"computed":  "[cells]\nroot = .\nx = $(config a.b)\n",
	}
	for name, config := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, ".buckconfig"), []byte(config), 0644); err != nil {
				t.Fatal(err)
			}
			if (provider{}).MappedLoads("buck2", root, filepath.Join(root, "BUCK")) != nil {
				t.Fatal("unsafe config accepted")
			}
		})
	}
}

func TestBuckMappedLoadsCellBoundaries(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"a", "a/nested"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	config := "[repositories]\nmain = .\na = a\nnested = a/nested\n[repository_aliases]\nlib = a\n"
	if err := os.WriteFile(filepath.Join(root, ".buckconfig"), []byte(config), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a/.buckconfig"), []byte("[repository_aliases]\nlib = nested\n"), 0644); err != nil {
		t.Fatal(err)
	}
	resolve := (provider{}).MappedLoads("buck2", root, filepath.Join(root, "a/BUCK"))
	if resolve == nil {
		t.Fatal("expected resolver")
	}
	if got, want := resolve("lib//:x.bzl"), filepath.Join(root, "a/nested/x.bzl"); got != want {
		t.Errorf("local alias = %q, want %q", got, want)
	}
	if got := resolve("a//nested:x.bzl"); got != "" {
		t.Errorf("cross-cell path = %q", got)
	}
}

func TestBuckMappedLoadsRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "real"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real", filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".buckconfig"), []byte("[cells]\nroot = .\nx = link\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if (provider{}).MappedLoads("buck2", root, filepath.Join(root, "link", "BUCK")) != nil {
		t.Fatal("symlinked importer accepted")
	}
}

func TestBuckProjectRoot(t *testing.T) {
	workspace := t.TempDir()
	for _, tc := range []struct{ name, text string }{
		{"outermost", "[cells]\nrepo = .\nlib = sub\n"},
		{"header", "[cells] # project cells\nrepo = .\nlib = sub\n"},
		{"continuation", "[cells]\nrepo = .\nlib = sub\n[parser]\nplatforms = first \\\n second \\\n [cells]\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := filepath.Join(workspace, tc.name)
			caller := filepath.Join(project, "sub", "BUCK")
			if err := os.MkdirAll(filepath.Dir(caller), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(project, ".buckconfig"), []byte(tc.text), 0644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(workspace, ".buckroot"), nil, 0644); err != nil {
				t.Fatal(err)
			}
			resolve := (provider{}).MappedLoads("buck2", workspace, caller)
			if resolve == nil || resolve("@lib//:defs.bzl") != filepath.Join(project, "sub", "defs.bzl") {
				t.Fatal("missing nested project mapping")
			}
		})
	}
}

func TestBuckCellCase(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "tools"), 0755); err != nil {
		t.Fatal(err)
	}
	_, statErr := os.Stat(filepath.Join(root, "TOOLS"))
	distinct := os.IsNotExist(statErr)
	if distinct {
		if err := os.Mkdir(filepath.Join(root, "TOOLS"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	config := "[cells]\nroot = .\ntools = tools\n[external_cells]\ntools = git\n"
	if err := os.WriteFile(filepath.Join(root, ".buckconfig"), []byte(config), 0644); err != nil {
		t.Fatal(err)
	}
	for _, from := range []string{"BUCK", "TOOLS/BUCK"} {
		resolve := (provider{}).MappedLoads("buck2", root, filepath.Join(root, from))
		if distinct {
			if resolve == nil || resolve("@root//TOOLS:defs.bzl") != filepath.Join(root, "TOOLS", "defs.bzl") {
				t.Fatalf("%s: distinct local folder rejected", from)
			}
		} else if resolve != nil && resolve("@root//TOOLS:defs.bzl") != "" {
			t.Errorf("%s: followed external cell by alternate spelling", from)
		}
	}
}

func TestBuckExternalAfterContinuation(t *testing.T) {
	root := t.TempDir()
	config := "[cells]\nroot = .\nlib = lib\n[parser]\nvalue = a \\\n# comment \\\n[external_cells]\nlib = bundled\n"
	if err := os.WriteFile(filepath.Join(root, ".buckconfig"), []byte(config), 0644); err != nil {
		t.Fatal(err)
	}
	if resolve := (provider{}).MappedLoads("buck2", root, filepath.Join(root, "BUCK")); resolve == nil || resolve("lib//:defs.bzl") != "" {
		t.Fatal("comment swallowed the external cell declaration")
	}
}

func TestBuckCellUnicode(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "café"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "cafe\u0301")); err != nil {
		t.Skip("filesystem distinguishes Unicode forms")
	}
	config := "[cells]\nroot = .\nlib = café\n[external_cells]\nlib = git\n"
	if err := os.WriteFile(filepath.Join(root, ".buckconfig"), []byte(config), 0644); err != nil {
		t.Fatal(err)
	}
	resolve := (provider{}).MappedLoads("buck2", root, filepath.Join(root, "BUCK"))
	if resolve == nil || resolve("root//cafe\u0301:defs.bzl") != "" {
		t.Fatal("alternate spelling entered another cell")
	}
}

func TestBuckContinuedHeader(t *testing.T) {
	root := t.TempDir()
	config := "[cells]\nroot = .\nlib = lib\n[external_cells] # continued \\\n[notes]\nlib = git\n"
	if err := os.WriteFile(filepath.Join(root, ".buckconfig"), []byte(config), 0644); err != nil {
		t.Fatal(err)
	}
	if resolve := (provider{}).MappedLoads("buck2", root, filepath.Join(root, "BUCK")); resolve != nil && resolve("lib//:defs.bzl") != "" {
		t.Fatal("continued header exposed external cell")
	}
}

func BenchmarkBazelTargetFiles(b *testing.B) {
	root := b.TempDir()
	pkg := filepath.Join(root, "a", "b", "c")
	if err := os.MkdirAll(pkg, 0o755); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "MODULE.bazel"), []byte(`module(name = "demo")`), 0o644); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "BUILD.bazel"), []byte(`cc_library(name = "lib", srcs = ["lib.cc"])`), 0o644); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "lib.cc"), []byte("// src"), 0o644); err != nil {
		b.Fatal(err)
	}
	from := filepath.Join(pkg, "BUILD.bazel")
	b.Run("source_file", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			paths, _, _ := bazelTargetFiles(root, from, "//a/b/c:lib.cc")
			if len(paths) == 0 {
				b.Fatal("expected source path")
			}
		}
	})
	b.Run("rule_target", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			paths, _, _ := bazelTargetFiles(root, from, "//a/b/c:lib")
			if len(paths) == 0 {
				b.Fatal("expected build file path")
			}
		}
	})
}

func BenchmarkBuckTargetFiles(b *testing.B) {
	root := b.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "app", "pkg"), 0o755); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".buckconfig"), []byte("[cells]\nroot = .\napp = app\n"), 0o644); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "app", ".buckconfig"), []byte("[buildfile]\nname = BUCK\n"), 0o644); err != nil {
		b.Fatal(err)
	}
	from := filepath.Join(root, "app", "pkg", "BUCK")
	p := NewProvider().(provider)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		paths, _, _ := p.TargetFiles("buck2", root, from, "app//pkg:lib")
		if len(paths) == 0 {
			b.Fatal("expected build file path")
		}
	}
}
