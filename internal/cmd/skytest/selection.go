package skytest

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/tester"
)

// selector is one path argument, optionally restricted to a test name.
type selector struct {
	path string // as given on the command line, without the "::name" suffix
	name string // empty for an unrestricted path
}

// parseSelectors splits command-line paths into the plain paths to discover
// test files from and the "::name" selectors they carry. An empty path before
// "::" means the current directory.
func parseSelectors(args []string) (paths []string, selectors []selector, err error) {
	for _, arg := range args {
		path, name, ok := strings.Cut(arg, "::")
		if !ok {
			paths = append(paths, arg)
			selectors = append(selectors, selector{path: arg})
			continue
		}
		if name == "" {
			return nil, nil, fmt.Errorf("invalid test selector %q: missing test name after \"::\"", arg)
		}
		if path == "" {
			path = "."
		}
		if _, statErr := os.Stat(path); statErr != nil && strings.ContainsAny(path, "*?[") {
			return nil, nil, fmt.Errorf("invalid test selector %q: glob patterns are not supported before \"::\"; name the file or directory", arg)
		}
		selectors = append(selectors, selector{path: path, name: name})
		paths = append(paths, path)
	}
	return paths, selectors, nil
}

// Per-file restrictions are keyed by absolute path so watch events and
// different spellings on the command line select the same tests.
type testNames map[string][]string

// selectionInput is what checkSelection needs to judge a run.
type selectionInput struct {
	Paths        []string // discovery roots for the watcher
	Selectors    []selector
	Matches      map[string][]string // files discovered by each argument's path
	Names        testNames
	Filter       string   // -k
	Marker       string   // -m
	Recursive    bool     // -r
	AllowEmpty   bool     // -allow-empty: a -k/-m filter or a path matching nothing is fine
	Empty        []string // emptyPaths of a run that is not watching
	Prefix       string
	PrefixConfig string // config supplying Prefix, empty for a CLI override
}

// discover expands each distinct path once. Use the actual matches for both
// execution and validation: a directory need not select every file below it.
func (in *selectionInput) discover(onSkip func(string)) ([]string, error) {
	var files []string
	matches := make(map[string][]string)
	names := make(testNames)
	for _, s := range in.Selectors {
		found, ok := matches[s.path]
		if !ok {
			var err error
			found, err = tester.ExpandPathsFunc([]string{s.path}, nil, in.Recursive, onSkip)
			if err != nil {
				return nil, err
			}
			matches[s.path] = found
		}
		for _, file := range found {
			key := absolute(file)
			current, seen := names[key]
			if !seen {
				files = append(files, file)
			}
			// A present nil slice means a plain path already selected all tests.
			if s.name == "" {
				names[key] = nil
			} else if !seen || current != nil {
				names[key] = append(current, s.name)
			}
		}
	}
	in.Matches, in.Names = matches, names
	return files, nil
}

// emptyPaths returns the plain path arguments that matched no test file.
func (in *selectionInput) emptyPaths() []string {
	var empty []string
	for _, s := range in.Selectors {
		if s.name == "" && len(in.Matches[s.path]) == 0 && !slices.Contains(empty, s.path) {
			empty = append(empty, s.path)
		}
	}
	return empty
}

// emptyPathMessage says that path matched no test file.
func (in *selectionInput) emptyPathMessage(path string) string {
	return fmt.Sprintf("no test files found in %s", path) + in.recursiveHint(path)
}

// recursiveHint suggests -r for a directory whose subdirectories were not searched.
func (in *selectionInput) recursiveHint(path string) string {
	if info, err := os.Stat(path); err == nil && info.IsDir() && !in.Recursive {
		return "; only the directory itself was searched, use -r to include subdirectories"
	}
	return ""
}

// checkSelection returns one message for every requested selection that ran
// no test, and whether the run is an error. A run with neither a filter nor a
// selector may legitimately contain no tests (a file without test functions
// passes), but every path of a run must match a test file. A selector is only judged when every file it covers actually ran:
// fail-fast may have stopped before reaching them.
func checkSelection(result *tester.RunResult, in selectionInput) (problems, notes []string) {
	hasNamed := false
	for _, s := range in.Selectors {
		if s.name == "" {
			continue
		}
		hasNamed = true
		covered := in.Matches[s.path]
		if len(covered) == 0 {
			problems = append(problems, fmt.Sprintf("no test files found for selector %s::%s", s.path, s.name))
			continue
		}
		if !allRan(result, covered) || selectorMatched(result, s.name, covered) {
			continue
		}
		msg := fmt.Sprintf("no test named %q found in %s", s.name, s.path)
		if in.Filter != "" || in.Marker != "" {
			msg += " (the -k/-m filter also applies and may have excluded it)"
		}
		problems = append(problems, msg+in.recursiveHint(s.path))
	}
	for _, path := range in.Empty {
		if in.AllowEmpty {
			notes = append(notes, in.emptyPathMessage(path)+" (allowed by -allow-empty)")
		} else {
			problems = append(problems, in.emptyPathMessage(path))
		}
	}
	if (in.Filter != "" || in.Marker != "") && !hasNamed && countTests(result) == 0 {
		if in.AllowEmpty {
			notes = append(notes, "no tests matched the -k/-m filter (allowed by -allow-empty)")
		} else {
			problems = append(problems, "no tests matched the -k/-m filter (use -allow-empty if an empty selection is expected, for example in a CI shard)")
		}
	}
	if in.Prefix != "" && in.Prefix != "test_" && !hasNamed && in.Filter == "" && in.Marker == "" &&
		len(result.Files) > 0 && countTests(result) == 0 {
		source := "-prefix"
		if in.PrefixConfig != "" {
			source = fmt.Sprintf("%q", in.PrefixConfig)
		}
		notes = append(notes, fmt.Sprintf("no tests found with prefix %q from %s. To run test_ functions, retry with -prefix test_", in.Prefix, source))
	}
	return problems, notes
}

func allRan(result *tester.RunResult, files []string) bool {
	ran := make(map[string]bool, len(result.Files))
	for _, fr := range result.Files {
		if fileErrorOf(fr) == nil {
			ran[absolute(fr.Path)] = true
		}
	}
	for _, f := range files {
		if !ran[absolute(f)] {
			return false
		}
	}
	return true
}

// absolute returns path unchanged when the working directory is unknown.
func absolute(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

func selectorMatched(result *tester.RunResult, name string, files []string) bool {
	covered := make(map[string]bool, len(files))
	for _, file := range files {
		covered[absolute(file)] = true
	}
	for _, fr := range result.Files {
		if !covered[absolute(fr.Path)] {
			continue
		}
		for _, t := range fr.Tests {
			base, _, _ := strings.Cut(t.Name, "[")
			if t.Name == name || base == name {
				return true
			}
		}
	}
	return false
}

// countTests returns the number of tests (including skipped ones) that ran.
func countTests(result *tester.RunResult) int {
	n := 0
	for _, fr := range result.Files {
		n += len(fr.Tests)
	}
	return n
}
