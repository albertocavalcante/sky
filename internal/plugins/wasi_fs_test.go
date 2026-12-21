package plugins

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/tetratelabs/wazero"
)

func TestWASIRootFS(t *testing.T) {
	if !wasiMountsSupported {
		t.Skip("directory mounts unsupported")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	symlinkErr := os.Symlink(outside, filepath.Join(dir, "escape"))
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	cleanupWASICloser(t, root)
	filesystem := wasiRootFS{root}
	file, err := filesystem.Open("file")
	if err != nil {
		t.Fatal(err)
	}
	cleanupWASICloser(t, file)
	if _, ok := file.(io.Writer); ok {
		t.Fatal("file exposes writes")
	}
	got, err := io.ReadAll(file)
	if err != nil || string(got) != "hello" {
		t.Fatalf("read %q: %v", got, err)
	}
	for _, name := range []string{"../secret", "/etc/passwd"} {
		if f, err := filesystem.Open(name); err == nil {
			_ = f.Close()
			t.Errorf("opened %q", name)
		}
	}
	if symlinkErr == nil {
		if f, err := filesystem.Open("escape"); err == nil {
			_ = f.Close()
			t.Fatal("followed escaping link")
		}
	}
	d, err := filesystem.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	cleanupWASICloser(t, d)
	entries, err := d.(fs.ReadDirFile).ReadDir(-1)
	if err != nil || len(entries) == 0 {
		t.Fatalf("entries=%v err=%v", entries, err)
	}
}

func TestConfigureWASIMountsAreExplicit(t *testing.T) {
	config := wazero.NewModuleConfig()
	_, roots, err := configureWASI(config, WASICapabilities{Clock: true, Random: true})
	if err != nil || len(roots) != 0 {
		t.Fatalf("roots=%v err=%v", roots, err)
	}
	dir := t.TempDir()
	_, roots, err = configureWASI(config, WASICapabilities{Workspace: dir, Config: filepath.Join(dir, "missing")})
	if err == nil || len(roots) != 0 {
		for _, root := range roots {
			_ = root.Close()
		}
		t.Fatalf("roots=%v err=%v", roots, err)
	}
	if !wasiMountsSupported {
		return
	}
	_, roots, err = configureWASI(config, WASICapabilities{Workspace: dir, Config: dir})
	if err != nil || len(roots) != 2 {
		t.Fatalf("roots=%v err=%v", roots, err)
	}
	for _, root := range roots {
		if err := root.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func cleanupWASICloser(t *testing.T, closer io.Closer) {
	t.Helper()
	t.Cleanup(func() {
		if err := closer.Close(); err != nil {
			t.Errorf("close WASI fixture: %v", err)
		}
	})
}
