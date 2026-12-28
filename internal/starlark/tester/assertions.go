package tester

import (
	"fmt"
	"strings"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	"go.starlark.net/syntax"
)

// Thread local storage keys for test context
const (
	// SnapshotManagerKey is the thread-local key for the snapshot manager.
	SnapshotManagerKey = "skytest.snapshot_manager"
)

// NewAssertModule creates the built-in assert module.
//
// Available functions:
//   - assert.eq(a, b, msg=None) - Assert a == b
//   - assert.ne(a, b, msg=None) - Assert a != b
//   - assert.true(cond, msg=None) - Assert cond is truthy
//   - assert.false(cond, msg=None) - Assert cond is falsy
//   - assert.contains(container, item, msg=None) - Assert item in container
//   - assert.fails(fn, pattern=None) - Assert fn() raises error matching pattern
//   - assert.len(container, expected, msg=None) - Assert len(container) == expected
//   - assert.empty(container, msg=None) - Assert container is empty
//   - assert.not_empty(container, msg=None) - Assert container is not empty
//   - assert.lt(a, b, msg=None) - Assert a < b
//   - assert.le(a, b, msg=None) - Assert a <= b
//   - assert.gt(a, b, msg=None) - Assert a > b
//   - assert.ge(a, b, msg=None) - Assert a >= b
//   - assert.snapshot(value, name) - Assert value matches stored snapshot
func NewAssertModule() *starlarkstruct.Module {
	return &starlarkstruct.Module{
		Name: "assert",
		Members: starlark.StringDict{
			"eq":        starlark.NewBuiltin("assert.eq", assertEq),
			"ne":        starlark.NewBuiltin("assert.ne", assertNe),
			"true":      starlark.NewBuiltin("assert.true", assertTrue),
			"false":     starlark.NewBuiltin("assert.false", assertFalse),
			"contains":  starlark.NewBuiltin("assert.contains", assertContains),
			"fails":     starlark.NewBuiltin("assert.fails", assertFails),
			"lt":        starlark.NewBuiltin("assert.lt", assertLt),
			"le":        starlark.NewBuiltin("assert.le", assertLe),
			"gt":        starlark.NewBuiltin("assert.gt", assertGt),
			"ge":        starlark.NewBuiltin("assert.ge", assertGe),
			"len":       starlark.NewBuiltin("assert.len", assertLen),
			"empty":     starlark.NewBuiltin("assert.empty", assertEmpty),
			"not_empty": starlark.NewBuiltin("assert.not_empty", assertNotEmpty),
			"snapshot":  starlark.NewBuiltin("assert.snapshot", assertSnapshot),
		},
	}
}

// valuesEqual is starlark.Equal without its shortcut for a string on the left,
// which would not ask a host stub on the right.
func valuesEqual(x, y starlark.Value) (bool, error) {
	return starlark.Compare(syntax.EQL, x, y)
}

// Capture the rendered values at failure time, before a fixture can mutate them.
type equalityFailure struct {
	actual, expected string
}

func (e *equalityFailure) Error() string {
	return "assertion failed: expected " + e.actual + " == " + e.expected
}

// assertEq asserts that two values are equal.
func assertEq(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var a, expected starlark.Value
	var msg starlark.Value = starlark.None
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "a", &a, "b", &expected, "msg?", &msg); err != nil {
		return nil, err
	}

	eq, err := valuesEqual(a, expected)
	if err != nil {
		return nil, err
	}
	if !eq {
		// A custom message can intentionally hide the compared values.
		if s, ok := msg.(starlark.String); ok && s != "" {
			return nil, fmt.Errorf("assertion failed: %s", string(s))
		}
		return nil, &equalityFailure{actual: a.String(), expected: expected.String()}
	}
	return starlark.None, nil
}

// assertNe asserts that two values are not equal.
func assertNe(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var a, unexpected starlark.Value
	var msg starlark.Value = starlark.None
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "a", &a, "b", &unexpected, "msg?", &msg); err != nil {
		return nil, err
	}

	eq, err := valuesEqual(a, unexpected)
	if err != nil {
		return nil, err
	}
	if eq {
		return nil, assertionError(msg, "expected %s != %s", a, unexpected)
	}
	return starlark.None, nil
}

