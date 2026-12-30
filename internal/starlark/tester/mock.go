package tester

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
)

// MockManagerKey is the thread-local key for the mock manager.
const MockManagerKey = "skytest.mock_manager"

// MockManager tracks all mocks and their configurations for a test.
type MockManager struct {
	mu      sync.Mutex
	gen     uint64
	nextID  int
	wrapped map[starlark.Value]*MockWrapper
	// fileScopes has the mocks of each file-scoped fixture that runs now, innermost
	// last. Later tests use the value of such a fixture again, so what it configures is
	// kept for them.
	fileScopes []mockSet
	// keptGen counts the mock.reset calls of file-scoped fixtures.
	keptGen uint64
	// emptyGen is the generation that a mock.reset call began: nothing is kept in it.
	emptyGen uint64
}

// mockSet has mocks by the value that they wrap.
type mockSet map[starlark.Value]*MockWrapper

// mockConfig holds configuration for a mock wrapper.
type mockConfig struct {
	// returnValue is the default return value
	returnValue starlark.Value
	// returns holds the called_with definitions, oldest first
	returns []mockReturn
	// calls tracks all calls made to this mock
	calls []mockCall
}

// mockCall records a single call to a mock.
type mockCall struct {
	args   starlark.Tuple
	kwargs []starlark.Tuple
}

// mockReturn is the value to return for calls equal to call.
type mockReturn struct {
	call  mockCall
	value starlark.Value
}

// equal reports whether both calls pass equal arguments, in the sense of the
// Starlark == operator. Keyword order does not matter.
func (c mockCall) equal(other mockCall) (bool, error) {
	if len(c.args) != len(other.args) || len(c.kwargs) != len(other.kwargs) {
		return false, nil
	}
	x, y := sortedKwargs(c.kwargs), sortedKwargs(other.kwargs)
	for i := range x {
		if x[i][0] != y[i][0] {
			return false, nil
		}
	}
	for i := range c.args {
		if eq, err := valuesEqual(c.args[i], other.args[i]); err != nil || !eq {
			return false, err
		}
	}
	for i := range x {
		if eq, err := valuesEqual(x[i][1], y[i][1]); err != nil || !eq {
			return false, err
		}
	}
	return true, nil
}

// sortedKwargs returns a copy of kwargs ordered by name.
func sortedKwargs(kwargs []starlark.Tuple) []starlark.Tuple {
	sorted := slices.Clone(kwargs)
	slices.SortStableFunc(sorted, func(a, b starlark.Tuple) int {
		x, _ := starlark.AsString(a[0])
		y, _ := starlark.AsString(b[0])
		return strings.Compare(x, y)
	})
	return sorted
}

// NewMockManager creates a new mock manager.
func NewMockManager() *MockManager {
	return &MockManager{
		wrapped: make(map[starlark.Value]*MockWrapper),
	}
}

// enterFileScope starts to keep what is configured, for later tests. The function that it
// returns ends that and gives the mocks that were used, for restore.
func (mm *MockManager) enterFileScope() (leave func() mockSet) {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	mm.fileScopes = append(mm.fileScopes, mockSet{})
	return func() mockSet {
		mm.mu.Lock()
		defer mm.mu.Unlock()
		last := len(mm.fileScopes) - 1
		mocks := mm.fileScopes[last]
		mm.fileScopes = mm.fileScopes[:last]
		if last > 0 {
			maps.Copy(mm.fileScopes[last-1], mocks)
		}
		return mocks
	}
}

// restore makes mock.wrap return the mocks of a file-scoped fixture again, in a later test
// that uses the fixture.
func (mm *MockManager) restore(mocks mockSet) {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	for fn, wrapper := range mocks {
		if _, ok := mm.wrapped[fn]; !ok {
			mm.wrapped[fn] = wrapper
		}
	}
	if last := len(mm.fileScopes) - 1; last >= 0 {
		maps.Copy(mm.fileScopes[last], mocks)
	}
}

// Reset ends a test. It clears the call history and all configurations except those of
// file-scoped fixtures, in O(1) by bumping a
// generation; each wrapper lazily drops its state on next use. Wrappers keep
// working (with fresh state) because file-scoped fixtures may keep returning
// them to later tests, but the manager stops referencing them so discarded
// wrappers (e.g. one per parametrized case) can be collected.
func (mm *MockManager) Reset() {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	mm.gen++
	mm.wrapped = make(map[starlark.Value]*MockWrapper)
}

