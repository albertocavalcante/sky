// Package loader provides loaders for Starlark builtin definitions.
package loader

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// JSON data files embedded via Go embed
//
//go:embed data/json/starlark-core.json
var starlarkCoreJSON []byte

//go:embed data/json/starlark-skyi.json
var starlarkSkyiJSON []byte

// embeddedJSONFS provides access to embedded JSON files.
type embeddedJSONFS struct{}

func (e *embeddedJSONFS) ReadFile(name string) ([]byte, error) {
	switch name {
	case "data/json/starlark-core.json":
		return starlarkCoreJSON, nil
	case "data/json/starlark-skyi.json":
		return starlarkSkyiJSON, nil
	default:
		return nil, fmt.Errorf("file not found: %s", name)
	}
}

// JSONProvider loads builtin definitions from JSON files.
type JSONProvider struct {
	// mu serializes cold fills and protects cache
	mu sync.RWMutex

	// cache stores parsed builtins by dialect and file kind
	cache map[string]map[filekind.Kind]builtins.Builtins

	// fast holds an immutable copy-on-write snapshot for lock-free warm reads
	fast atomic.Pointer[map[cacheKey]builtins.Builtins]

	// dataFS holds the JSON data files (filesystem or mock in tests)
	dataFS fsReader
}

// NewJSONProvider creates a new JSON-based builtin provider.
// Uses Go embed to load JSON data files at compile time.
func NewJSONProvider() *JSONProvider {
	return &JSONProvider{
		cache:  make(map[string]map[filekind.Kind]builtins.Builtins),
		dataFS: &embeddedJSONFS{},
	}
}

// newTestJSONProvider creates a JSON provider for testing with injectable data.
func newTestJSONProvider() *JSONProvider {
	return &JSONProvider{
		cache:  make(map[string]map[filekind.Kind]builtins.Builtins),
		dataFS: &embedFS{files: make(map[string][]byte)},
	}
}

// injectTestData injects test data into the provider (for testing only).
func (p *JSONProvider) injectTestData(filename string, data []byte) {
	if fs, ok := p.dataFS.(*embedFS); ok {
		fs.files[filename] = data
	}
}

// Builtins implements the Provider interface.
// Returns read-only builtin definitions for the specified dialect and file kind.
func (p *JSONProvider) Builtins(dialect string, kind filekind.Kind) (builtins.Builtins, error) {
	dialect = strings.ToLower(dialect)
	key := cacheKey{dialect: dialect, kind: kind}
	if m := p.fast.Load(); m != nil {
		if cached, ok := (*m)[key]; ok {
			return cached, nil
		}
	}

	// Determine the JSON filename before taking the write lock.
	filename := p.jsonFilename(dialect, kind)
	if filename == "" {
		return builtins.Builtins{}, fmt.Errorf("unsupported dialect %q or file kind %q", dialect, kind)
	}

	// Double-checked write lock guarantees a single cold read/parse per key.
	p.mu.Lock()
	defer p.mu.Unlock()
	if dialectCache, ok := p.cache[dialect]; ok {
		if cached, ok := dialectCache[kind]; ok {
			return cached, nil
		}
	}

	// Load the JSON file
	data, err := p.loadJSONData(filename)
	if err != nil {
		return builtins.Builtins{}, fmt.Errorf("failed to load JSON data for %s/%s: %w", dialect, kind, err)
	}

	// Parse the JSON file (direct unmarshal to our struct)
	var result builtins.Builtins
	if err := json.Unmarshal(data, &result); err != nil {
		return builtins.Builtins{}, fmt.Errorf("failed to parse JSON file %s: %w", filename, err)
	}
	result = clipBuiltins(result)

	if p.cache == nil {
		p.cache = make(map[string]map[filekind.Kind]builtins.Builtins)
	}
	if p.cache[dialect] == nil {
		p.cache[dialect] = make(map[filekind.Kind]builtins.Builtins)
	}
	p.cache[dialect][kind] = result

	var next map[cacheKey]builtins.Builtins
	if prev := p.fast.Load(); prev != nil {
		next = make(map[cacheKey]builtins.Builtins, len(*prev)+1)
		maps.Copy(next, *prev)
	} else {
		next = make(map[cacheKey]builtins.Builtins, 1)
	}
	next[key] = result
	p.fast.Store(&next)

	return result, nil
}

// SupportedDialects implements the Provider interface.
// Returns the list of dialects this provider supports.
func (p *JSONProvider) SupportedDialects() []string {
	return []string{"starlark"}
}

// jsonFilename maps a dialect and file kind to a JSON filename.
// Returns an empty string if the combination is not supported.
func (p *JSONProvider) jsonFilename(dialect string, kind filekind.Kind) string {
	// Normalize dialect name
	dialect = strings.ToLower(dialect)

	// Build the filename based on dialect and kind
	var basename string
	switch dialect {
	case "bazel":
		switch kind {
		case filekind.KindBUILD:
			basename = "bazel-build"
		case filekind.KindBzl:
			basename = "bazel-bzl"
		case filekind.KindWORKSPACE:
			basename = "bazel-workspace"
		case filekind.KindMODULE:
			basename = "bazel-module"
		case filekind.KindBzlmod:
			basename = "bazel-bzlmod"
		default:
			return ""
		}
	case "buck2":
		switch kind {
		case filekind.KindBUCK:
			basename = "buck2-buck"
		case filekind.KindBzlBuck:
			basename = "buck2-bzl"
		case filekind.KindBuckconfig:
			basename = "buck2-buckconfig"
		default:
			return ""
		}
	case "starlark":
		switch kind {
		case filekind.KindStarlark:
			basename = "starlark-core"
		case filekind.KindSkyI:
			basename = "starlark-skyi"
		default:
			return ""
		}
	default:
		return ""
	}

	return path.Join("data", "json", basename+".json")
}

// loadJSONData loads JSON data from the filesystem.
func (p *JSONProvider) loadJSONData(filename string) ([]byte, error) {
	data, err := p.dataFS.ReadFile(filename)
	if err != nil {
		return nil, fmt.Errorf("JSON data file not found: %s", filename)
	}
	return data, nil
}