// assertTrue asserts that a value is truthy.
func assertTrue(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var cond starlark.Value
	var msg starlark.Value = starlark.None
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "cond", &cond, "msg?", &msg); err != nil {
		return nil, err
	}

	if !cond.Truth() {
		return nil, assertionError(msg, "expected %s to be true", cond)
	}
	return starlark.None, nil
}

// assertFalse asserts that a value is falsy.
func assertFalse(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var cond starlark.Value
	var msg starlark.Value = starlark.None
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "cond", &cond, "msg?", &msg); err != nil {
		return nil, err
	}

	if cond.Truth() {
		return nil, assertionError(msg, "expected %s to be false", cond)
	}
	return starlark.None, nil
}

// assertContains asserts that a container contains an item.
func assertContains(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var container, item starlark.Value
	var msg starlark.Value = starlark.None
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "container", &container, "item", &item, "msg?", &msg); err != nil {
		return nil, err
	}

	// Check if container supports "in" operator
	switch c := container.(type) {
	case *starlark.List:
		for i := 0; i < c.Len(); i++ {
			eq, _ := valuesEqual(c.Index(i), item)
			if eq {
				return starlark.None, nil
			}
		}
	case starlark.Tuple:
		for i := 0; i < c.Len(); i++ {
			eq, _ := valuesEqual(c.Index(i), item)
			if eq {
				return starlark.None, nil
			}
		}
	case starlark.Bytes:
		switch it := item.(type) {
		case starlark.Bytes:
			if strings.Contains(string(c), string(it)) {
				return starlark.None, nil
			}
		case starlark.Int:
			if n, ok := it.Int64(); ok && n >= 0 && n < 256 && strings.IndexByte(string(c), byte(n)) >= 0 {
				return starlark.None, nil
			}
		}
	case *starlark.Dict:
		_, found, _ := c.Get(item)
		if found {
			return starlark.None, nil
		}
	case *starlark.Set:
		found, _ := c.Has(item)
		if found {
			return starlark.None, nil
		}
	case starlark.String:
		if s, ok := item.(starlark.String); ok {
			if strings.Contains(string(c), string(s)) {
				return starlark.None, nil
			}
		}
	case starlark.Container: // range, whose type starlark does not export
		if found, _ := c.Has(item); found {
			return starlark.None, nil
		}
	default:
		return nil, fmt.Errorf("assert.contains: unsupported container type %s", container.Type())
	}
	_ = item.Type() // records a host stub, even if msg replaces the default text

	return nil, assertionError(msg, "expected %s to contain %s", container, item)
}

// assertFails asserts that a function raises an error.
func assertFails(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var fn starlark.Callable
	var patternValue starlark.Value = starlark.None
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "fn", &fn, "pattern?", &patternValue); err != nil {
		return nil, err
	}

	var pattern string
	if patternValue != starlark.None {
		var ok bool
		pattern, ok = starlark.AsString(patternValue)
		if !ok {
			return nil, fmt.Errorf("assert.fails: pattern must be a string or None, got %s", patternValue.Type())
		}
	}

	_, err := starlark.Call(thread, fn, nil, nil)
	if err == nil {
		return nil, fmt.Errorf("assert.fails: expected function to fail, but it succeeded")
	}

	// If pattern is provided, check that error message matches
	if pattern != "" {
		if !strings.Contains(err.Error(), string(pattern)) {
			return nil, fmt.Errorf("assert.fails: error %q does not match pattern %q", err.Error(), pattern)
		}
	}

	return starlark.None, nil
}

// assertLt asserts a < b.
func assertLt(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var a, expected starlark.Value
	var msg starlark.Value = starlark.None
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "a", &a, "b", &expected, "msg?", &msg); err != nil {
		return nil, err
	}

	cmp, err := starlark.Compare(syntax.LT, a, expected)
	if err != nil {
		return nil, err
	}
	if !cmp {
		return nil, assertionError(msg, "expected %s < %s", a, expected)
	}
	return starlark.None, nil
}

// assertLe asserts a <= b.
func assertLe(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var a, expected starlark.Value
	var msg starlark.Value = starlark.None
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "a", &a, "b", &expected, "msg?", &msg); err != nil {
		return nil, err
	}

	cmp, err := starlark.Compare(syntax.LE, a, expected)
	if err != nil {
		return nil, err
	}
	if !cmp {
		return nil, assertionError(msg, "expected %s <= %s", a, expected)
	}
	return starlark.None, nil
}

