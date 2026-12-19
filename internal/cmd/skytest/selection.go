package skytest

import (
	"fmt"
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

// unmatchedSelectors returns the selectors that did not run any test: either
// no discovered file is covered by the selector, or none of those files has a
// test with that name (a parametrized test_x[case] satisfies test_x).
func unmatchedSelectors(result *tester.RunResult, selectors []selector) []selector {
	var missing []selector
	for _, s := range selectors {
		if !selectorMatched(result, s) {
			missing = append(missing, s)
		}
	}
	return missing
}

func selectorMatched(result *tester.RunResult, s selector) bool {
	for _, fr := range result.Files {
		if !s.covers(fr.File) {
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
