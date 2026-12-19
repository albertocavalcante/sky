package tester

import (
	"os"
	"path/filepath"
	"strings"
)

// DefaultTestPatterns are the default file patterns for test discovery.
var DefaultTestPatterns = []string{
	"*_test.star",
	"test_*.star",
}

// DiscoverFiles finds test files matching the given patterns in a directory.
// If patterns is empty, uses DefaultTestPatterns.
// If recursive is true, searches subdirectories as well, except hidden
// directories and node_modules; the root itself is always searched.
func DiscoverFiles(dir string, patterns []string, recursive bool) ([]string, error) {
	return DiscoverFilesFunc(dir, patterns, recursive, nil)
}

// DiscoverFilesFunc is DiscoverFiles that calls onSkip (if non-nil) with the
// path of every directory skipped because it is hidden or a dependency tree.
func DiscoverFilesFunc(dir string, patterns []string, recursive bool, onSkip func(string)) ([]string, error) {
	if len(patterns) == 0 {
		patterns = DefaultTestPatterns
	}

	var files []string
	seen := make(map[string]bool)

	walkFn := func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		// Skip directories (unless at root in non-recursive mode). The root
		// is never skipped: naming a directory explicitly always searches it.
		if info.IsDir() {
			if path == dir {
				return nil
			}
			if !recursive {
				return filepath.SkipDir
			}
			if skipDirName(info.Name()) {
				if onSkip != nil {
					onSkip(path)
				}
				return filepath.SkipDir
			}
			return nil
		}

		// Check if file matches any pattern
		base := filepath.Base(path)
		for _, pattern := range patterns {
			matched, err := filepath.Match(pattern, base)
			if err != nil {
				return err
			}
			if matched && !seen[path] {
				files = append(files, path)
				seen[path] = true
				break
			}
		}

		return nil
	}

	if err := filepath.Walk(dir, walkFn); err != nil {
		return nil, err
	}

	return files, nil
}

// skippedDirs are directory names never searched during a walk besides hidden
// ones: they hold third-party code, whose own test files are not this
// project's tests. vendor is deliberately not listed, as a first-party
// vendor/ directory is plausible.
var skippedDirs = map[string]bool{"node_modules": true}

// skipDirName reports whether a directory found while walking is skipped:
// hidden directories (.git, .cache, ...) and dependency directories.
func skipDirName(name string) bool {
	return strings.HasPrefix(name, ".") || skippedDirs[name]
}

// IsTestFile checks if a filename matches test file patterns.
func IsTestFile(filename string, patterns []string) bool {
	if len(patterns) == 0 {
		patterns = DefaultTestPatterns
	}

	base := filepath.Base(filename)
	for _, pattern := range patterns {
		if matched, _ := filepath.Match(pattern, base); matched {
			return true
		}
	}
	return false
}

// ClassifyPath determines how to process a path argument.
// Returns:
//   - "file" if path is a single file
//   - "dir" if path is a directory
//   - "glob" if path contains glob characters
func ClassifyPath(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		// A path that does not exist is a glob if it looks like one, else a
		// file that does not exist (yet). An existing path is always literal.
		if strings.ContainsAny(path, "*?[") {
			return "glob"
		}
		return "file"
	}

	if info.IsDir() {
		return "dir"
	}
	return "file"
}

// ExpandPaths expands a list of paths into test files.
// Handles files, directories, and glob patterns.
func ExpandPaths(paths []string, patterns []string, recursive bool) ([]string, error) {
	return ExpandPathsFunc(paths, patterns, recursive, nil)
}

// ExpandPathsFunc is ExpandPaths that reports skipped directories to onSkip.
func ExpandPathsFunc(paths []string, patterns []string, recursive bool, onSkip func(string)) ([]string, error) {
	if len(patterns) == 0 {
		patterns = DefaultTestPatterns
	}

	var result []string
	seen := make(map[string]bool)

	for _, path := range paths {
		switch ClassifyPath(path) {
		case "glob":
			matches, err := filepath.Glob(path)
			if err != nil {
				return nil, err
			}
			for _, m := range matches {
				if !seen[m] {
					result = append(result, m)
					seen[m] = true
				}
			}

		case "dir":
			files, err := DiscoverFilesFunc(path, patterns, recursive, onSkip)
			if err != nil {
				return nil, err
			}
			for _, f := range files {
				if !seen[f] {
					result = append(result, f)
					seen[f] = true
				}
			}

		default: // file
			if !seen[path] {
				result = append(result, path)
				seen[path] = true
			}
		}
	}

	return result, nil
}
