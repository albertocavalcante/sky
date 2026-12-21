package plugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/flock"
)

// Store manages the on-disk plugin catalog and marketplace list.
type Store struct {
	Root string

	mu                  sync.Mutex
	cachedPlugins       []Plugin
	pluginsModTime      time.Time
	cachedMarketplaces  []Marketplace
	marketplacesModTime time.Time
}

// NewStore creates a store rooted at the provided path.
// A relative root is anchored to the current directory once, here, so the
// paths persisted in the catalog never depend on the working directory later.
func NewStore(root string) *Store {
	return &Store{Root: absRoot(root)}
}

func absRoot(root string) string {
	if abs, err := filepath.Abs(root); err == nil {
		return abs
	}
	return root
}

// DefaultStore creates a store in the user config directory.
func DefaultStore() (*Store, error) {
	if override := os.Getenv("SKY_CONFIG_DIR"); override != "" {
		return NewStore(override), nil
	}

	base, err := os.UserConfigDir()
	if err != nil {
		return nil, fmt.Errorf("config dir: %w", err)
	}
	return NewStore(filepath.Join(base, "sky")), nil
}

// Ensure creates the config directories if needed.
func (s *Store) Ensure() error {
	if err := os.MkdirAll(s.Root, 0o755); err != nil {
		return fmt.Errorf("config dir: %w", err)
	}
	if err := os.MkdirAll(s.PluginsDir(), 0o755); err != nil {
		return fmt.Errorf("plugins dir: %w", err)
	}
	return nil
}

// PluginsDir returns the plugin binaries directory.
func (s *Store) PluginsDir() string {
	return filepath.Join(s.Root, "plugins")
}

// PluginsFile returns the plugins catalog path.
func (s *Store) PluginsFile() string {
	return filepath.Join(s.Root, "plugins.json")
}

// MarketplacesFile returns the marketplace catalog path.
func (s *Store) MarketplacesFile() string {
	return filepath.Join(s.Root, "marketplaces.json")
}

// LockFile returns the path to the lock file.
func (s *Store) LockFile() string {
	return filepath.Join(s.Root, "lock")
}

// withWriteLock executes the provided function while holding an exclusive write lock
// on the store. It ensures the store's root directory exists before acquiring the lock.
func (s *Store) withWriteLock(fn func() error) error {
	if err := s.Ensure(); err != nil {
		return err
	}

	fileLock := flock.New(s.LockFile())
	if err := fileLock.Lock(); err != nil {
		return fmt.Errorf("acquire write lock: %w", err)
	}
	defer func() { _ = fileLock.Unlock() }()

	return fn()
}

// withReadLock executes the provided function while holding a shared read lock
// on the store. It ensures the store's root directory exists before acquiring the lock.
func (s *Store) withReadLock(fn func() error) error {
	if err := s.Ensure(); err != nil {
		return err
	}

	fileLock := flock.New(s.LockFile())
	if err := fileLock.RLock(); err != nil {
		return fmt.Errorf("acquire read lock: %w", err)
	}
	defer func() { _ = fileLock.Unlock() }()

	return fn()
}

// PluginPath returns the expected binary path for a plugin type.
func (s *Store) PluginPath(name string, pluginType PluginType) string {
	filename := name
	if pluginType == TypeWasm {
		filename = name + ".wasm"
	}
	return filepath.Join(s.PluginsDir(), filename)
}

// LoadPlugins loads the installed plugins list, acquiring a read lock.
func (s *Store) LoadPlugins() ([]Plugin, error) {
	var plugins []Plugin
	err := s.withReadLock(func() error {
		var loadErr error
		plugins, loadErr = s.loadPluginsNL()
		return loadErr
	})
	if err != nil {
		return nil, err
	}
	return plugins, nil
}

// loadPluginsNL loads the installed plugins list without acquiring a lock.
// It uses an in-memory cache keyed on the file's modification time to avoid
// repeated file I/O and JSON parsing when the data has not changed.
func (s *Store) loadPluginsNL() ([]Plugin, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	info, err := os.Stat(s.PluginsFile())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []Plugin{}, nil
		}
		return nil, fmt.Errorf("load plugins: %w", err)
	}

	if s.cachedPlugins != nil && info.ModTime().Equal(s.pluginsModTime) {
		return clonePlugins(s.cachedPlugins), nil
	}

	var plugins []Plugin
	if err := readJSON(s.PluginsFile(), &plugins); err != nil {
		return nil, fmt.Errorf("load plugins: %w", err)
	}
	if plugins == nil {
		plugins = []Plugin{}
	}
	for i := range plugins {
		if plugins[i].Type == "" {
			plugins[i].Type = TypeExecutable
		}
		// A relative path written by an older version would resolve against
		// the working directory (and could run a lookalike binary); keep only
		// its file name and anchor it in this store's plugins directory.
		p := plugins[i].Path
		if p != "" && !filepath.IsAbs(p) {
			plugins[i].Path = filepath.Join(s.PluginsDir(), filepath.Base(p))
		} else if p != "" && !plugins[i].External && !plugins[i].InstalledAt.IsZero() &&
			plugins[i].Source != "" && ValidateName(plugins[i].Name) == nil {
			// Legacy installer records had a timestamp, source and absolute
			// destination. Migrate a missing managed destination after a
			// store move; explicit external registrations remain absolute.
			expected := s.PluginPath(plugins[i].Name, plugins[i].EffectiveType())
			if filepath.Base(filepath.Dir(p)) == "plugins" && filepath.Base(p) == filepath.Base(expected) {
				if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
					plugins[i].Path = expected
				}
			}
		}
	}
	sort.Slice(plugins, func(i, j int) bool {
		return plugins[i].Name < plugins[j].Name
	})

	s.cachedPlugins = plugins
	s.pluginsModTime = info.ModTime()
	return clonePlugins(plugins), nil
}