// clear is mock.reset: it clears everything until the end of the test. In a file-scoped
// fixture, it clears what such fixtures configured before for good.
func (mm *MockManager) clear() {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	mm.gen++
	mm.emptyGen = mm.gen
	mm.wrapped = make(map[starlark.Value]*MockWrapper)
	if len(mm.fileScopes) > 0 {
		mm.keptGen++
	}
}

// config returns the wrapper's state for the current generation.
// The caller must hold mm.mu.
func (mm *MockManager) config(w *MockWrapper) *mockConfig {
	if w.cfg == nil || w.gen != mm.gen {
		w.cfg = &mockConfig{}
		if w.keptGen == mm.keptGen && mm.gen != mm.emptyGen {
			w.cfg.returnValue = w.kept.returnValue
			w.cfg.returns = slices.Clone(w.kept.returns)
		}
		w.gen = mm.gen
	}
	return w.cfg
}

// keep returns the state of w that later tests start with, or nil if no file-scoped
// fixture runs. The caller must hold mm.mu.
func (mm *MockManager) keep(w *MockWrapper) *mockConfig {
	if len(mm.fileScopes) == 0 {
		return nil
	}
	if w.keptGen != mm.keptGen {
		w.kept, w.keptGen = mockConfig{}, mm.keptGen
	}
	return &w.kept
}

// Wrap wraps a callable to track calls and allow configuration.
func (mm *MockManager) Wrap(fn starlark.Value) (*MockWrapper, error) {
	mm.mu.Lock()
	defer mm.mu.Unlock()

	if fn == nil {
		return nil, fmt.Errorf("mock.wrap: expected callable, got nil")
	}
	if _, ok := fn.(starlark.Callable); !ok {
		return nil, fmt.Errorf("mock.wrap: expected callable, got %s", fn.Type())
	}
	if !reflect.ValueOf(fn).Comparable() {
		return nil, fmt.Errorf("mock.wrap: callable %s cannot be used as a map key", fn.Type())
	}
	if wrapper, ok := mm.wrapped[fn]; ok {
		mm.use(fn, wrapper)
		return wrapper, nil
	}

	mm.nextID++
	wrapper := &MockWrapper{
		id:      mm.nextID,
		wrapped: fn,
		manager: mm,
		keptGen: mm.keptGen,
	}
	mm.wrapped[fn] = wrapper
	mm.use(fn, wrapper)

	return wrapper, nil
}

// use notes that the running file-scoped fixture, if any, uses wrapper. The caller must
// hold mm.mu.
func (mm *MockManager) use(fn starlark.Value, wrapper *MockWrapper) {
	if last := len(mm.fileScopes) - 1; last >= 0 {
		mm.fileScopes[last][fn] = wrapper
	}
}

// recordCall records a call to a mock. It keeps a copy of args: starlark-go's min
// and max use one tuple for all calls of their key function.
func (mm *MockManager) recordCall(wrapper *MockWrapper, args starlark.Tuple, kwargs []starlark.Tuple) {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	cfg := mm.config(wrapper)
	if cfg != nil {
		cfg.calls = append(cfg.calls, mockCall{args: slices.Clone(args), kwargs: kwargs})
	}
}

// setReturn sets the default return value for a mock.
func (mm *MockManager) setReturn(wrapper *MockWrapper, value starlark.Value) {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	cfg := mm.config(wrapper)
	if cfg != nil {
		cfg.returnValue = value
	}
	if kept := mm.keep(wrapper); kept != nil {
		kept.returnValue = value
	}
}

// setReturnForArgs sets the return value for specific arguments.
func (mm *MockManager) setReturnForArgs(wrapper *MockWrapper, call mockCall, value starlark.Value) {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	cfg := mm.config(wrapper)
	if cfg != nil {
		cfg.returns = append(cfg.returns, mockReturn{call: call, value: value})
	}
	if kept := mm.keep(wrapper); kept != nil {
		kept.returns = append(kept.returns, mockReturn{call: call, value: value})
	}
}

// getReturn returns the configured return value for given arguments. The last
// matching called_with definition wins over earlier ones and over the default.
func (mm *MockManager) getReturn(wrapper *MockWrapper, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	mm.mu.Lock()
	cfg := mm.config(wrapper)
	returns, fallback := cfg.returns, cfg.returnValue
	mm.mu.Unlock()

	// Compare without the lock: returns is append-only, and comparing can call
	// into values that this package does not control.
	call := mockCall{args: args, kwargs: kwargs}
	for _, ret := range slices.Backward(returns) {
		eq, err := ret.call.equal(call)
		if err != nil {
			return nil, fmt.Errorf("mock: comparing arguments with called_with: %w", err)
		}
		if eq {
			return ret.value, nil
		}
	}
	return fallback, nil
}

