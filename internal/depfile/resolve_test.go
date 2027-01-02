package depfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestOwnership(t *testing.T) {
	for _, tt := range []struct {
		name, pkg string
		files     map[string]string
		want      string
		refused   error
	}{
		{"root", "", map[string]string{"MODULE.bazel": "", "BUILD": "ok"}, "BUILD", nil},
		{"segments", "lib2", map[string]string{"WORKSPACE": "", "lib2/BUILD.bazel": "ok", ".bazelignore": "lib\n"}, "lib2/BUILD.bazel", nil},
		{"comment", "", map[string]string{"REPO.bazel": "# ignored\r\n", "BUILD": "ok"}, "BUILD", nil},
		{"nested", "lib/sub", map[string]string{"MODULE.bazel": "", "lib/WORKSPACE.bazel": "", "lib/sub/BUILD": ""}, "", ErrNested},
		{"ignored", "lib/sub", map[string]string{"MODULE.bazel": "", ".bazelignore": "lib\n"}, "", ErrIgnored},
		{"ambiguity", "", map[string]string{"MODULE.bazel": "", "BUILD": "", "BUILD.bazel": ""}, "", ErrAmbiguous},
		{"policy", "", map[string]string{"REPO.bazel": "ignore_directories(['lib'])", "BUILD": ""}, "", ErrPolicy},
		{"missing", "foo", map[string]string{"MODULE.bazel": ""}, "", ErrMissing},
		{"invalid ignore", "", map[string]string{"MODULE.bazel": "", "BUILD": "", ".bazelignore": "/tmp"}, "", nil},
		{"marker", "", map[string]string{"BUILD": ""}, "", nil},
		{"case mismatch", "Lib", map[string]string{"MODULE.bazel": "", "lib/BUILD": "ok", ".bazelignore": "lib\n"}, "", nil},
		{"case mismatch basename", "", map[string]string{"MODULE.bazel": "", "build": "ok"}, "", nil},
		{"traversal", "../lib", map[string]string{"MODULE.bazel": ""}, "", errUnsafe},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			for name, content := range tt.files {
				file := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			name, src, err := Read(root, tt.pkg)
			if tt.want != "" {
				if name != tt.want || string(src) != "ok" || err != nil {
					t.Fatalf("Read = %q, %q, %v", name, src, err)
				}
			} else if err == nil || name != "" || src != nil || tt.refused != nil && !errors.Is(err, tt.refused) {
				t.Fatalf("Read = %q, %q, %v", name, src, err)
			}
		})
	}
}

func TestSymlink(t *testing.T) {
	for _, name := range []string{"pkg", "pkg/BUILD", "MODULE.bazel", ".bazelignore"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			for _, file := range []string{"MODULE.bazel", "pkg", "pkg/BUILD", ".bazelignore"} {
				dst := filepath.Join(root, file)
				var err error
				switch {
				case file == name:
					err = os.Symlink(t.TempDir(), dst)
				case file == "pkg":
					err = os.Mkdir(dst, 0700)
				case name == "pkg" && file == "pkg/BUILD":
					continue
				default:
					err = os.WriteFile(dst, nil, 0600)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if _, err := Resolve(root, "pkg"); !errors.Is(err, errUnsafe) {
				t.Fatalf("symlink %s: %v", name, err)
			}
		})
	}
}
