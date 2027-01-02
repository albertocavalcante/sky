package tester

import (
	"fmt"
	"strings"

	"go.starlark.net/starlark"
)

// FixtureScope defines when a fixture is instantiated.
type FixtureScope string

const (
	// ScopeTest creates a fresh fixture instance for each test (default).
	ScopeTest FixtureScope = "test"
	// ScopeFile shares a fixture instance within a file.
	ScopeFile FixtureScope = "file"
)

// FixturePrefix is the prefix for fixture function names.
const FixturePrefix = "fixture_"

// Fixture represents a fixture function and its metadata.
type Fixture struct {
	// Name is the fixture name (without fixture_ prefix).
	Name string
	// Fn is the Starlark function that creates the fixture value.
	Fn *starlark.Function
	// Scope determines when the fixture is instantiated.
	Scope FixtureScope
}

// FixtureRegistry holds all available fixtures for a test file.
type FixtureRegistry struct {
	fixtures map[string]*Fixture
	// cache holds computed fixture values for file-scoped fixtures
	cache map[string]starlark.Value
	// resolving tracks fixtures currently being computed (cycle detection)
	resolving map[string]bool
	// builtins holds pre-computed builtin fixture values (e.g., mock)
	builtins map[string]starlark.Value
	// mock is the manager behind the mock fixture, or nil
	mock *MockManager
}

// NewFixtureRegistry creates a new fixture registry.
func NewFixtureRegistry() *FixtureRegistry {
	return &FixtureRegistry{
		fixtures: make(map[string]*Fixture),
		cache:    make(map[string]starlark.Value),
		builtins: make(map[string]starlark.Value),
	}
}

// RegisterBuiltin registers a built-in fixture value that doesn't need computation.
func (r *FixtureRegistry) RegisterBuiltin(name string, value starlark.Value) {
	r.builtins[name] = value
}

// Register adds a fixture to the registry.
func (r *FixtureRegistry) Register(f *Fixture) {
	r.fixtures[f.Name] = f
}

// Get returns a fixture by name.
func (r *FixtureRegistry) Get(name string) (*Fixture, bool) {
	f, ok := r.fixtures[name]
	return f, ok
}

// ClearTestCache clears cached fixture values for test-scoped fixtures.
// This should be called between tests.
func (r *FixtureRegistry) ClearTestCache() {
	// Only clear test-scoped fixtures from cache
	for name, fixture := range r.fixtures {
		if fixture.Scope == ScopeTest {
			delete(r.cache, name)
		}
	}
}

// GetOrCompute returns the fixture value, computing it if necessary.
func (r *FixtureRegistry) GetOrCompute(thread *starlark.Thread, name string, registry *FixtureRegistry) (starlark.Value, error) {
	// Check builtins first (e.g., mock)
	if builtin, ok := r.builtins[name]; ok {
		return builtin, nil
	}

	fixture, ok := r.fixtures[name]
	if !ok {
		return nil, fmt.Errorf("fixture %q not found", name)
	}

	// Check cache. Test-scoped values are cached too (and dropped by
	// ClearTestCache between tests) so a fixture shared by a test and its
	// dependencies resolves to a single instance per test.
	if val, ok := r.cache[name]; ok {
		if r.mock != nil {
			for _, step := range r.mock.useFixture(name) {
				if step.do != nil {
					r.mock.repeat(step)
				} else if _, err := r.GetOrCompute(thread, step.fixture, registry); err != nil {
					return nil, fmt.Errorf("resolving fixture %q dependencies: %w", name, err)
				}
			}
		}
		return val, nil
	}

	// Detect dependency cycles.
	if r.resolving == nil {
		r.resolving = make(map[string]bool)
	}
	if r.resolving[name] {
		return nil, fmt.Errorf("fixture dependency cycle detected at %q", name)
	}
	r.resolving[name] = true
	defer delete(r.resolving, name)

	complete := false
	if r.mock != nil {
		finish := r.mock.startFixture(name, fixture.Scope == ScopeFile)
		defer func() { finish(complete) }()
	}

	// Compute the fixture value
	// First resolve any dependencies the fixture might have
	args, kwargs, err := resolveFunctionArgs(thread, fixture.Fn, registry, 0)
	if err != nil {
		return nil, fmt.Errorf("resolving fixture %q dependencies: %w", name, err)
	}

	val, err := starlark.Call(thread, fixture.Fn, args, kwargs)
	if err != nil {
		return nil, fmt.Errorf("calling fixture %q: %w", name, err)
	}

	r.cache[name] = val
	complete = true

	return val, nil
}

