// Package project finds dialect markers without loading project configuration.
package project

import (
	"os"
	"path/filepath"
	"slices"
	"sync"
)

// marker is a file that says whose project the directory with it is.
type marker struct{ name, dialect string }

// markers is data only. The names of Bazel are those of the package repository, which
// skyfmt does not link because it needs a parser.
var markers = []marker{
	{".buckconfig", "buck2"},
	{"MODULE.bazel", "bazel"},
	{"REPO.bazel", "bazel"},
	{"WORKSPACE.bazel", "bazel"},
	{"WORKSPACE", "bazel"},
}

// IsMarkerName reports whether this name can affect host selection or load roots.
func IsMarkerName(name string) bool {
	switch name {
	case ".buckroot", ".buckconfig.local", ".buckconfig.d":
		return true
	}
	return slices.ContainsFunc(markers, func(m marker) bool { return m.name == name })
}

// Markers finds the project of a directory by its marker files and remembers the
// answers. It only asks whether files of these few names exist, and reads none.
//
// The search goes up from the directory, which need not exist, and the nearest
// directory with a marker decides. It ends with the root of a Git work tree. It
// does not look into the root of the file system, nor into the home directory, where a
// .buckconfig is a personal setting, unless that is a work tree itself, as in some CI.
type Markers struct {
	home os.FileInfo // or nil

	mu    sync.Mutex
	known map[string][]found
}

// found is the first marker of one dialect in the directory that decides.
type found struct{ path, dialect string }

// NewMarkers returns an empty memory for one run of a tool.
func NewMarkers() *Markers {
	m := &Markers{known: make(map[string][]found)}
	if home, err := os.UserHomeDir(); err == nil {
		m.home, _ = os.Stat(home) // without one, nothing is left out
	}
	return m
}

// Forget makes the next question look at the disk again.
func (m *Markers) Forget() {
	m.mu.Lock()
	defer m.mu.Unlock()
	clear(m.known)
}

// Owner records the nearest marker or, when hosts disagree, all competing
// markers. The zero value means that no marker claimed the file.
type Owner struct {
	Dir      string // also set for conflicts in this directory
	Dialect  string
	Marker   string
	Conflict []string
}

// Owner returns the evidence for a file whose name does not settle its dialect.
func (m *Markers) Owner(file string) Owner {
	if !filepath.IsAbs(file) {
		return Owner{}
	}
	found := m.nearest(filepath.Dir(file))
	switch len(found) {
	case 0:
		return Owner{}
	case 1:
		return Owner{Dir: filepath.Dir(found[0].path), Dialect: found[0].dialect, Marker: found[0].path}
	default:
		owner := Owner{Dir: filepath.Dir(found[0].path)}
		for _, f := range found {
			owner.Conflict = append(owner.Conflict, f.path)
		}
		return owner
	}
}

// ProjectRoot returns the directory of the nearest marker if it belongs
// to dialect. Never cross another host's boundary looking for a match.
func (m *Markers) ProjectRoot(path, dialect string) string {
	if !filepath.IsAbs(path) || !slices.ContainsFunc(markers, func(f marker) bool { return f.dialect == dialect }) {
		return ""
	}
	for _, f := range m.nearest(filepath.Dir(path)) {
		if f.dialect == dialect {
			return filepath.Dir(f.path)
		}
	}
	return ""
}

// nearest returns what decides for the absolute path dir: nothing, one marker, or
// one marker for each of the dialects that claim the same directory.
func (m *Markers) nearest(dir string) []found {
	m.mu.Lock()
	defer m.mu.Unlock()
	var passed []string
	var answer []found
	for {
		known, ok := m.known[dir]
		if ok {
			answer = known
			break
		}
		passed = append(passed, dir)
		parent := filepath.Dir(dir)
		_, err := os.Lstat(filepath.Join(dir, ".git"))
		workTree := err == nil
		if parent == dir || !workTree && m.isHome(dir) {
			break
		}
		if answer = markersIn(dir); len(answer) > 0 {
			break
		}
		if workTree {
			break
		}
		dir = parent
	}
	for _, dir := range passed {
		m.known[dir] = answer
	}
	return answer
}

func (m *Markers) isHome(dir string) bool {
	if m.home == nil {
		return false
	}
	info, err := os.Stat(dir)
	return err == nil && os.SameFile(info, m.home)
}

// markersIn returns the first marker of each dialect in dir. A directory is none:
// "workspace" is a usual name for one, and some file systems ignore letter case.
func markersIn(dir string) []found {
	var all []found
	for _, marker := range markers {
		if slices.ContainsFunc(all, func(f found) bool { return f.dialect == marker.dialect }) {
			continue
		}
		path := filepath.Join(dir, marker.name)
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			all = append(all, found{path, marker.dialect})
		}
	}
	return all
}
