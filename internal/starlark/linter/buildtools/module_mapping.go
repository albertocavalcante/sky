package buildtools

import (
	"errors"
	"os"
	"strings"

	"github.com/bazelbuild/buildtools/build"
	"github.com/bazelbuild/buildtools/edit/bzlmod"
	"github.com/bazelbuild/buildtools/labels"
	"github.com/bazelbuild/buildtools/tables"
	"github.com/bazelbuild/buildtools/warn"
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
		file, err := build.ParseModule(path, data)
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
	for _, finding := range findings {
		if finding == nil {
			continue
		}
		// Upstream's diagnostics quote the suggested load label.
		if start := strings.Index(finding.Message, `"@`); start >= 0 {
			if end := strings.IndexByte(finding.Message[start+1:], '"'); end >= 0 {
				end += start + 1
				old := finding.Message[start+1 : end]
				finding.Message = finding.Message[:start+1] + mapLabel(old) + finding.Message[end:]
			}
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
						unsafeLoads[load] = true
						break
					}
				}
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