// FixtureParamCount counts parameters eligible for fixture injection,
// including keyword-only parameters but excluding *args and **kwargs.
func FixtureParamCount(fn *starlark.Function) int {
	count := fn.NumParams()
	if fn.HasVarargs() {
		count--
	}
	if fn.HasKwargs() {
		count--
	}
	return count
}

// resolveFunctionArgs resolves fixtures and defaults, preserving keyword-only parameters.
func resolveFunctionArgs(thread *starlark.Thread, fn *starlark.Function, registry *FixtureRegistry, skip int) (starlark.Tuple, []starlark.Tuple, error) {
	count := FixtureParamCount(fn)
	positional := count - fn.NumKwonlyParams()
	var args starlark.Tuple
	var kwargs []starlark.Tuple
	for i := skip; i < count; i++ {
		name, _ := fn.Param(i)
		_, fixture := registry.fixtures[name]
		_, builtin := registry.builtins[name]
		var value starlark.Value
		var err error
		if !fixture && !builtin && fn.ParamDefault(i) != nil {
			value = fn.ParamDefault(i)
		} else {
			value, err = registry.GetOrCompute(thread, name, registry)
		}
		if err != nil {
			return nil, nil, err
		}
		if i < positional {
			args = append(args, value)
		} else {
			kwargs = append(kwargs, starlark.Tuple{starlark.String(name), value})
		}
	}
	return args, kwargs, nil
}

// FindFixtures extracts fixture functions from globals.
func FindFixtures(globals starlark.StringDict) *FixtureRegistry {
	registry := NewFixtureRegistry()
	registry.addGlobals(globals)
	return registry
}

// addGlobals overlays fixtures from a nearer conftest or the test file.
func (registry *FixtureRegistry) addGlobals(globals starlark.StringDict) {
	for name, val := range globals {
		fn, ok := val.(*starlark.Function)
		if !ok {
			continue
		}

		if !strings.HasPrefix(name, FixturePrefix) {
			continue
		}

		fixtureName := strings.TrimPrefix(name, FixturePrefix)
		scope := ScopeTest // default scope

		// Check for scope configuration via __fixture_config__ dict
		if configVal, ok := globals["__fixture_config__"]; ok {
			if configDict, ok := configVal.(*starlark.Dict); ok {
				if scopeVal, found, _ := configDict.Get(starlark.String(fixtureName)); found {
					if scopeStr, ok := scopeVal.(starlark.String); ok {
						switch string(scopeStr) {
						case "file":
							scope = ScopeFile
						case "test":
							scope = ScopeTest
						}
					}
				}
			}
		}

		registry.Register(&Fixture{
			Name:  fixtureName,
			Fn:    fn,
			Scope: scope,
		})
	}
}

// StartFile overlays file-local fixtures and installs the built-in mock fixture.
func (r *FixtureRegistry) StartFile(globals starlark.StringDict, mock *MockManager) {
	r.addGlobals(globals)
	r.mock = mock
	r.RegisterBuiltin("mock", NewMockFixture(mock))
	mock.startFile()
}

// ResolveArgs resolves test defaults and fixtures, including keyword-only values.
func (r *FixtureRegistry) ResolveArgs(thread *starlark.Thread, fn *starlark.Function) (starlark.Tuple, []starlark.Tuple, error) {
	return resolveFunctionArgs(thread, fn, r, 0)
}

// FinishTest discards per-test values and resets mock state. A placeholder
// misuse can also taint a cached file-scoped fixture.
func (r *FixtureRegistry) FinishTest(stubMisuse bool) {
	if stubMisuse {
		clear(r.cache)
	} else {
		r.ClearTestCache()
	}
	r.mock.Reset()
}

// ResolveTestArgs resolves positional fixture arguments for a test function.
// Keyword-only arguments require the runner's internal call path.
func ResolveTestArgs(thread *starlark.Thread, testFn *starlark.Function, registry *FixtureRegistry) (starlark.Tuple, error) {
	args, kwargs, err := resolveFunctionArgs(thread, testFn, registry, 0)
	if err == nil && len(kwargs) != 0 {
		return nil, fmt.Errorf("keyword-only fixtures require keyword arguments")
	}
	return args, err
}
