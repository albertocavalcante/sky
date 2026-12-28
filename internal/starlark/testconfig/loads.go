// Package testconfig constructs the host-aware load options for Starlark test sessions.
package testconfig

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/repository"
	"github.com/albertocavalcante/sky/internal/starlark/tester"
)

// ResolveLoadOptions validates configured repository mappings and applies
// explicit overrides. Configured paths are relative to configDir.
func ResolveLoadOptions(configured map[string]string, configDir string, explicit map[string]string) (tester.LoadOptions, error) {
	repos := make(map[string]string, len(configured)+len(explicit))
	for name, dir := range configured {
		if dir != "" && !filepath.IsAbs(dir) {
			dir = filepath.Join(configDir, dir)
		}
		repos[name] = dir
	}
	maps.Copy(repos, explicit)
	for name, dir := range repos {
		if !repoName.MatchString(name) {
			return tester.LoadOptions{}, fmt.Errorf("invalid repository name %q (write it without \"@\")", name)
		}
		info, err := os.Stat(dir)
		if err != nil {
			return tester.LoadOptions{}, fmt.Errorf("repository %q: %w", name, err)
		}
		if !info.IsDir() {
			return tester.LoadOptions{}, fmt.Errorf("repository %q: %s is not a directory", name, dir)
		}
	}
	return tester.LoadOptions{
		Markers:      repository.Markers("bazel"),
		PackageFiles: repository.PackageFiles("bazel"),
		Repos:        repos,
		RepoName:     repository.BazelName,
	}, nil
}

var repoName = regexp.MustCompile(`^[A-Za-z0-9_.+~-]+$`)
