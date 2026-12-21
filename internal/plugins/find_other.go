//go:build !windows

package plugins

func (s *Store) storedPluginPath(plugin Plugin) string {
	if plugin.Path != "" {
		return plugin.Path
	}
	return s.PluginPath(plugin.Name, plugin.EffectiveType())
}

func (s *Store) findPlugin(name string) (*Plugin, error) {
	plugins, err := s.LoadPlugins()
	if err != nil {
		return nil, err
	}
	for _, plugin := range plugins {
		if plugin.Name == name {
			plugin.Path = s.storedPluginPath(plugin)
			return &plugin, nil
		}
	}
	return nil, nil
}