func clonePlugins(src []Plugin) []Plugin {
	out := make([]Plugin, len(src))
	copy(out, src)
	return out
}

func cloneMarketplaces(src []Marketplace) []Marketplace {
	out := make([]Marketplace, len(src))
	copy(out, src)
	return out
}

// savePlugins persists the plugin list and invalidates the cache.
func (s *Store) savePlugins(plugins []Plugin) error {
	if err := s.Ensure(); err != nil {
		return err
	}
	catalog := clonePlugins(plugins)
	for i := range catalog {
		p := catalog[i].Path
		if p == "" || catalog[i].External {
			continue
		}
		if s.ownsBinary(p) && filepath.Base(p) == filepath.Base(s.PluginPath(catalog[i].Name, catalog[i].EffectiveType())) {
			catalog[i].Path = filepath.Base(p)
		} else if filepath.IsAbs(p) {
			catalog[i].External = true
		}
	}
	if err := writeJSON(s.PluginsFile(), catalog); err != nil {
		return err
	}
	s.mu.Lock()
	s.cachedPlugins = nil
	s.pluginsModTime = time.Time{}
	s.mu.Unlock()
	return nil
}

// UpsertPlugin inserts or replaces a plugin entry.
func (s *Store) UpsertPlugin(plugin Plugin) error {
	return s.withWriteLock(func() error {
		return s.upsertPluginNL(plugin)
	})
}

// upsertPluginNL upserts a plugin; the caller must hold the write lock.
func (s *Store) upsertPluginNL(plugin Plugin) error {
	if err := ValidateName(plugin.Name); err != nil {
		return err
	}

	plugins, err := s.loadPluginsNL()
	if err != nil {
		return err
	}

	// Work on a copy: plugins may be the cached slice, which must not change
	// if the save below fails.
	plugins = append([]Plugin(nil), plugins...)
	replaced := false
	for i := range plugins {
		if plugins[i].Name == plugin.Name {
			plugins[i] = plugin
			replaced = true
			break
		}
	}
	if !replaced {
		plugins = append(plugins, plugin)
	}
	return s.savePlugins(plugins)
}

// FindPlugin returns the plugin entry if installed.
func (s *Store) FindPlugin(name string) (*Plugin, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}

	plugins, err := s.LoadPlugins()
	if err != nil {
		return nil, err
	}
	for _, plugin := range plugins {
		if plugin.Name == name {
			found := plugin
			if found.Path == "" {
				found.Path = s.PluginPath(found.Name, found.EffectiveType())
			}
			return &found, nil
		}
	}
	return nil, nil
}

// RemovePlugin removes a plugin entry and its binary.
func (s *Store) RemovePlugin(name string) (*Plugin, error) {
	var removed *Plugin
	err := s.withWriteLock(func() error {
		if err := ValidateName(name); err != nil {
			return err
		}

		plugins, err := s.loadPluginsNL()
		if err != nil {
			return err
		}

		remaining := make([]Plugin, 0, len(plugins))
		for _, plugin := range plugins {
			if plugin.Name == name {
				copy := plugin
				removed = &copy
				continue
			}
			remaining = append(remaining, plugin)
		}

		if removed == nil {
			return fmt.Errorf("plugin %q not installed", name)
		}

		if err := s.savePlugins(remaining); err != nil {
			return err
		}

		if err := os.Remove(s.PluginPath(name, removed.EffectiveType())); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove plugin binary: %w", err)
		}
		return nil
	})
	return removed, err
}

// LoadMarketplaces loads the configured marketplaces, acquiring a read lock.
func (s *Store) LoadMarketplaces() ([]Marketplace, error) {
	var marketplaces []Marketplace
	err := s.withReadLock(func() error {
		var loadErr error
		marketplaces, loadErr = s.loadMarketplacesNL()
		return loadErr
	})
	if err != nil {
		return nil, err
	}
	return marketplaces, nil
}

