package skytest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/tester"
)

// selector is one "path::test_name" argument: run only the test named name in
// the file path, or in every test file found under path when it is a directory.
type selector struct {
	path string // as given on the command line, without the "::name" suffix
	name string
}

// parseSelectors splits command-line paths into the plain paths to discover
// test files from and the "::name" selectors they carry. An empty path before
// "::" means the current directory.
func parseSelectors(args []string) (paths []string, selectors []selector, err error) {
	for _, arg := range args {
		path, name, ok := strings.Cut(arg, "::")
		if !ok {
			paths = append(paths, arg)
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

// covers reports whether the selector applies to file: the same file, or a
// file below the selector's directory.
func (s selector) covers(file string) bool {
	sel, err1 := filepath.Abs(s.path)
	f, err2 := filepath.Abs(file)
	if err1 != nil || err2 != nil {
		return s.path == file
	}
	if sel == f {
		return true
	}
	rel, err := filepath.Rel(sel, f)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// testNamesFor returns the test names selected for file, or nil when no
// selector applies (meaning: run everything the other filters allow).
func testNamesFor(file string, selectors []selector) []string {
	var names []string
	for _, s := range selectors {
		if s.covers(file) {
			names = append(names, s.name)
		}
	}
	return names
}

// selectionInput is what checkSelection needs to judge a run.
type selectionInput struct {
	Files      []string // every test file that was meant to run
	Paths      []string // command-line paths used to discover Files
	Selectors  []selector
	Filter     string // -k
	Marker     string // -m
	Recursive  bool   // -r
	AllowEmpty bool   // -allow-empty: a -k/-m filter matching nothing is fine
}

// checkSelection returns one message for every requested selection that ran
// no test, and whether the run is an error. A run with neither a filter nor a
// selector may legitimately contain no tests (a file without test functions
// passes). A selector is only judged when every file it covers actually ran:
// fail-fast may have stopped before reaching them.
func checkSelection(result *tester.RunResult, in selectionInput) (problems, notes []string) {
	for _, s := range in.Selectors {
		covered := coveredFiles(s, in.Files)
		if len(covered) == 0 {
			problems = append(problems, fmt.Sprintf("no test files found for selector %s::%s", s.path, s.name))
			continue
		}
		if !allRan(result, covered) || selectorMatched(result, s) {
			continue
		}
		msg := fmt.Sprintf("no test named %q found in %s", s.name, s.path)
		if in.Filter != "" || in.Marker != "" {
			msg += " (the -k/-m filter also applies and may have excluded it)"
		}
		if info, err := os.Stat(s.path); err == nil && info.IsDir() && !in.Recursive {
			msg += "; only the directory itself was searched, use -r to include subdirectories"
		}
		problems = append(problems, msg)
	}
	if (in.Filter != "" || in.Marker != "") && len(in.Selectors) == 0 && countTests(result) == 0 {
		if in.AllowEmpty {
			notes = append(notes, "no tests matched the -k/-m filter (allowed by -allow-empty)")
		} else {
			problems = append(problems, "no tests matched the -k/-m filter (use -allow-empty if an empty selection is expected, for example in a CI shard)")
		}
	}
	return problems, notes
}

func coveredFiles(s selector, files []string) []string {
	var out []string
	for _, f := range files {
		if s.covers(f) {
			out = append(out, f)
		}
	}
	return out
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

func selectorMatched(result *tester.RunResult, s selector) bool {
	for _, fr := range result.Files {
		if !s.covers(fr.Path) {
			continue
		}
		for _, t := range fr.Tests {
			base, _, _ := strings.Cut(t.Name, "[")
			if t.Name == s.name || base == s.name {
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