// assertGt asserts a > b.
func assertGt(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var a, expected starlark.Value
	var msg starlark.Value = starlark.None
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "a", &a, "b", &expected, "msg?", &msg); err != nil {
		return nil, err
	}

	cmp, err := starlark.Compare(syntax.GT, a, expected)
	if err != nil {
		return nil, err
	}
	if !cmp {
		return nil, assertionError(msg, "expected %s > %s", a, expected)
	}
	return starlark.None, nil
}

// assertGe asserts a >= b.
func assertGe(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var a, expected starlark.Value
	var msg starlark.Value = starlark.None
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "a", &a, "b", &expected, "msg?", &msg); err != nil {
		return nil, err
	}

	cmp, err := starlark.Compare(syntax.GE, a, expected)
	if err != nil {
		return nil, err
	}
	if !cmp {
		return nil, assertionError(msg, "expected %s >= %s", a, expected)
	}
	return starlark.None, nil
}

// assertLen asserts that a container has the expected length.
func assertLen(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var container starlark.Value
	var expected starlark.Int
	var msg starlark.Value = starlark.None
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "container", &container, "expected", &expected, "msg?", &msg); err != nil {
		return nil, err
	}

	// Get length of container
	actualLen, err := getLength(container)
	if err != nil {
		return nil, fmt.Errorf("assert.len: %v", err)
	}

	expectedLen, ok := expected.Int64()
	if !ok {
		return nil, fmt.Errorf("assert.len: expected length too large")
	}

	if int64(actualLen) != expectedLen {
		return nil, assertionError(msg, "expected len(%s) == %d, got %d", container.Type(), expectedLen, actualLen)
	}
	return starlark.None, nil
}

// assertEmpty asserts that a container is empty.
func assertEmpty(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var container starlark.Value
	var msg starlark.Value = starlark.None
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "container", &container, "msg?", &msg); err != nil {
		return nil, err
	}

	actualLen, err := getLength(container)
	if err != nil {
		return nil, fmt.Errorf("assert.empty: %v", err)
	}

	if actualLen != 0 {
		return nil, assertionError(msg, "expected %s to be empty, got length %d", container.Type(), actualLen)
	}
	return starlark.None, nil
}

// assertNotEmpty asserts that a container is not empty.
func assertNotEmpty(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var container starlark.Value
	var msg starlark.Value = starlark.None
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "container", &container, "msg?", &msg); err != nil {
		return nil, err
	}

	actualLen, err := getLength(container)
	if err != nil {
		return nil, fmt.Errorf("assert.not_empty: %v", err)
	}

	if actualLen == 0 {
		return nil, assertionError(msg, "expected %s to not be empty", container.Type())
	}
	return starlark.None, nil
}

// getLength returns the length of a Starlark value, or an error if it doesn't support len().
func getLength(v starlark.Value) (int, error) {
	n := starlark.Len(v)
	if n < 0 {
		return 0, fmt.Errorf("type %s has no len()", v.Type())
	}
	return n, nil
}

// assertionError creates an assertion error with optional custom message.
func assertionError(customMsg starlark.Value, format string, args ...any) error {
	if customMsg != starlark.None {
		if s, ok := customMsg.(starlark.String); ok && s != "" {
			return fmt.Errorf("assertion failed: %s", string(s))
		}
	}
	return fmt.Errorf("assertion failed: "+format, args...)
}

// assertSnapshot compares a value against a stored snapshot.
// On first run, creates the snapshot. On subsequent runs, compares and fails if different.
// Use --update-snapshots to update snapshots instead of failing on mismatch.
func assertSnapshot(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var value starlark.Value
	var name starlark.String
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "value", &value, "name", &name); err != nil {
		return nil, err
	}

	// Get snapshot manager from thread local storage
	smVal := thread.Local(SnapshotManagerKey)
	if smVal == nil {
		return nil, fmt.Errorf("assert.snapshot: snapshot testing not enabled (no snapshot manager)")
	}

	sm, ok := smVal.(*SnapshotManager)
	if !ok {
		return nil, fmt.Errorf("assert.snapshot: invalid snapshot manager type")
	}

	// Compare value against snapshot
	if err := sm.Compare(value, string(name)); err != nil {
		return nil, fmt.Errorf("assert.snapshot: %w", err)
	}

	return starlark.None, nil
}