// loadMarketplacesNL loads the configured marketplaces without acquiring a lock.
// It uses an in-memory cache keyed on the file's modification time to avoid
// repeated file I/O and JSON parsing when the data has not changed.
func (s *Store) loadMarketplacesNL() ([]Marketplace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	info, err := os.Stat(s.MarketplacesFile())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []Marketplace{}, nil
		}
		return nil, fmt.Errorf("load marketplaces: %w", err)
	}

	if s.cachedMarketplaces != nil && info.ModTime().Equal(s.marketplacesModTime) {
		return cloneMarketplaces(s.cachedMarketplaces), nil
	}

	var marketplaces []Marketplace
	if err := readJSON(s.MarketplacesFile(), &marketplaces); err != nil {
		return nil, fmt.Errorf("load marketplaces: %w", err)
	}
	if marketplaces == nil {
		marketplaces = []Marketplace{}
	}
	sort.Slice(marketplaces, func(i, j int) bool {
		return marketplaces[i].Name < marketplaces[j].Name
	})

	s.cachedMarketplaces = marketplaces
	s.marketplacesModTime = info.ModTime()
	return cloneMarketplaces(marketplaces), nil
}

// saveMarketplaces persists the marketplace list and invalidates the cache.
func (s *Store) saveMarketplaces(marketplaces []Marketplace) error {
	if err := s.Ensure(); err != nil {
		return err
	}
	if err := writeJSON(s.MarketplacesFile(), marketplaces); err != nil {
		return err
	}
	s.mu.Lock()
	s.cachedMarketplaces = nil
	s.marketplacesModTime = time.Time{}
	s.mu.Unlock()
	return nil
}

// UpsertMarketplace inserts or replaces a marketplace entry.
func (s *Store) UpsertMarketplace(marketplace Marketplace) error {
	return s.withWriteLock(func() error {
		if err := ValidateName(marketplace.Name); err != nil {
			return err
		}
		if marketplace.URL == "" {
			return fmt.Errorf("marketplace url is required")
		}
		if !isHTTPURL(marketplace.URL) {
			path, err := filepath.Abs(strings.TrimPrefix(marketplace.URL, "file://"))
			if err != nil {
				return fmt.Errorf("marketplace path: %w", err)
			}
			marketplace.URL = path
		}

		marketplaces, err := s.loadMarketplacesNL()
		if err != nil {
			return err
		}

		// Work on a copy so a failed save never mutates cached state.
		marketplaces = cloneMarketplaces(marketplaces)
		replaced := false
		for i := range marketplaces {
			if marketplaces[i].Name == marketplace.Name {
				marketplaces[i] = marketplace
				replaced = true
				break
			}
		}
		if !replaced {
			marketplaces = append(marketplaces, marketplace)
		}
		return s.saveMarketplaces(marketplaces)
	})
}

// RemoveMarketplace removes a marketplace entry.
func (s *Store) RemoveMarketplace(name string) (*Marketplace, error) {
	var removed *Marketplace
	err := s.withWriteLock(func() error {
		if err := ValidateName(name); err != nil {
			return err
		}

		marketplaces, err := s.loadMarketplacesNL()
		if err != nil {
			return err
		}

		remaining := make([]Marketplace, 0, len(marketplaces))
		for _, marketplace := range marketplaces {
			if marketplace.Name == name {
				copy := marketplace
				removed = &copy
				continue
			}
			remaining = append(remaining, marketplace)
		}

		if removed == nil {
			return fmt.Errorf("marketplace %q not configured", name)
		}

		return s.saveMarketplaces(remaining)
	})
	return removed, err
}

func readJSON(path string, target any) error {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer func() { _ = f.Close() }()
	return json.NewDecoder(f).Decode(target)
}

func writeJSON(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*.json")
	if err != nil {
		return err
	}

	cleaned := false
	defer func() {
		if cleaned {
			return
		}
		_ = os.Remove(tmp.Name())
	}()

	encoder := json.NewEncoder(tmp)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	cleaned = true
	return nil
}

// UpdatePluginMetadata sets the version and description of an installed plugin,
// but only if the entry is still the installation identified by installedAt.
// It reports false (without error) when the plugin was removed or reinstalled
// in the meantime, so a stale inspection never resurrects an old entry.
func (s *Store) UpdatePluginMetadata(name string, installedAt time.Time, version, description string) (bool, error) {
	updated := false
	err := s.withWriteLock(func() error {
		cached, err := s.loadPluginsNL()
		if err != nil {
			return err
		}
		for i := range cached {
			if cached[i].Name != name || !cached[i].InstalledAt.Equal(installedAt) {
				continue
			}
			// Copy on write: readers may hold the cached slice, and a failed
			// save must not leave the edit behind in it.
			plugins := append([]Plugin(nil), cached...)
			if version != "" {
				plugins[i].Version = version
			}
			if description != "" {
				plugins[i].Description = description
			}
			if err := s.savePlugins(plugins); err != nil {
				return err
			}
			updated = true
			return nil
		}
		return nil
	})
	return updated, err
}
