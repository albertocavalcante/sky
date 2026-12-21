package plugins

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// An empty executable path is a legacy entry, whose managed file had no
// extension. Never substitute an unrelated .exe for a missing legacy file.
func (s *Store) storedPluginPath(plugin Plugin) string {
	if plugin.Path != "" {
		return plugin.Path
	}
	if plugin.EffectiveType() == TypeExecutable {
		return filepath.Join(s.PluginsDir(), plugin.Name)
	}
	return s.PluginPath(plugin.Name, plugin.EffectiveType())
}

func (s *Store) findPlugin(name string) (*Plugin, error) {
	var found *Plugin
	err := s.withWriteLock(func() error {
		plugins, err := s.loadPluginsNL()
		if err != nil {
			return err
		}
		for i := range plugins {
			if plugins[i].Name != name {
				continue
			}
			plugin := plugins[i]
			plugin.Path = s.storedPluginPath(plugin)
			legacy := filepath.Join(s.PluginsDir(), name)
			if plugin.EffectiveType() == TypeExecutable && strings.EqualFold(filepath.Clean(plugin.Path), filepath.Clean(legacy)) {
				plugin, err = s.migrateLegacyExecutableNL(plugins, i, s.savePlugins)
				if err != nil {
					return err
				}
			}
			if plugin.EffectiveType() == TypeExecutable && filepath.Ext(plugin.Path) == "" {
				return fmt.Errorf("plugin %q has an extensionless external executable path", name)
			}
			found = &plugin
			break
		}
		return nil
	})
	return found, err
}

// migrateLegacyExecutableNL requires the store write lock. MoveFile refuses
// an existing destination, including a file not owned by this catalog entry.
func (s *Store) migrateLegacyExecutableNL(plugins []Plugin, index int, save func([]Plugin) error) (Plugin, error) {
	plugin := plugins[index]
	old := s.storedPluginPath(plugin)
	info, err := os.Lstat(old)
	if err != nil {
		return Plugin{}, fmt.Errorf("inspect legacy plugin %q: %w", plugin.Name, err)
	}
	if !info.Mode().IsRegular() {
		return Plugin{}, fmt.Errorf("legacy plugin %q is not a regular file", plugin.Name)
	}
	dest := s.PluginPath(plugin.Name, TypeExecutable)
	if err := movePluginNoReplace(old, dest); err != nil {
		return Plugin{}, fmt.Errorf("migrate plugin %q: %w", plugin.Name, err)
	}
	updated := append([]Plugin(nil), plugins...)
	plugin.Path = dest
	updated[index] = plugin
	if err := save(updated); err != nil {
		if rollback := movePluginNoReplace(dest, old); rollback != nil {
			return Plugin{}, errors.Join(fmt.Errorf("save migrated plugin %q: %w", plugin.Name, err), fmt.Errorf("restore legacy plugin: %w", rollback))
		}
		return Plugin{}, fmt.Errorf("save migrated plugin %q: %w", plugin.Name, err)
	}
	return plugin, nil
}

func movePluginNoReplace(from, to string) error {
	old, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	dest, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFile(old, dest)
}
