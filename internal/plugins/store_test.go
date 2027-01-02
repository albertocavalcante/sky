package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestValidateName(t *testing.T) {
	cases := []struct {
		name string
		ok   bool
	}{
		{name: "skyfmt", ok: true},
		{name: "sky-fmt", ok: true},
		{name: "Sky", ok: false},
		{name: "sky_fmt", ok: false},
		{name: "-bad", ok: false},
		{name: "", ok: false},
	}

	for _, tc := range cases {
		err := ValidateName(tc.name)
		if tc.ok && err != nil {
			t.Fatalf("expected name %q to be valid: %v", tc.name, err)
		}
		if !tc.ok && err == nil {
			t.Fatalf("expected name %q to be invalid", tc.name)
		}
	}
}

func TestInstallAndRemovePlugin(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root)

	src := filepath.Join(root, "plugin-bin")
	if err := os.WriteFile(src, []byte("demo"), 0o755); err != nil {
		t.Fatalf("write source: %v", err)
	}

	plugin, err := store.InstallFromPath(context.Background(), "demo", src, "1.2.3", TypeExecutable)
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if plugin.Path == "" {
		t.Fatalf("expected plugin path to be set")
	}
	if _, err := os.Stat(plugin.Path); err != nil {
		t.Fatalf("installed plugin missing: %v", err)
	}

	plugins, err := store.LoadPlugins()
	if err != nil {
		t.Fatalf("load plugins: %v", err)
	}
	if len(plugins) != 1 {
		t.Fatalf("expected 1 plugin, got %d", len(plugins))
	}

	removed, err := store.RemovePlugin("demo")
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	if removed.Name != "demo" {
		t.Fatalf("expected removed plugin demo, got %q", removed.Name)
	}
	if _, err := os.Stat(plugin.Path); !os.IsNotExist(err) {
		t.Fatalf("expected plugin binary removed, got %v", err)
	}
}

func TestMarketplaceUpsert(t *testing.T) {
	store := NewStore(t.TempDir())
	marketplace := Marketplace{
		Name: "local",
		URL:  "/tmp/market.json",
	}
	if err := store.UpsertMarketplace(marketplace); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	list, err := store.LoadMarketplaces()
	if err != nil {
		t.Fatalf("load marketplaces: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("expected 1 marketplace, got %d", len(list))
	}
	if list[0].Name != "local" {
		t.Fatalf("expected marketplace name local, got %q", list[0].Name)
	}
}

func TestStoreConcurrency(t *testing.T) {
	root := t.TempDir()

	// Create a dummy plugin binary
	bin := filepath.Join(root, "p")
	if err := os.WriteFile(bin, []byte{}, 0o755); err != nil {
		t.Fatalf("write bin: %v", err)
	}

	tests := []struct {
		name    string
		workers int
	}{
		{"SingleWorker", 1},
		{"LowConcurrency", 5},
		{"HighConcurrency", 20},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Isolate each test case in a sub-directory
			subRoot := filepath.Join(root, tc.name)
			subStore := NewStore(subRoot)

			errc := make(chan error, tc.workers)

			for i := 0; i < tc.workers; i++ {
				go func(id int) {
					name := fmt.Sprintf("p%d", id)
					_, err := subStore.InstallFromPath(context.Background(), name, bin, "1.0.0", TypeExecutable)
					errc <- err
				}(i)
			}

			for i := 0; i < tc.workers; i++ {
				if err := <-errc; err != nil {
					t.Errorf("worker failed: %v", err)
				}
			}

			plugins, err := subStore.LoadPlugins()
			if err != nil {
				t.Fatalf("load plugins: %v", err)
			}
			if len(plugins) != tc.workers {
				t.Fatalf("expected %d plugins, got %d", tc.workers, len(plugins))
			}
		})
	}
}

func TestStoreConcurrentUpsert(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root)

	workers := 20
	errc := make(chan error, workers)

	for i := 0; i < workers; i++ {
		go func(id int) {
			err := store.UpsertPlugin(Plugin{
				Name:    "same-plugin",
				Version: fmt.Sprintf("1.0.%d", id),
			})
			errc <- err
		}(i)
	}

	for i := 0; i < workers; i++ {
		if err := <-errc; err != nil {
			t.Errorf("worker failed: %v", err)
		}
	}

	plugins, err := store.LoadPlugins()
	if err != nil {
		t.Fatalf("load plugins: %v", err)
	}
	if len(plugins) != 1 {
		t.Fatalf("expected 1 plugin, got %d", len(plugins))
	}
}

