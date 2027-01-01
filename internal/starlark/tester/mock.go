package tester

import (
	"fmt"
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

	// A file-scoped fixture runs once, but each test that uses it must find its mocks as
	// if it had just run. So what fixtures do with mocks is recorded, and done again at
	// the first use in each later test. A test-scoped fixture that it uses runs again, if
	// it does something with mocks.

	// running has the fixtures that run now, innermost last.
	running []*fixtureRun
	// done has the last complete run of each fixture.
	done map[string]*fixtureRun
	// used has the fixtures whose steps were done in the current test.
	used map[string]bool
	// restored has earlier runs whose retained mocks were restored in this test.
	restored map[*fixtureRun]bool
	// retained records the dependency runs captured by file-scoped fixtures.
	retained map[string][]*fixtureRun
	// shared has the mocks in the runs of file-scoped fixtures. They stay the mocks of
	// their functions in all tests.
	shared map[starlark.Value]*MockWrapper
}

// fixtureRun is what a fixture did with mocks. It has no steps if neither the fixture nor
// one that it uses did anything with them.
type fixtureRun struct {
	steps []mockStep
	// mocks has the mocks in steps.
	mocks []*MockWrapper
	// fileScoped is also set in runs that a file-scoped fixture uses.
	fileScoped bool
}

// mockStep is the use of another fixture, or something done with a mock. The caller of
// do must hold the manager's mu.
type mockStep struct {
	fixture string
	run     *fixtureRun
	wrapper *MockWrapper
	do      func()
}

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
		wrapped:  make(map[starlark.Value]*MockWrapper),
		done:     make(map[string]*fixtureRun),
		used:     make(map[string]bool),
		restored: make(map[*fixtureRun]bool),
		retained: make(map[string][]*fixtureRun),
		shared:   make(map[starlark.Value]*MockWrapper),
	}
}

// startFile forgets the fixtures of the file before.
func (mm *MockManager) startFile() {
	mm.Reset()
	mm.mu.Lock()
	defer mm.mu.Unlock()
	clear(mm.done)
	clear(mm.shared)
	clear(mm.retained)
}

// startFixture records what the fixture does until finish is called.
func (mm *MockManager) startFixture(name string, fileScoped bool) (finish func(ok bool)) {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	run := &fixtureRun{fileScoped: fileScoped}
	if last := len(mm.running) - 1; last >= 0 && mm.running[last].fileScoped {
		run.fileScoped = true
	}
	mm.running = append(mm.running, run)
	mm.used[name] = true
	return func(ok bool) {
		mm.mu.Lock()
		defer mm.mu.Unlock()
		mm.running = mm.running[:len(mm.running)-1]
		if ok {
			mm.done[name] = run
			for _, old := range mm.retained[name] {
				mm.repeatMissing(old, run)
			}
			mm.addToOuter(name, run)
		} else {
			delete(mm.done, name)
		}
	}
}

// useFixture is called when a fixture is used that has run before. It returns the steps
// to do again, which are none if the current test has used the fixture already.
func (mm *MockManager) useFixture(name string) []mockStep {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	run := mm.done[name]
	if run == nil {
		return nil
	}
	mm.addToOuter(name, run)
	if mm.used[name] {
		return nil
	}
	mm.used[name] = true
	return run.steps
}

// repeat does a step again that is not the use of a fixture.
func (mm *MockManager) repeat(step mockStep) {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	step.do()
}

// addToOuter notes that the fixture that runs now uses another one, if that did something
// with mocks.
func (mm *MockManager) addToOuter(name string, run *fixtureRun) {
	last := len(mm.running) - 1
	if last < 0 || len(run.steps) == 0 {
		return
	}
	outer := mm.running[last]
	outer.steps = append(outer.steps, mockStep{fixture: name, run: run})
	if outer.fileScoped {
		mm.share(run)
		mm.retain(name, run)
	}
}

// retain records the fixture runs a file-scoped value may have kept. The
// snapshots stay in creation order so that their effects are replayed in order.
func (mm *MockManager) retain(name string, run *fixtureRun) {
	if slices.Contains(mm.retained[name], run) {
		return
	}
	mm.retained[name] = append(mm.retained[name], run)
	for _, step := range run.steps {
		if step.run != nil {
			mm.retain(step.fixture, step.run)
		}
	}
}

// share keeps the mocks of run for later tests, because a file-scoped fixture uses it.
func (mm *MockManager) share(run *fixtureRun) {
	run.fileScoped = true
	for _, wrapper := range run.mocks {
		mm.shared[wrapper.wrapped] = wrapper
	}
	for _, step := range run.steps {
		if used := mm.done[step.fixture]; used != nil && !used.fileScoped {
			mm.share(used)
		}
	}
}