// wasCalled returns true if the mock was called at least once.
func (mm *MockManager) wasCalled(wrapper *MockWrapper) bool {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	cfg := mm.config(wrapper)
	return cfg != nil && len(cfg.calls) > 0
}

// callCount returns the number of times the mock was called.
func (mm *MockManager) callCount(wrapper *MockWrapper) int {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	cfg := mm.config(wrapper)
	if cfg == nil {
		return 0
	}
	return len(cfg.calls)
}

// getCalls returns all recorded calls for a mock.
func (mm *MockManager) getCalls(wrapper *MockWrapper) []mockCall {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	cfg := mm.config(wrapper)
	if cfg == nil {
		return nil
	}
	// Return a copy to avoid race conditions
	result := make([]mockCall, len(cfg.calls))
	copy(result, cfg.calls)
	return result
}

// MockWrapper wraps a callable to track calls and configure behavior.
type MockWrapper struct {
	id      int
	wrapped starlark.Value
	manager *MockManager
	// The fields below are guarded by manager.mu.
	cfg *mockConfig
	gen uint64
	// kept has the return values that file-scoped fixtures set.
	kept    mockConfig
	keptGen uint64
}

// String implements starlark.Value.
func (m *MockWrapper) String() string {
	return fmt.Sprintf("<mock #%d wrapping %s>", m.id, m.wrapped.String())
}

// Type implements starlark.Value.
func (m *MockWrapper) Type() string {
	return "mock"
}

// Freeze implements starlark.Value.
func (m *MockWrapper) Freeze() {}

// Truth implements starlark.Value.
func (m *MockWrapper) Truth() starlark.Bool {
	return true
}

// Hash implements starlark.Value.
func (m *MockWrapper) Hash() (uint32, error) {
	return uint32(m.id), nil
}

// Name implements starlark.Callable.
func (m *MockWrapper) Name() string {
	if callable, ok := m.wrapped.(starlark.Callable); ok {
		return callable.Name()
	}
	return "mock"
}

// CallInternal implements starlark.Callable.
func (m *MockWrapper) CallInternal(thread *starlark.Thread, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	// Record the call
	m.manager.recordCall(m, args, kwargs)

	// Check for configured return value
	ret, err := m.manager.getReturn(m, args, kwargs)
	if err != nil {
		return nil, err
	}
	if ret != nil {
		return ret, nil
	}

	// Fall through to wrapped function if no return configured
	callable, ok := m.wrapped.(starlark.Callable)
	if !ok {
		return starlark.None, nil
	}

	return starlark.Call(thread, callable, args, kwargs)
}

// MockWhen is a builder for configuring mock behavior.
type MockWhen struct {
	wrapper *MockWrapper
	args    starlark.Tuple
	kwargs  []starlark.Tuple
	hasArgs bool
}

// String implements starlark.Value.
func (w *MockWhen) String() string {
	return fmt.Sprintf("<mock.when(%s)>", w.wrapper.String())
}

// Type implements starlark.Value.
func (w *MockWhen) Type() string {
	return "mock_when"
}

// Freeze implements starlark.Value.
func (w *MockWhen) Freeze() {}

// Truth implements starlark.Value.
func (w *MockWhen) Truth() starlark.Bool {
	return true
}

// Hash implements starlark.Value.
func (w *MockWhen) Hash() (uint32, error) {
	return 0, fmt.Errorf("mock_when is not hashable")
}

// Attr implements starlark.HasAttrs.
func (w *MockWhen) Attr(name string) (starlark.Value, error) {
	switch name {
	case "then_return":
		return starlark.NewBuiltin("then_return", w.thenReturn), nil
	case "called_with":
		return starlark.NewBuiltin("called_with", w.calledWith), nil
	default:
		return nil, nil
	}
}

// AttrNames implements starlark.HasAttrs.
func (w *MockWhen) AttrNames() []string {
	return []string{"then_return", "called_with"}
}

// thenReturn sets the return value for this mock configuration.
func (w *MockWhen) thenReturn(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var value starlark.Value
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "value", &value); err != nil {
		return nil, err
	}

	if w.hasArgs {
		// Set return for specific args
		w.wrapper.manager.setReturnForArgs(w.wrapper, mockCall{args: w.args, kwargs: w.kwargs}, value)
	} else {
		// Set default return
		w.wrapper.manager.setReturn(w.wrapper, value)
	}

	return w.wrapper, nil
}

