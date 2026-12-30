package dialects

import (
	"bytes"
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
	if strings.EqualFold(dialect, "bazel") {
		return bazelMappedLoads(workspace, from)
	}
	cells := buckCells(dialect, workspace, from, importerAliases)
	if cells == nil {
		return nil
	}
	return func(module string) string {
		name, pkg, file, ok := buckLabel(module)
		if !ok {
			return ""
		}
		cell, _ := cells.lookup(name, filepath.Join(pkg, filepath.Dir(file)))
		if cell == "" {
			return ""
		}
		return filepath.Join(workspace, cell, pkg, file)
	}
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
	if !strings.EqualFold(dialect, "buck2") || !filepath.IsAbs(workspace) {
		return "", false
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return "", false
	}
	defer func() { _ = root.Close() }()
	cells := buckCellsIn(root, dialect, workspace, from, preludeAliases)
	if cells == nil {
		return "", false
	}
	cell, known := cells.lookupIn(root, "prelude", ".")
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
	lookupIn       func(folder *os.Root, name, dir string) (string, bool)
	importer       string
	importerConfig buckConfig
}

// buckCells resolves a caller's alias and verifies that a directory stays
// in the selected cell. It returns the cell root relative to the workspace.
func buckCells(dialect, workspace, from string, scope buckAliasScope) *buckCellMap {
	if !strings.EqualFold(dialect, "buck2") || !filepath.IsAbs(workspace) {
		return nil
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }()
	return buckCellsIn(root, dialect, workspace, from, scope)
}

