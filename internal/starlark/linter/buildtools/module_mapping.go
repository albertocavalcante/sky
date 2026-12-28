package buildtools

import (
	"errors"
	"os"
	"slices"
	"strings"

	"github.com/bazel-contrib/buildtools/v10/build"
	"github.com/bazel-contrib/buildtools/v10/edit/bzlmod"
	"github.com/bazel-contrib/buildtools/v10/labels"
	"github.com/bazel-contrib/buildtools/v10/tables"
	"github.com/bazel-contrib/buildtools/v10/warn"

	"github.com/albertocavalcante/sky/internal/starlark/parsecompat"
)

// mappedExternalFindings avoids buildtools' process-global module mapping. Each
// check reads its own workspace snapshot and calculates the apparent names.
func mappedExternalFindings(f *build.File, readFile func(string) ([]byte, error), check func(*build.File, *warn.FileReader) []*warn.LinterFinding) []*warn.LinterFinding {
	findings := check(f, nil)
	if len(findings) == 0 {
		return findings
	}
	invalid := false
	mapping := bzlmod.ExtractModuleToApparentNameMapping(func(path string) *build.File {
		data, err := readFile(path)
		if err != nil {
			if path != "MODULE.bazel" || !errors.Is(err, os.ErrNotExist) {
				invalid = true
			}
			return nil
		}
		file, err := parsecompat.Parse(build.TypeModule, path, data)
		if err != nil {
			invalid = true
			return nil
		}
		return file
	})
	mapLabel := func(s string) string {
		if !strings.HasPrefix(s, "@") {
			return s
		}
		label := labels.Parse(s)
		name := mapping(label.Repository)
		if name == "" {
			name = tables.ModuleToLegacyRepoName[label.Repository]
		}
		if name != "" {
			label.Repository = name
		}
		return label.Format()
	}
	mappedLoads := make(map[*build.LoadStmt]*build.LoadStmt)
	unsafeLoads := make(map[*build.LoadStmt]bool)
	loaded := make(map[*build.LoadStmt]bool) // the file has the mapped load already
	for _, finding := range findings {
		if finding == nil {
			continue
		}
		// Upstream's diagnostics quote the suggested load label.
		if start, end, ok := loadLabel(finding.Message); ok {
			finding.Message = finding.Message[:start] + mapLabel(finding.Message[start:end]) + finding.Message[end:]
		}
		if invalid {
			finding.Message += " (workspace module mapping unavailable; verify the load label)"
			finding.Replacement = nil
			continue
		}
		for i := range finding.Replacement {
			load, ok := finding.Replacement[i].New.(*build.LoadStmt)
			if !ok {
				continue
			}
			if unsafeLoads[load] {
				finding.Replacement = nil
				break
			}
			if mappedLoad, ok := mappedLoads[load]; ok {
				finding.Replacement[i].New = mappedLoad
				continue
			}
			mapped := mapLabel(load.Module.Value)
			if mapped != load.Module.Value {
				if finding.Replacement[i].Old != nil {
					if _, ok := (*finding.Replacement[i].Old).(*build.LoadStmt); ok {
						unsafeLoads[load] = true
					}
				}
				for _, stmt := range f.Stmt {
					if old, ok := stmt.(*build.LoadStmt); ok && old.Module.Value == mapped {
						loaded[load] = loadsAll(old, load)
						unsafeLoads[load] = !loaded[load]
						break
					}
				}
			}
			if loaded[load] {
				finding.Replacement = slices.Delete(finding.Replacement, i, i+1)
				break
			}
			if unsafeLoads[load] {
				finding.Replacement = nil
				break
			}
			copyLoad, copyModule := *load, *load.Module
			copyModule.Value, copyModule.Token = mapped, ""
			copyLoad.Module = &copyModule
			mappedLoads[load] = &copyLoad
			finding.Replacement[i].New = &copyLoad
		}
	}
	return findings
}

// loadLabel returns the bounds of the load label that a finding suggests.
func loadLabel(message string) (start, end int, ok bool) {
	_, label, ok := strings.Cut(message, `loaded from "`)
	if !ok {
		return 0, 0, false
	}
	start = len(message) - len(label)
	n := strings.IndexByte(label, '"')
	return start, start + n, n >= 0
}

// loadsAll reports whether old loads each symbol of load under the same name.
func loadsAll(old, load *build.LoadStmt) bool {
	names := make(map[string]bool)
	for i, from := range old.From {
		if from.Name == old.To[i].Name {
			names[from.Name] = true
		}
	}
	return !slices.ContainsFunc(load.To, func(to *build.Ident) bool { return !names[to.Name] })
}
