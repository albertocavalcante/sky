package skytest

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/repository"
	"github.com/albertocavalcante/sky/internal/starlark/tester"
)

// repoFlag collects -repo NAME=DIR. DIR is relative to the current directory.
type repoFlag map[string]string

func (r repoFlag) String() string { return "" }

func (r repoFlag) Set(value string) error {
	name, dir, ok := strings.Cut(value, "=")
	if !ok {
		return fmt.Errorf("want NAME=DIR")
	}
	if _, ok := r[name]; ok {
		return fmt.Errorf("repository %q is mapped twice", name)
	}
	r[name] = dir
	return nil
}

// repoName matches the names Bazel accepts, including canonical ones.
var repoName = regexp.MustCompile(`^[A-Za-z0-9_.+~-]+$`)

// loadOptions combines the mapped repositories of the config file, whose
// directories are relative to configDir, with those of the command line, which
// win. Every directory must exist: a mapping is an explicit request, and a
// typo would otherwise surface only as a failed load.
func loadOptions(configured map[string]string, configDir string, flags repoFlag) (tester.LoadOptions, error) {
	repos := make(map[string]string, len(configured)+len(flags))
	for name, dir := range configured {
		if dir != "" && !filepath.IsAbs(dir) {
			dir = filepath.Join(configDir, dir)
		}
		repos[name] = dir
	}
	for name, dir := range flags {
		repos[name] = dir
	}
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