func TestStore_ConcurrentUpsertAndLoadMarketplaces(t *testing.T) {
	store := NewStore(t.TempDir())
	if err := store.UpsertMarketplace(Marketplace{Name: "m", URL: "https://example.com/v0.json"}); err != nil {
		t.Fatal(err)
	}

	// Warm the cache so readers and writers contend on the cached slice.
	if _, err := store.LoadMarketplaces(); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errc := make(chan error, 64)

	for r := 0; r < 8; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				list, err := store.LoadMarketplaces()
				if err != nil {
					errc <- err
					return
				}
				for _, m := range list {
					_ = m.URL
				}
			}
		}()
	}

	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				err := store.UpsertMarketplace(Marketplace{
					Name: "m",
					URL:  fmt.Sprintf("https://example.com/w%d-v%d.json", id, i),
				})
				if err != nil {
					errc <- err
					return
				}
			}
		}(w)
	}

	wg.Wait()
	close(errc)
	for err := range errc {
		t.Fatalf("concurrent marketplace access failed: %v", err)
	}
}

func TestStore_LoadSlicesAreIsolated(t *testing.T) {
	store := NewStore(t.TempDir())
	if err := store.UpsertPlugin(Plugin{Name: "demo", Version: "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertMarketplace(Marketplace{Name: "m", URL: "https://example.com/index.json"}); err != nil {
		t.Fatal(err)
	}

	plugins, err := store.LoadPlugins()
	if err != nil {
		t.Fatal(err)
	}
	plugins[0].Version = "mutated"

	pluginsAgain, err := store.LoadPlugins()
	if err != nil {
		t.Fatal(err)
	}
	if pluginsAgain[0].Version != "1.0.0" {
		t.Fatalf("LoadPlugins returned live cached slice; version=%q", pluginsAgain[0].Version)
	}

	markets, err := store.LoadMarketplaces()
	if err != nil {
		t.Fatal(err)
	}
	markets[0].URL = "https://mutated.invalid"

	marketsAgain, err := store.LoadMarketplaces()
	if err != nil {
		t.Fatal(err)
	}
	if marketsAgain[0].URL != "https://example.com/index.json" {
		t.Fatalf("LoadMarketplaces returned live cached slice; url=%q", marketsAgain[0].URL)
	}
}

func TestStore_UpsertMarketplace_FailedSavePreservesCache(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory permission bits do not restrict writes on Windows")
	}
	root := filepath.Join(t.TempDir(), "root")
	store := NewStore(root)
	if err := store.UpsertMarketplace(Marketplace{Name: "m", URL: "https://example.com/v1.json"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.LoadMarketplaces(); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(root, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o755) })
	if f, err := os.CreateTemp(root, "probe-"); err == nil {
		_ = f.Close()
		t.Skip("read-only directory is still writable (running as root?)")
	}

	if err := store.UpsertMarketplace(Marketplace{Name: "m", URL: "https://example.com/v2.json"}); err == nil {
		t.Fatal("expected UpsertMarketplace to fail on read-only store")
	}

	markets, err := store.LoadMarketplaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(markets) != 1 || markets[0].URL != "https://example.com/v1.json" {
		t.Fatalf("failed UpsertMarketplace corrupted cache: %+v", markets)
	}
}

func TestStoreMovedManagedPlugin(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy=%v", legacy), func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "binary")
			if err := os.WriteFile(src, []byte("test"), 0o755); err != nil {
				t.Fatal(err)
			}
			old := NewStore(filepath.Join(dir, "old"))
			plugin, err := old.InstallFromPath(context.Background(), "demo", src, "", TypeExecutable)
			if err != nil {
				t.Fatal(err)
			}
			if legacy {
				data, err := json.Marshal([]Plugin{plugin})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(old.PluginsFile(), data, 0o644); err != nil {
					t.Fatal(err)
				}
				// A catalog write while the legacy binary is still in its
				// verified store migrates the path to the portable form.
				old = NewStore(old.Root)
				if _, err := old.UpdatePluginMetadata("demo", plugin.InstalledAt, "2", "migrated"); err != nil {
					t.Fatal(err)
				}
			}
			moved := NewStore(filepath.Join(dir, "moved"))
			if err := os.Rename(old.Root, moved.Root); err != nil {
				t.Fatal(err)
			}
			got, err := moved.FindPlugin("demo")
			if err != nil || got == nil || got.Path != moved.PluginPath("demo", TypeExecutable) {
				t.Fatalf("plugin=%+v err=%v", got, err)
			}
			if data, err := os.ReadFile(got.Path); err != nil || string(data) != "test" {
				t.Fatalf("binary=%q err=%v", data, err)
			}
		})
	}
}