// calledWith specifies the arguments this configuration applies to.
func (w *MockWhen) calledWith(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return &MockWhen{
		wrapper: w.wrapper,
		args:    args,
		kwargs:  kwargs,
		hasArgs: true,
	}, nil
}

// NewMockFixture creates the mock fixture value.
// This is injected into tests that request a "mock" parameter.
func NewMockFixture(manager *MockManager) *starlarkstruct.Module {
	return &starlarkstruct.Module{
		Name: "mock",
		Members: starlark.StringDict{
			"wrap":       starlark.NewBuiltin("mock.wrap", mockWrap(manager)),
			"when":       starlark.NewBuiltin("mock.when", mockWhen(manager)),
			"was_called": starlark.NewBuiltin("mock.was_called", mockWasCalled(manager)),
			"call_count": starlark.NewBuiltin("mock.call_count", mockCallCount(manager)),
			"calls":      starlark.NewBuiltin("mock.calls", mockCalls(manager)),
			"reset":      starlark.NewBuiltin("mock.reset", mockReset(manager)),
		},
	}
}

// mockWrap wraps a callable to track calls.
func mockWrap(manager *MockManager) func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
	return func(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var fn starlark.Value
		if err := starlark.UnpackArgs(b.Name(), args, kwargs, "fn", &fn); err != nil {
			return nil, err
		}

		wrapper, err := manager.Wrap(fn)
		if err != nil {
			return nil, err
		}

		return wrapper, nil
	}
}

// mockWhen starts configuring a mock's behavior.
func mockWhen(manager *MockManager) func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
	return func(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var fn starlark.Value
		if err := starlark.UnpackArgs(b.Name(), args, kwargs, "fn", &fn); err != nil {
			return nil, err
		}

		wrapper, ok := fn.(*MockWrapper)
		if !ok {
			return nil, fmt.Errorf("mock.when: expected mock wrapper, got %s (use mock.wrap() first)", fn.Type())
		}

		return &MockWhen{wrapper: wrapper}, nil
	}
}

// mockWasCalled checks if a mock was called.
func mockWasCalled(manager *MockManager) func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
	return func(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var fn starlark.Value
		if err := starlark.UnpackArgs(b.Name(), args, kwargs, "fn", &fn); err != nil {
			return nil, err
		}

		wrapper, ok := fn.(*MockWrapper)
		if !ok {
			return nil, fmt.Errorf("mock.was_called: expected mock wrapper, got %s", fn.Type())
		}

		return starlark.Bool(manager.wasCalled(wrapper)), nil
	}
}

// mockCallCount returns the number of times a mock was called.
func mockCallCount(manager *MockManager) func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
	return func(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var fn starlark.Value
		if err := starlark.UnpackArgs(b.Name(), args, kwargs, "fn", &fn); err != nil {
			return nil, err
		}

		wrapper, ok := fn.(*MockWrapper)
		if !ok {
			return nil, fmt.Errorf("mock.call_count: expected mock wrapper, got %s", fn.Type())
		}

		return starlark.MakeInt(manager.callCount(wrapper)), nil
	}
}

// mockCalls returns a list of all calls made to a mock.
func mockCalls(manager *MockManager) func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
	return func(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var fn starlark.Value
		if err := starlark.UnpackArgs(b.Name(), args, kwargs, "fn", &fn); err != nil {
			return nil, err
		}

		wrapper, ok := fn.(*MockWrapper)
		if !ok {
			return nil, fmt.Errorf("mock.calls: expected mock wrapper, got %s", fn.Type())
		}

		calls := manager.getCalls(wrapper)
		result := make([]starlark.Value, len(calls))
		for i, call := range calls {
			// Convert to a dict with "args" and "kwargs" keys
			callDict := starlark.NewDict(2)
			_ = callDict.SetKey(starlark.String("args"), starlark.Tuple(call.args))

			// Convert kwargs to dict
			kwargsDict := starlark.NewDict(len(call.kwargs))
			for _, kw := range call.kwargs {
				if len(kw) == 2 {
					_ = kwargsDict.SetKey(kw[0], kw[1])
				}
			}
			_ = callDict.SetKey(starlark.String("kwargs"), kwargsDict)

			result[i] = callDict
		}

		return starlark.NewList(result), nil
	}
}

// mockReset clears all mock configurations.
func mockReset(manager *MockManager) func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
	return func(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		manager.clear()
		return starlark.None, nil
	}
}