func buckCellsIn(root *os.Root, dialect, workspace, from string, scope buckAliasScope) *buckCellMap {
	if !strings.EqualFold(dialect, "buck2") || !filepath.IsAbs(workspace) {
		return nil
	}
	rel, err := filepath.Rel(workspace, from)
	if err != nil || !filepath.IsLocal(rel) {
		return nil
	}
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
	existing := make(map[string]os.FileInfo, len(cfg.cells))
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
		if scope == importerAliases && len(local.aliases) > 0 {
			if cfg.aliases == nil {
				cfg.aliases = make(map[string]string, len(local.aliases))
			}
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
	lookupIn := func(folder *os.Root, name, dir string) (string, bool) {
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
		if owner(folder, candidate) != cell {
			return "", false
		}
		return cell, true
	}
	lookup := func(name, dir string) (string, bool) {
		folder, err := os.OpenRoot(workspace)
		if err != nil {
			return "", false
		}
		defer func() { _ = folder.Close() }()
		return lookupIn(folder, name, dir)
	}
	return &buckCellMap{lookup: lookup, lookupIn: lookupIn, importer: importer, importerConfig: local}
}

// buckProject selects the outermost .buckconfig at or below the last
// .buckroot on the way to the importing directory. A marker is a ceiling,
// not proof that the directory containing it defines any cells.
// https://buck2.build/docs/concepts/key_concepts/#projects
func buckProject(root *os.Root, dir string) string {
	project := ""
	check := func(current string) bool {
		info, err := root.Lstat(current)
		if err != nil || !info.IsDir() {
			return false
		}
		marker, err := root.Lstat(filepath.Join(current, ".buckroot"))
		if err == nil {
			if !marker.Mode().IsRegular() {
				return false
			}
			project = ""
		} else if !os.IsNotExist(err) {
			return false
		}
		if project == "" {
			if _, err := root.Lstat(filepath.Join(current, ".buckconfig")); err == nil {
				project = current
			} else if !os.IsNotExist(err) {
				return false
			}
		}
		return true
	}
	if !check(".") {
		return ""
	}
	if dir == "." {
		return project
	}
	current := "."
	for part := range strings.SplitSeq(dir, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		if !check(current) {
			return ""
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

// TargetFiles resolves explicit Buck2 labels, and for Bazel the labels of the
// main repository, without evaluating a package.
// For Buck2 the destination cell chooses the search order, independently of the caller.
// https://github.com/meta/buck2/blob/1bcce3f0aa0bb54131e76c282b3aed7026f757ac/app/buck2_common/src/buildfiles.rs#L30-L58
func (provider) TargetFiles(dialect, workspace, from, literal string) ([]string, string, string) {
	if strings.EqualFold(dialect, "bazel") {
		return bazelTargetFiles(workspace, from, literal)
	}
	if !strings.EqualFold(dialect, "buck2") || !filepath.IsAbs(workspace) {
		return nil, "", ""
	}
	name, pkg, target, ok := buckLabel(literal)
	if !ok || !buckName(target) {
		return nil, "", ""
	}
	for part := range strings.SplitSeq(filepath.ToSlash(pkg), "/") {
		if pkg != "" && !buckName(part) {
			return nil, "", ""
		}
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, "", ""
	}
	defer func() { _ = root.Close() }()
	cells := buckCellsIn(root, dialect, workspace, from, importerAliases)
	if cells == nil {
		return nil, "", ""
	}
	cell, _ := cells.lookupIn(root, name, pkg)
	if cell == "" {
		return nil, "", ""
	}
	var cfg buckConfig
	if cell == cells.importer {
		cfg = cells.importerConfig
	} else {
		cfg, ok = readBuckConfig(root, cell, true)
		if !ok {
			return nil, "", ""
		}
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
	const stackLimit = 4096
	var stackBuf [stackLimit + 1]byte
	var data []byte
	if info.Size() <= stackLimit {
		n := 0
		for n < len(stackBuf) {
			nr, rerr := f.Read(stackBuf[n:])
			n += nr
			if rerr == io.EOF {
				data = stackBuf[:n]
				break
			}
			if rerr != nil {
				return cfg, false
			}
		}
		if data == nil {
			rest, rerr := io.ReadAll(io.LimitReader(f, int64(maxSize-len(stackBuf)+2)))
			if rerr != nil {
				return cfg, false
			}
			data = make([]byte, 0, len(stackBuf)+len(rest))
			data = append(data, stackBuf[:]...)
			data = append(data, rest...)
		}
	} else {
		data, err = io.ReadAll(io.LimitReader(f, maxSize+1))
		if err != nil {
			return cfg, false
		}
	}
	if len(data) > maxSize {
		return cfg, false
	}
	return parseBuckConfigBytes(data)
}

func nextConfigLine(data []byte) (line, rest []byte, ok bool) {
	if len(data) == 0 {
		return nil, nil, false
	}
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		line, rest = data[:i], data[i+1:]
	} else {
		line, rest = data, nil
	}
	if len(line) > 0 && line[len(line)-1] == '\r' {
		line = line[:len(line)-1]
	}
	return line, rest, true
}

// parseBuckConfigBytes accepts literal assignments. Decline includes, computed
// mappings, competing spellings of the same section and repeated mapping keys.
func parseBuckConfigBytes(data []byte) (buckConfig, bool) {
	var cfg buckConfig
	var entries map[string]string
	var cells, aliases, section string
	rest := data
	for {
		rawLine, next, ok := nextConfigLine(rest)
		if !ok {
			return cfg, true
		}
		rest = next
		line := bytes.TrimSpace(rawLine)
		if len(line) == 0 || line[0] == '#' || line[0] == ';' {
			continue
		}
		// Buck2 joins continued lines before reading section headers and
		// their inline comments. A whole-line comment contributes no text.
		if line[len(line)-1] == '\\' {
			joined := append([]byte(nil), line...)
			for len(joined) > 0 && joined[len(joined)-1] == '\\' {
				rawNext, after, hasNext := nextConfigLine(rest)
				if !hasNext {
					return cfg, false
				}
				rest = after
				joined = joined[:len(joined)-1]
				trimmedNext := bytes.TrimSpace(rawNext)
				if len(trimmedNext) > 0 && trimmedNext[0] != '#' && trimmedNext[0] != ';' {
					joined = append(joined, trimmedNext...)
				}
			}
			line = joined
		}
		if len(line) == 0 {
			continue
		}
		if line[0] == '<' {
			return cfg, false
		}
		if line[0] == '[' {
			header, _, _ := bytes.Cut(line[1:], []byte(" #"))
			secBytes, ok := bytes.CutSuffix(header, []byte("]"))
			if !ok || len(secBytes) == 0 || bytes.ContainsAny(secBytes, "[]") {
				return cfg, false
			}
			section = string(secBytes)
			switch section {
			case "cells", "repositories":
				if cells != "" && cells != section {
					return cfg, false
				}
				if cfg.cells == nil {
					cfg.cells = make(map[string]string)
				}
				cells, entries = section, cfg.cells
			case "cell_aliases", "repository_aliases":
				if aliases != "" && aliases != section {
					return cfg, false
				}
				if cfg.aliases == nil {
					cfg.aliases = make(map[string]string)
				}
				aliases, entries = section, cfg.aliases
			case "external_cells":
				if cfg.external == nil {
					cfg.external = make(map[string]string)
				}
				entries = cfg.external
			default:
				entries = nil
			}
			continue
		}
		keyBytes, valBytes, ok := bytes.Cut(line, []byte("="))
		keyBytes, valBytes = bytes.TrimSpace(keyBytes), bytes.TrimSpace(valBytes)
		if !ok || section == "" || len(keyBytes) == 0 || bytes.ContainsAny(keyBytes, "[]") {
			return cfg, false
		}
		// Invalid build-file settings should only disable target navigation.
		if section == "buildfile" && (string(keyBytes) == "name" || string(keyBytes) == "extra_for_test") {
			if cfg.buildfile == nil {
				cfg.buildfile = make(map[string]string, 2)
			}
			key := string(keyBytes)
			val := string(valBytes)
			if _, seen := cfg.buildfile[key]; seen {
				val = ""
			}
			cfg.buildfile[key] = val
		}
		if entries != nil {
			key := string(keyBytes)
			val := string(valBytes)
			if entries[key] != "" || val == "" {
				return cfg, false
			}
			entries[key] = val
		}
	}
}