func TestReinstallMovedLegacyPluginFromManagedPath(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "binary")
	if err := os.WriteFile(source, []byte("verified binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := NewStore(filepath.Join(dir, "old"))
	plugin, err := old.InstallFromPath(context.Background(), "demo", source, "1.2.3", TypeExecutable)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := json.Marshal([]Plugin{plugin})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old.PluginsFile(), legacy, 0o644); err != nil {
		t.Fatal(err)
	}
	moved := NewStore(filepath.Join(dir, "moved"))
	if err := os.Rename(old.Root, moved.Root); err != nil {
		t.Fatal(err)
	}
	managed := moved.PluginPath("demo", TypeExecutable)
	if _, err := moved.InstallFromPath(context.Background(), "demo", managed, "1.2.3", TypeExecutable); err != nil {
		t.Fatal(err)
	}
	got, err := NewStore(moved.Root).FindPlugin("demo")
	if err != nil || got == nil || got.Path != managed || got.Version != "1.2.3" {
		t.Fatalf("plugin=%+v err=%v", got, err)
	}
	data, err := os.ReadFile(managed)
	if err != nil || string(data) != "verified binary" {
		t.Fatalf("binary=%q err=%v", data, err)
	}
}

func TestStoreMissingExternalPluginDoesNotReanchor(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(filepath.Join(dir, "store"))
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	external := filepath.Join(dir, "other", "plugins", "demo")
	plugin := Plugin{Name: "demo", Path: external, Source: "external", InstalledAt: time.Now(), Type: TypeExecutable}
	data, err := json.Marshal([]Plugin{plugin})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.PluginsFile(), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.PluginPath("demo", TypeExecutable), []byte("lookalike"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := NewStore(store.Root).FindPlugin("demo")
	if runtime.GOOS == "windows" {
		if got != nil || err == nil {
			t.Fatalf("ambiguous external path accepted: plugin=%+v err=%v", got, err)
		}
		return
	}
	if err != nil || got == nil || got.Path != external {
		t.Fatalf("plugin=%+v err=%v", got, err)
	}
}

func TestRemovePluginRetainsCatalogOnDeletionFailure(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(filepath.Join(dir, "store"))
	src := filepath.Join(dir, "source")
	if err := os.WriteFile(src, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	plugin, err := store.InstallFromPath(context.Background(), "demo", src, "", TypeExecutable)
	if err != nil {
		t.Fatal(err)
	}
	// A nonempty directory at the plugin path makes deletion fail on every
	// supported platform (including tests running as privileged users).
	if err := os.Remove(plugin.Path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(plugin.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(plugin.Path, "held")
	if err := os.WriteFile(child, []byte("held"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RemovePlugin("demo"); err == nil {
		t.Fatal("expected deletion to fail")
	}
	if got, err := NewStore(store.Root).FindPlugin("demo"); err != nil || got == nil {
		t.Fatalf("catalog lost plugin: %+v, %v", got, err)
	}
	if err := os.Remove(child); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(plugin.Path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plugin.Path, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RemovePlugin("demo"); err != nil {
		t.Fatal(err)
	}
	if got, err := NewStore(store.Root).FindPlugin("demo"); err != nil || got != nil {
		t.Fatalf("plugin still registered: %+v, %v", got, err)
	}
}

func TestUpdatePluginMetadataUnchangedWritesNothing(t *testing.T) {
	store := NewStore(t.TempDir())
	installedAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	// Compact JSON differs from what a save would write.
	catalog := `[{"name":"demo","version":"1.0.0","description":"Demo","installed_at":"2026-01-02T03:04:05Z"}]`
	writeTestFile(t, store.PluginsFile(), catalog)
	writeTestFile(t, store.LockFile(), "")
	if runtime.GOOS != "windows" {
		if err := os.Chmod(store.Root, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(store.Root, 0o700) })
	}

	for _, values := range [][2]string{{"1.0.0", "Demo"}, {"", ""}} {
		updated, err := store.UpdatePluginMetadata("demo", installedAt, values[0], values[1])
		if err != nil || !updated {
			t.Fatalf("update %q = %v, %v; want true, nil", values, updated, err)
		}
	}
	if got, err := os.ReadFile(store.PluginsFile()); err != nil || string(got) != catalog {
		t.Fatalf("catalog = %q, %v; want it untouched", got, err)
	}
}

func TestDamagedCatalogNamesFileAndIsKept(t *testing.T) {
	for _, tc := range []struct{ name, content, want string }{
		{"empty", "", "is empty"},
		{"cut short", `[{"name":`, "is not valid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := NewStore(t.TempDir())
			if err := store.Ensure(); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, store.PluginsFile(), tc.content)
			writeTestFile(t, store.MarketplacesFile(), tc.content)

			check := func(path string, err error) {
				t.Helper()
				for _, want := range []string{path + " " + tc.want, "restore it from a backup", "move it aside"} {
					if err == nil || !strings.Contains(err.Error(), want) {
						t.Fatalf("error = %v; want it to contain %q", err, want)
					}
				}
				if got, readErr := os.ReadFile(path); readErr != nil || string(got) != tc.content {
					t.Fatalf("%s = %q, %v; want it kept", path, got, readErr)
				}
			}
			_, err := store.LoadPlugins()
			check(store.PluginsFile(), err)
			_, err = store.RemovePlugin("demo")
			check(store.PluginsFile(), err)
			check(store.PluginsFile(), store.UpsertPlugin(Plugin{Name: "demo"}))
			_, err = store.LoadMarketplaces()
			check(store.MarketplacesFile(), err)
		})
	}
}

func TestCatalogSaveMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits and symlinks")
	}
	store := NewStore(t.TempDir())
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	// A wider mode is narrowed, and a symlink is replaced, not followed.
	target := filepath.Join(t.TempDir(), "elsewhere.json")
	writeTestFile(t, target, "[]")
	if err := os.Symlink(target, store.PluginsFile()); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, store.MarketplacesFile(), "[]")
	if err := os.Chmod(store.MarketplacesFile(), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := store.UpsertPlugin(Plugin{Name: "demo"}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertMarketplace(Marketplace{Name: "main", URL: "https://example.com/index.json"}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{store.PluginsFile(), store.MarketplacesFile()} {
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode() != 0o600 {
			t.Errorf("%s mode = %v, want -rw-------", path, info.Mode())
		}
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "[]" {
		t.Errorf("symlink target = %q, %v; want it untouched", got, err)
	}
}

func TestStoreCacheInvalidatesOnSameMtimeReplacement(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	if err := store.UpsertPlugin(Plugin{Name: "alpha", Version: "1.0.0"}); err != nil {
		t.Fatal(err)
	}

	// Prime cache and capture original mtime.
	first, err := store.LoadPlugins()
	if err != nil || len(first) != 1 || first[0].Version != "1.0.0" {
		t.Fatalf("first LoadPlugins = %+v, err=%v", first, err)
	}
	origInfo, err := os.Stat(store.PluginsFile())
	if err != nil {
		t.Fatal(err)
	}

	// Atomically replace plugins.json from another Store with the exact same mtime.
	other := NewStore(dir)
	if err := other.UpsertPlugin(Plugin{Name: "alpha", Version: "2.0.0"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(store.PluginsFile(), origInfo.ModTime(), origInfo.ModTime()); err != nil {
		t.Fatal(err)
	}

	second, err := store.LoadPlugins()
	if err != nil || len(second) != 1 || second[0].Version != "2.0.0" {
		t.Fatalf("second LoadPlugins = %+v, err=%v; want version 2.0.0", second, err)
	}

	// Removing plugins.json clears the cache so a recreated file with the same
	// mtime does not return stale cached data.
	if err := os.Remove(store.PluginsFile()); err != nil {
		t.Fatal(err)
	}
	empty, err := store.LoadPlugins()
	if err != nil || len(empty) != 0 {
		t.Fatalf("after remove LoadPlugins = %+v, err=%v; want empty", empty, err)
	}
}
