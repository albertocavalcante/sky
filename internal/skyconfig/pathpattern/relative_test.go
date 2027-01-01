package pathpattern

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestRelative(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, path string
		want       []string
	}{
		{"nonexistent file", filepath.Join(root, "src", "new.bzl"), []string{"src", "new.bzl"}},
		{"outside", filepath.Join(base, "other.bzl"), nil},
		{"root", root, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Relative(root, tc.path); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Relative(%q, %q) = %v, want %v", root, tc.path, got, tc.want)
			}
		})
	}
	t.Run("symlink alias", func(t *testing.T) {
		alias := filepath.Join(base, "alias")
		if err := os.Symlink(root, alias); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		path := filepath.Join(alias, "src", "new.bzl")
		if got := Relative(root, path); !reflect.DeepEqual(got, []string{"src", "new.bzl"}) {
			t.Errorf("Relative(%q, %q) = %v", root, path, got)
		}
	})
}
