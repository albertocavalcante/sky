//go:build unix

package tester

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// unreadableDir makes a directory that cannot be read until the test ends.
func unreadableDir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o700) })

	if _, err := os.ReadDir(path); err == nil {
		t.Skip("permissions do not prevent directory reads")
	}
}

// listOnlyDir makes a directory whose names can be listed, but whose entries
// cannot be reached until the test ends.
func listOnlyDir(t *testing.T, path string) {
	t.Helper()
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o700) })

	if _, err := os.Stat(filepath.Join(path, "file")); err == nil {
		t.Skip("permissions do not prevent access to files")
	}
}

// A directory that is not searched does not have to be readable. One that is
// searched does: its tests would be missing without a message.
func TestDiscoverFilesUnreadableDirectory(t *testing.T) {
	tests := []struct {
		name      string
		blocked   string // relative to the searched directory
		recursive bool
		skipped   bool // reported to onSkip
		wantErr   bool
	}{
		{name: "not recursive", blocked: "data"},
		{name: "hidden, not recursive", blocked: ".cache"},
		{name: "hidden", blocked: ".cache", recursive: true, skipped: true},
		{name: "dependencies", blocked: "node_modules", recursive: true, skipped: true},
		{name: "searched", blocked: "data", recursive: true, wantErr: true},
		{name: "searched, below", blocked: "sub/data", recursive: true, wantErr: true},
		{name: "root", blocked: ".", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			test := filepath.Join(root, "z_test.star")
			if err := os.WriteFile(test, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			blocked := filepath.Join(root, tc.blocked)
			unreadableDir(t, blocked)

			var skipped []string
			onSkip := func(path string) { skipped = append(skipped, path) }
			files, err := DiscoverFilesFunc(root, nil, tc.recursive, onSkip)
			if tc.wantErr {
				if !os.IsPermission(err) {
					t.Fatalf("files %q, error %v, want a permission error", files, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}

			if !slices.Equal(files, []string{test}) {
				t.Errorf("files = %q, want %q", files, test)
			}
			var wantSkipped []string
			if tc.skipped {
				wantSkipped = []string{blocked}
			}
			if !slices.Equal(skipped, wantSkipped) {
				t.Errorf("skipped = %q, want %q", skipped, wantSkipped)
			}
		})
	}
}

// A directory with mode 0400 can be listed, but nothing in it can be opened or
// followed. A link to a test in it must not disappear without an error.
func TestDiscoverFilesLinkWithoutPermission(t *testing.T) {
	tests := []struct {
		name      string
		linkIn    string // directory of the link
		link      string
		target    string // from the directory of the link
		blocked   string
		recursive bool
		wantErr   bool
	}{
		{name: "link", linkIn: "ro", link: "l_test.star", target: "../z_test.star", blocked: "ro", recursive: true, wantErr: true},
		{name: "not searched", linkIn: "ro", link: "l_test.star", target: "../z_test.star", blocked: "ro"},
		{name: "not a test", linkIn: "ro", link: "l.star", target: "../z_test.star", blocked: "ro", recursive: true},
		{name: "target", linkIn: ".", link: "l_test.star", target: "ro/file", blocked: "ro", wantErr: true},
		{name: "broken link", linkIn: ".", link: "l_test.star", target: "missing", blocked: "ro"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			test := filepath.Join(root, "z_test.star")
			if err := os.WriteFile(test, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			blocked := filepath.Join(root, tc.blocked)
			if err := os.Mkdir(blocked, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(blocked, "file"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(tc.target, filepath.Join(root, tc.linkIn, tc.link)); err != nil {
				t.Fatal(err)
			}
			listOnlyDir(t, blocked)

			files, err := DiscoverFiles(root, nil, tc.recursive)
			if tc.wantErr {
				if !os.IsPermission(err) {
					t.Fatalf("files %q, error %v, want a permission error", files, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(files, []string{test}) {
				t.Errorf("files = %q, want %q", files, test)
			}
		})
	}
}
