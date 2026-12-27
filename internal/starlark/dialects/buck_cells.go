package dialects

import (
	"bufio"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// MappedLoads reads the saved, local subset of Buck2's cell configuration.
// Only the root defines cells. An importing cell can override inherited aliases.
// https://buck2.build/docs/concepts/buckconfig/#cells
func (provider) MappedLoads(dialect, workspace, from string) func(string) string {
	if !strings.EqualFold(dialect, "buck2") || !filepath.IsAbs(workspace) {
		return nil
	}
	rel, err := filepath.Rel(workspace, from)
	if err != nil || !filepath.IsLocal(rel) {
		return nil
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }()
	dir := filepath.Dir(rel)
	project := buckProject(root, dir)
	if project == "" {
		return nil
	}
	cfg, ok := readBuckConfig(root, project, false)
	if !ok {
		return nil
	}
	// Identity is the directory, not any one of its possibly many names.
	dirs := make(map[string]bool, len(cfg.cells))
	// On volumes that normalize Unicode or fold case, two different
	// paths can reach the same directory. Remember actual cell identities.
	existing := make(map[string]os.FileInfo)
	for name, cell := range cfg.cells {
		if !buckName(name) || cell != "." && !safeBuckPath(cell) {
			return nil
		}
		cfg.cells[name] = filepath.Join(project, filepath.FromSlash(cell))
		dir := cfg.cells[name]
		if _, seen := dirs[dir]; !seen {
			if info, err := root.Lstat(dir); err == nil {
				if !info.IsDir() {
					return nil
				}
				existing[dir] = info
			} else if !os.IsNotExist(err) {
				return nil
			}
		}
		dirs[dir] = true
	}
	if !dirs[project] {
		return nil
	}
	for name, origin := range cfg.external {
		cell, ok := cfg.cells[name]
		if !ok {
			return nil
		}
		if origin != "disabled" {
			dirs[cell] = false
		}
	}
	// Pick the innermost cell and never pass through an external root.
	owner := func(folder *os.Root, dir string) string {
		found := ""
		for {
			// Never cross a cell boundary using a second spelling. Distinct
			// directories with similar names remain valid on other volumes.
			if info, err := folder.Lstat(dir); err == nil {
				if !info.IsDir() {
					return ""
				}
				for name, known := range existing {
					if name != dir && os.SameFile(info, known) {
						return ""
					}
				}
			} else if !os.IsNotExist(err) {
				return ""
			}
			local, ok := dirs[dir]
			if ok {
				if !local {
					return ""
				}
				if found == "" {
					found = dir
				}
			}
			if dir == project || dir == "." {
				return found
			}
			dir = filepath.Dir(dir)
		}
	}
	importer := owner(root, dir)
	if importer == "" {
		return nil
	}
	if importer != project {
		local, ok := readBuckConfig(root, importer, true)
		if !ok {
			return nil
		}
		for k, v := range local.aliases {
			cfg.aliases[k] = v
		}
	}
	for alias, target := range cfg.aliases {
		if !buckName(alias) || cfg.cells[target] == "" || cfg.cells[alias] != "" && cfg.cells[alias] != cfg.cells[target] {
			return nil
		}
	}
	return func(module string) string {
		name, rest, ok := strings.Cut(strings.TrimPrefix(module, "@"), "//")
		if !ok || !buckName(name) {
			return ""
		}
		if alias, ok := cfg.aliases[name]; ok {
			name = alias
		}
		cell, ok := cfg.cells[name]
		if !ok || !dirs[cell] {
			return ""
		}
		pkg, file, ok := strings.Cut(rest, ":")
		if !ok || !safeBuckPath(file) || pkg != "" && !safeBuckPath(pkg) {
			return ""
		}
		candidate := filepath.Join(cell, filepath.FromSlash(pkg), filepath.FromSlash(file))
		folder, err := os.OpenRoot(workspace)
		if err != nil {
			return ""
		}
		defer func() { _ = folder.Close() }()
		if owner(folder, filepath.Dir(candidate)) != cell {
			return ""
		}
		return filepath.Join(workspace, candidate)
	}
}

// buckProject selects the outermost .buckconfig at or below the last
// .buckroot on the way to the importing directory. A marker is a ceiling,
// not proof that the directory containing it defines any cells.
// https://buck2.build/docs/concepts/key_concepts/#projects
func buckProject(root *os.Root, dir string) string {
	project, current := "", "."
	for part := range strings.SplitSeq("."+string(filepath.Separator)+dir, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := root.Lstat(current)
		if err != nil || !info.IsDir() {
			return ""
		}
		marker, err := root.Lstat(filepath.Join(current, ".buckroot"))
		if err == nil {
			if !marker.Mode().IsRegular() {
				return ""
			}
			project = ""
		} else if !os.IsNotExist(err) {
			return ""
		}
		if project == "" {
			if _, err := root.Lstat(filepath.Join(current, ".buckconfig")); err == nil {
				project = current
			} else if !os.IsNotExist(err) {
				return ""
			}
		}
		if current == dir {
			break
		}
	}
	return project
}

func safeBuckPath(s string) bool {
	return s != "." && filepath.IsLocal(filepath.FromSlash(s)) && path.Clean(s) == s &&
		!strings.ContainsAny(s, "\\:@$%\x00\r\n")
}

func buckName(s string) bool {
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return s != "" && s != "." && s != ".."
}

type buckConfig struct{ cells, aliases, external map[string]string }

func readBuckConfig(root *os.Root, dir string, optional bool) (buckConfig, bool) {
	var cfg buckConfig
	// A partial view of a layered configuration could select the wrong file.
	for _, extra := range []string{".buckconfig.local", ".buckconfig.d"} {
		if _, err := root.Lstat(filepath.Join(dir, extra)); !os.IsNotExist(err) {
			return cfg, false
		}
	}
	name := filepath.Join(dir, ".buckconfig")
	info, err := root.Lstat(name)
	if err != nil {
		return cfg, optional && os.IsNotExist(err)
	}
	const maxSize = 1 << 20
	if !info.Mode().IsRegular() || info.Size() > maxSize {
		return cfg, false
	}
	f, err := filekind.OpenRegularFileIn(root, name)
	if err != nil {
		return cfg, false
	}
	defer func() { _ = f.Close() }()
	input := &io.LimitedReader{R: f, N: maxSize + 1}
	cfg, ok := parseBuckConfig(input)
	return cfg, ok && input.N > 0
}

// parseBuckConfig accepts literal assignments. Decline includes, computed mappings,
// competing spellings of the same section and repeated mapping keys.
func parseBuckConfig(input io.Reader) (buckConfig, bool) {
	cfg := buckConfig{map[string]string{}, map[string]string{}, map[string]string{}}
	var entries map[string]string
	var cells, aliases, section string
	scanner := bufio.NewScanner(input)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		// Buck2 joins continued lines before reading section headers and
		// their inline comments. A whole-line comment contributes no text.
		if strings.HasSuffix(line, "\\") {
			joined := []byte(line)
			for len(joined) > 0 && joined[len(joined)-1] == '\\' {
				if !scanner.Scan() {
					return cfg, false
				}
				joined = joined[:len(joined)-1]
				next := strings.TrimSpace(scanner.Text())
				if !strings.HasPrefix(next, "#") && !strings.HasPrefix(next, ";") {
					joined = append(joined, next...)
				}
			}
			line = string(joined)
		}
		if strings.HasPrefix(line, "<") {
			return cfg, false
		}
		if strings.HasPrefix(line, "[") {
			header, _, _ := strings.Cut(line[1:], " #")
			var ok bool
			section, ok = strings.CutSuffix(header, "]")
			if !ok || section == "" || strings.ContainsAny(section, "[]") {
				return cfg, false
			}
			switch section {
			case "cells", "repositories":
				if cells != "" && cells != section {
					return cfg, false
				}
				cells, entries = section, cfg.cells
			case "cell_aliases", "repository_aliases":
				if aliases != "" && aliases != section {
					return cfg, false
				}
				aliases, entries = section, cfg.aliases
			case "external_cells":
				entries = cfg.external
			default:
				entries = nil
			}
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || section == "" || key == "" || strings.ContainsAny(key, "[]") {
			return cfg, false
		}
		if entries != nil {
			if entries[key] != "" || value == "" {
				return cfg, false
			}
			entries[key] = value
		}
	}
	return cfg, scanner.Err() == nil
}