// step does something with wrapper, or with all mocks if it is nil, and records that for
// the fixture that runs now. The caller must hold mm.mu.
func (mm *MockManager) step(wrapper *MockWrapper, do func()) {
	do()
	last := len(mm.running) - 1
	if last < 0 {
		return
	}
	run := mm.running[last]
	run.steps = append(run.steps, mockStep{wrapper: wrapper, do: do})
	if wrapper != nil {
		run.mocks = append(run.mocks, wrapper)
		if run.fileScoped {
			mm.shared[wrapper.wrapped] = wrapper
		}
	}
}

// repeatMissing restores retained mocks while their dependency runs again.
// The caller must hold mm.mu.
func (mm *MockManager) repeatMissing(old, current *fixtureRun) {
	if old == nil || current == nil || old == current {
		return
	}
	walk := func(root *fixtureRun, visit func(*MockWrapper)) {
		seen := make(map[*fixtureRun]bool)
		pending := []*fixtureRun{root}
		for len(pending) > 0 {
			run := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			if seen[run] {
				continue
			}
			seen[run] = true
			for _, step := range run.steps {
				if step.wrapper != nil {
					visit(step.wrapper)
				}
				if step.run != nil {
					pending = append(pending, step.run)
				}
			}
		}
	}
	touched := make(map[*MockWrapper]bool)
	walk(current, func(wrapper *MockWrapper) { touched[wrapper] = true })
	missing := make(map[*MockWrapper]bool)
	walk(old, func(wrapper *MockWrapper) {
		if !touched[wrapper] {
			missing[wrapper] = true
		}
	})
	var restore func(*fixtureRun)
	restore = func(run *fixtureRun) {
		if mm.restored[run] {
			return
		}
		mm.restored[run] = true
		for _, step := range run.steps {
			if step.run != nil {
				restore(step.run)
			} else if step.wrapper == nil {
				// mock.reset affects every wrapper, but replaying the global reset
				// would also erase the new run's configuration.
				for wrapper := range missing {
					wrapper.cfg = nil
				}
			} else if missing[step.wrapper] {
				step.do()
			}
		}
	}
	restore(old)
}

// Reset clears all mock configurations and call history in O(1) by bumping a
// generation; each wrapper lazily drops its state on next use. Wrappers keep
// working (with fresh state) because file-scoped fixtures may keep returning
// them to later tests, but the manager stops referencing them so discarded
// wrappers (e.g. one per parametrized case) can be collected.
func (mm *MockManager) Reset() {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	mm.gen++
	mm.wrapped = make(map[starlark.Value]*MockWrapper)
	clear(mm.used)
	clear(mm.restored)
}

// clear is mock.reset: it clears all configurations and call history in a test.
func (mm *MockManager) clear() {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	mm.step(nil, func() { mm.gen++ })
}

// config returns the wrapper's state for the current generation.
// The caller must hold mm.mu.
func (mm *MockManager) config(w *MockWrapper) *mockConfig {
	if w.cfg == nil || w.gen != mm.gen {
		w.cfg = &mockConfig{}
		w.gen = mm.gen
	}
	return w.cfg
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
	wrapper := mm.wrapped[fn]
	if wrapper == nil {
		wrapper = mm.shared[fn]
	}
	if wrapper == nil {
		mm.nextID++
		wrapper = &MockWrapper{
			id:      mm.nextID,
			wrapped: fn,
			manager: mm,
		}
	}
	mm.step(wrapper, func() { mm.wrapped[fn] = wrapper })

	return wrapper, nil
}

// recordCall records a call to a mock. It keeps a copy of args: starlark-go's min
// and max use one tuple for all calls of their key function.
func (mm *MockManager) recordCall(wrapper *MockWrapper, args starlark.Tuple, kwargs []starlark.Tuple) {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	call := mockCall{args: slices.Clone(args), kwargs: kwargs}
	mm.step(wrapper, func() {
		cfg := mm.config(wrapper)
		cfg.calls = append(cfg.calls, call)
	})
}

// setReturn sets the default return value for a mock.
func (mm *MockManager) setReturn(wrapper *MockWrapper, value starlark.Value) {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	mm.step(wrapper, func() { mm.config(wrapper).returnValue = value })
}

// setReturnForArgs sets the return value for specific arguments.
func (mm *MockManager) setReturnForArgs(wrapper *MockWrapper, call mockCall, value starlark.Value) {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	mm.step(wrapper, func() {
		cfg := mm.config(wrapper)
		cfg.returns = append(cfg.returns, mockReturn{call: call, value: value})
	})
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
	// cfg and gen are guarded by manager.mu.
	cfg *mockConfig
	gen uint64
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
