package tester

import (
	"errors"
	"fmt"
	"io/fs"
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

	walkRoot := dir
	if info, err := os.Lstat(dir); err == nil && info.Mode()&os.ModeSymlink != 0 {
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return nil, err
		}
		walkRoot = resolved
	}
	var files []string
	seen := make(map[string]bool)

	walkFn := func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}

		rel, relErr := filepath.Rel(walkRoot, path)
		if relErr != nil {
			return relErr
		}
		displayPath := filepath.Join(dir, rel)
		// Skip directories (unless at root in non-recursive mode). The root
		// is never skipped: naming a directory explicitly always searches it.
		if entry.IsDir() {
			if path == walkRoot {
				return nil
			}
			if !recursive {
				return filepath.SkipDir
			}
			if skipDirName(entry.Name()) {
				if onSkip != nil {
					onSkip(displayPath)
				}
				return filepath.SkipDir
			}
			return nil
		}

		matched, err := matchesPattern(entry.Name(), patterns)
		if err != nil {
			return err
		}
		if !matched || seen[displayPath] {
			return nil
		}

		// Only regular files are safe to read; skip pipes, devices and sockets.
		if entry.Type()&os.ModeSymlink != 0 {
			target, statErr := os.Stat(path)
			// The link may lead to a test, so do not drop it without a word.
			if errors.Is(statErr, fs.ErrPermission) {
				return statErr
			}
			if statErr != nil || !target.Mode().IsRegular() {
				return nil
			}
		} else if !entry.Type().IsRegular() {
			return nil
		}

		files = append(files, displayPath)
		seen[displayPath] = true
		return nil
	}

	// Unlike Walk, WalkDir calls walkFn before it reads a directory, so a skipped
	// one does not have to be readable.
	if err := filepath.WalkDir(walkRoot, walkFn); err != nil {
		return nil, err
	}

	return files, nil
}

// matchesPattern reports whether a file name matches one of the patterns.
func matchesPattern(name string, patterns []string) (bool, error) {
	for _, pattern := range patterns {
		matched, err := filepath.Match(pattern, name)
		if matched || err != nil {
			return matched, err
		}
	}
	return false, nil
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

	add := func(path string) {
		path = filepath.Clean(path)
		if !seen[path] {
			result = append(result, path)
			seen[path] = true
		}
	}
	// Matches have already been expanded: never reinterpret them as patterns.
	expandLiteral := func(path string, explicit bool) error {
		info, err := os.Stat(path)
		if err != nil {
			if explicit {
				if _, lerr := os.Lstat(path); lerr == nil {
					return fmt.Errorf("%s: cannot resolve file: %w", path, err)
				}
				add(path)
			}
			return nil
		}
		if info.IsDir() {
			files, err := DiscoverFilesFunc(path, patterns, recursive, onSkip)
			if err != nil {
				return err
			}
			for _, file := range files {
				add(file)
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			if explicit {
				return fmt.Errorf("%s: not a regular file", path)
			}
			return nil
		}
		add(path)
		return nil
	}
	for _, path := range paths {
		if ClassifyPath(path) == "glob" {
			matches, err := filepath.Glob(path)
			if err != nil {
				return nil, err
			}
			for _, match := range matches {
				if err := expandLiteral(match, false); err != nil {
					return nil, err
				}
			}
		} else if err := expandLiteral(path, true); err != nil {
			return nil, err
		}
	}

	return result, nil
}
