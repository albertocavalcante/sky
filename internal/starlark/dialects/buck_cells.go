package dialects

import (
	"bufio"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// MappedLoads reads the saved, local subset of Buck2's cell configuration.
// Only the root defines cells. An importing cell can override inherited aliases.
// https://buck2.build/docs/concepts/buckconfig/#cells
func (provider) MappedLoads(dialect, workspace, from string) func(string) string {
	if strings.EqualFold(dialect, "bazel") {
		return bazelMappedLoads(workspace, from)
	}
	cells := buckCells(dialect, workspace, from, importerAliases)
	if cells == nil {
		return nil
	}
	return func(module string) string { return cells.loadFile(workspace, module) }
}

// CellLoads resolves the same loads as MappedLoads, and also "//pkg:file.bzl" in the
// cell of the file from and ":file.bzl" in its folder.
func (provider) CellLoads(dialect, workspace, from string) func(string) string {
	cells := buckCells(dialect, workspace, from, importerAliases)
	if cells == nil {
		return nil
	}
	return func(module string) string {
		if strings.HasPrefix(module, ":") {
			module = cells.inFolder(workspace, from, module)
		} else if strings.HasPrefix(module, "//") {
			module = cells.importerName + module
		}
		return cells.loadFile(workspace, module)
	}
}

func (m *buckCellMap) loadFile(workspace, module string) string {
	name, pkg, file, ok := buckLabel(module)
	if !ok {
		return ""
	}
	cell, _ := m.lookup(name, filepath.Join(pkg, filepath.Dir(file)))
	if cell == "" {
		return ""
	}
	return filepath.Join(workspace, cell, pkg, file)
}

// buckLabel accepts only explicit cell and package syntax. The last
// component can be a module path or a target name, depending on the caller.
func buckLabel(label string) (name, pkg, leaf string, ok bool) {
	name, rest, ok := strings.Cut(strings.TrimPrefix(label, "@"), "//")
	if !ok || !buckName(name) {
		return "", "", "", false
	}
	pkg, leaf, ok = strings.Cut(rest, ":")
	if !ok || !safeBuckPath(leaf) || pkg != "" && !safeBuckPath(pkg) {
		return "", "", "", false
	}
	return name, filepath.FromSlash(pkg), filepath.FromSlash(leaf), true
}

// ImplicitSource resolves Buck2's prelude through the root aliases, even
// when the importing cell overrides the same name for explicit loads.
// https://github.com/meta/buck2/blob/1bcce3f0aa0bb54131e76c282b3aed7026f757ac/app/buck2_interpreter/src/prelude_path.rs#L41-L52
func (provider) ImplicitSource(dialect, workspace, from, name string) (string, bool) {
	if strings.HasPrefix(name, "_") {
		return "", false
	}
	cells := buckCells(dialect, workspace, from, preludeAliases)
	if cells == nil {
		return "", false
	}
	cell, known := cells.lookup("prelude", ".")
	if cell == "" {
		return "", known
	}
	return filepath.Join(workspace, cell, "prelude.bzl"), true
}

type buckAliasScope uint8

const (
	importerAliases buckAliasScope = iota
	preludeAliases
)

type buckCellMap struct {
	lookup         func(name, dir string) (string, bool)
	importer       string // directory of the importing cell, relative to the workspace
	importerName   string // one of the names of that cell
	importerConfig buckConfig
}

// buckCells resolves a caller's alias and verifies that a directory stays
// in the selected cell. It returns the cell root relative to the workspace.
func buckCells(dialect, workspace, from string, scope buckAliasScope) *buckCellMap {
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
	local := cfg
	if importer != project {
		local, ok = readBuckConfig(root, importer, true)
		if !ok {
			return nil
		}
		if scope == importerAliases {
			for k, v := range local.aliases {
				cfg.aliases[k] = v
			}
		}
	}
	for alias, target := range cfg.aliases {
		if !buckName(alias) || cfg.cells[target] == "" || cfg.cells[alias] != "" && cfg.cells[alias] != cfg.cells[target] {
			return nil
		}
	}
	lookup := func(name, dir string) (string, bool) {
		if alias, ok := cfg.aliases[name]; ok {
			name = alias
		}
		cell, ok := cfg.cells[name]
		// Build files in the prelude cell receive its globals. Its own
		// extension modules cannot implicitly depend on the prelude.
		// https://github.com/meta/buck2/blob/1bcce3f0aa0bb54131e76c282b3aed7026f757ac/prelude/prelude.bzl#L28-L29
		if !ok || scope == preludeAliases && cell == importer && filepath.Ext(from) == ".bzl" {
			return "", true
		}
		if !dirs[cell] {
			return "", false
		}
		candidate := filepath.Join(cell, dir)
		folder, err := os.OpenRoot(workspace)
		if err != nil {
			return "", false
		}
		defer func() { _ = folder.Close() }()
		if owner(folder, candidate) != cell {
			return "", false
		}
		return cell, true
	}
	var importerName string
	for name, cell := range cfg.cells {
		if cell == importer && (importerName == "" || name < importerName) {
			importerName = name
		}
	}
	return &buckCellMap{lookup: lookup, importer: importer, importerName: importerName, importerConfig: local}
}

// explicitLabel adds the cell, and the package if that is missing too, to a label
// in the file from. "//pkg:name" is in the cell of the file. In an extension that
// is an assumption: Buck2 reads a label that a macro passes to a rule in the cell of
// the calling build file. ":name" is in the package of a build file, and is not
// resolved in an extension. Other labels are returned as they are.
// https://github.com/facebook/buck2/blob/2027-01-01/docs/concepts/build_target.md#cell-relative-build-targets
func (m *buckCellMap) explicitLabel(workspace, from, label string) string {
	if strings.HasPrefix(label, "//") {
		return m.importerName + label
	}
	if !strings.HasPrefix(label, ":") || !slices.Contains(m.importerConfig.buildFiles(), filepath.Base(from)) {
		return label
	}
	return m.inFolder(workspace, from, label)
}

// inFolder adds the cell and the folder of the file from to ":name".
func (m *buckCellMap) inFolder(workspace, from, label string) string {
	pkg, err := filepath.Rel(filepath.Join(workspace, m.importer), filepath.Dir(from))
	if err != nil {
		return label
	}
	if pkg == "." {
		pkg = ""
	}
	return m.importerName + "//" + filepath.ToSlash(pkg) + label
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

type buckConfig struct{ cells, aliases, external, buildfile map[string]string }

// TargetFiles resolves Buck2 labels, and for Bazel the labels of the
// main repository, without evaluating a package.
// For Buck2 the destination cell chooses the search order, independently of the caller.
// https://github.com/meta/buck2/blob/1bcce3f0aa0bb54131e76c282b3aed7026f757ac/app/buck2_common/src/buildfiles.rs#L30-L58
func (provider) TargetFiles(dialect, workspace, from, literal string) ([]string, string, string) {
	if strings.EqualFold(dialect, "bazel") {
		return bazelTargetFiles(workspace, from, literal)
	}
	if !strings.Contains(literal, "//") && !strings.HasPrefix(literal, ":") {
		return nil, "", "" // not a label: do not read the configuration
	}
	cells := buckCells(dialect, workspace, from, importerAliases)
	if cells == nil {
		return nil, "", ""
	}
	name, pkg, target, ok := buckLabel(cells.explicitLabel(workspace, from, literal))
	if !ok || !buckName(target) {
		return nil, "", ""
	}
	for part := range strings.SplitSeq(filepath.ToSlash(pkg), "/") {
		if pkg != "" && !buckName(part) {
			return nil, "", ""
		}
	}
	cell, _ := cells.lookup(name, pkg)
	if cell == "" {
		return nil, "", ""
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, "", ""
	}
	defer func() { _ = root.Close() }()
	cfg, ok := readBuckConfig(root, cell, true)
	if !ok {
		return nil, "", ""
	}
	files := cfg.buildFiles()
	if len(files) == 0 {
		return nil, "", ""
	}
	for i, file := range files {
		files[i] = filepath.Join(workspace, cell, pkg, file)
	}
	return files, "name", target
}

func (cfg buckConfig) buildFiles() []string {
	names, configured := cfg.buildfile["name"]
	if !configured {
		names = "BUCK"
	}
	if extra, ok := cfg.buildfile["extra_for_test"]; ok {
		if !buckName(extra) {
			return nil
		}
		names += "," + extra
	}
	var paths []string
	for file := range strings.SplitSeq(names, ",") {
		if !buckName(file) || len(paths) >= 32 {
			return nil
		}
		paths = append(paths, file)
	}
	return paths
}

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
	cfg := buckConfig{cells: map[string]string{}, aliases: map[string]string{}, external: map[string]string{}, buildfile: map[string]string{}}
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
		// Invalid build-file settings should only disable target navigation.
		if section == "buildfile" && (key == "name" || key == "extra_for_test") {
			if _, seen := cfg.buildfile[key]; seen {
				value = ""
			}
			cfg.buildfile[key] = value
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
