package plugins

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsPluginHelper(t *testing.T) {
	if os.Getenv(EnvPlugin) == "1" {
		_, _ = os.Stdout.WriteString("plugin-ok\n")
		os.Exit(0)
	}
}

func TestWindowsInstalledExecutableRuns(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	store := NewStore(t.TempDir())
	plugin, err := store.InstallFromPath(context.Background(), "demo", binary, "", TypeExecutable)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(strings.ToLower(plugin.Path), ".exe") {
		t.Fatalf("path = %q", plugin.Path)
	}
	var out, stderr bytes.Buffer
	code, err := (Runner{}).Run(context.Background(), plugin, []string{"-test.run=^TestWindowsPluginHelper$"}, nil, &out, &stderr)
	if err != nil || code != 0 || !strings.Contains(out.String(), "plugin-ok") {
		t.Fatalf("exit=%d stdout=%q stderr=%q error=%v", code, out.String(), stderr.String(), err)
	}
}

func TestWindowsLegacyExecutableMigration(t *testing.T) {
	for _, emptyPath := range []bool{false, true} {
		t.Run(map[bool]string{false: "recorded", true: "empty"}[emptyPath], func(t *testing.T) {
			store := NewStore(t.TempDir())
			if err := store.Ensure(); err != nil {
				t.Fatal(err)
			}
			old := filepath.Join(store.PluginsDir(), "demo")
			if err := os.WriteFile(old, []byte("legacy"), 0755); err != nil {
				t.Fatal(err)
			}
			path := old
			if emptyPath {
				path = ""
			}
			if err := store.UpsertPlugin(Plugin{Name: "demo", Path: path, Type: TypeExecutable}); err != nil {
				t.Fatal(err)
			}
			plugin, err := store.FindPlugin("demo")
			if err != nil || plugin == nil || plugin.Path != old+".exe" {
				t.Fatalf("plugin=%+v error=%v", plugin, err)
			}
			data, err := os.ReadFile(plugin.Path)
			if err != nil || string(data) != "legacy" {
				t.Fatalf("data=%q error=%v", data, err)
			}
			if _, err := os.Stat(old); !os.IsNotExist(err) {
				t.Fatalf("old path remains: %v", err)
			}
		})
	}
}

func TestWindowsLegacyMigrationRejectsCollision(t *testing.T) {
	store := NewStore(t.TempDir())
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(store.PluginsDir(), "demo")
	if err := os.WriteFile(old, []byte("legacy"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old+".exe", []byte("unrelated"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertPlugin(Plugin{Name: "demo", Path: old, Type: TypeExecutable}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.FindPlugin("demo"); err == nil {
		t.Fatal("migration accepted destination collision")
	}
	for path, want := range map[string]string{old: "legacy", old + ".exe": "unrelated"} {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != want {
			t.Fatalf("%s=%q error=%v", path, data, err)
		}
	}
}

func TestWindowsLegacyMigrationRollsBackCatalogFailure(t *testing.T) {
	store := NewStore(t.TempDir())
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(store.PluginsDir(), "demo")
	if err := os.WriteFile(old, []byte("legacy"), 0755); err != nil {
		t.Fatal(err)
	}
	saveErr := errors.New("catalog write failed")
	_, err := store.migrateLegacyExecutableNL([]Plugin{{Name: "demo", Path: old, Type: TypeExecutable}}, 0, func([]Plugin) error { return saveErr })
	if !errors.Is(err, saveErr) {
		t.Fatalf("error=%v", err)
	}
	if data, err := os.ReadFile(old); err != nil || string(data) != "legacy" {
		t.Fatalf("old=%q error=%v", data, err)
	}
	if _, err := os.Stat(old + ".exe"); !os.IsNotExist(err) {
		t.Fatalf("destination remains: %v", err)
	}
}

func TestWindowsDoesNotSubstituteExternalOrMissingLegacy(t *testing.T) {
	store := NewStore(t.TempDir())
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	external := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(external+".exe", []byte("unrelated"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertPlugin(Plugin{Name: "external", Path: external, Type: TypeExecutable}); err != nil {
		t.Fatal(err)
	}
	if plugin, err := store.FindPlugin("external"); err == nil || plugin != nil {
		t.Fatalf("external extensionless path accepted: plugin=%+v error=%v", plugin, err)
	}
	var output bytes.Buffer
	if code, err := (Runner{}).Run(context.Background(), Plugin{Name: "external", Path: external, Type: TypeExecutable}, nil, nil, &output, &output); err == nil || code == 0 {
		t.Fatalf("runner accepted extensionless path: code=%d error=%v", code, err)
	}
	if err := store.UpsertPlugin(Plugin{Name: "missing", Type: TypeExecutable}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store.PluginsDir(), "missing.exe"), []byte("unrelated"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := store.FindPlugin("missing"); err == nil {
		t.Fatal("missing legacy plugin selected unrelated executable")
	}
}

func TestWindowsRunnerNeverSubstitutesPATHEXTSibling(t *testing.T) {
	t.Setenv("PATHEXT", ".COM;.EXE;.BAT;.CMD")
	root := t.TempDir()
	for _, name := range []string{"plugin", "plugin.txt"} {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path+".exe", []byte("unrelated"), 0755); err != nil {
			t.Fatal(err)
		}
		plugin := Plugin{Name: "demo", Path: path, Type: TypeExecutable}
		var out bytes.Buffer
		if code, err := (Runner{}).Run(context.Background(), plugin, nil, nil, &out, &out); code == 0 || err == nil {
			t.Errorf("Run %q: code=%d err=%v", path, code, err)
		}
		if code, err := (Runner{}).RunForeground(plugin, nil, nil, &out, &out); code == 0 || err == nil {
			t.Errorf("RunForeground %q: code=%d err=%v", path, code, err)
		}
	}
}

func TestWindowsRemoveUnmigratedLegacyExecutable(t *testing.T) {
	store := NewStore(t.TempDir())
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(store.PluginsDir(), "demo")
	if err := os.WriteFile(old, []byte("legacy"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertPlugin(Plugin{Name: "demo", Type: TypeExecutable}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RemovePlugin("demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("legacy file remains: %v", err)
	}
}

func TestWindowsReinstallRemovesLegacyExecutable(t *testing.T) {
	store := NewStore(t.TempDir())
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(store.PluginsDir(), "demo")
	if err := os.WriteFile(old, []byte("legacy"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertPlugin(Plugin{Name: "demo", Type: TypeExecutable}); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	plugin, err := store.InstallFromPath(context.Background(), "demo", binary, "", TypeExecutable)
	if err != nil || plugin.Path != old+".exe" {
		t.Fatalf("plugin=%+v err=%v", plugin, err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("legacy file remains: %v", err)
	}
}
