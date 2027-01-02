package tester

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	"go.starlark.net/syntax"
)

// Host stubs let a file run without its host. The runner knows no host: a stub
// file, written in Starlark by the user or a dialect, says which names exist.
//
// Such a file can write real replacements as ordinary functions. For everything
// else it uses the stub module, whose values can be stored and passed on but
// hold no information. Any attempt to get some out of them is misuse, and
// misuse fails the test. An error alone cannot do that: some operations have no
// way to fail, comparisons between types answer without asking the value, and a
// test can catch errors with assert.fails or expect them with xfail. So misuse
// is recorded, and the runner checks the record after each file and each test.
//
// The interpreter calls Type on both sides before it compares values of
// different Go types, and to describe a value that has the wrong type. So Type
// records misuse as well, and the type function gets a replacement that knows
// placeholders.

// stubMisuse is the error for using a host stub.
type stubMisuse struct{ name, use string }

func (e *stubMisuse) Error() string {
	return fmt.Sprintf("host stub %s has no implementation: it cannot be %s in a test", e.name, e.use)
}

// StubLog keeps the first misuse since the last take.
type StubLog struct{ first *stubMisuse }

func (l *StubLog) record(name, use string) error {
	misuse := &stubMisuse{name: name, use: use}
	if l.first == nil {
		l.first = misuse
	}
	return misuse
}

// Inspect isolates debugger operations such as formatting a placeholder or
// evaluating a watch. Defer the returned function to restore any real misuse.
func (l *StubLog) Inspect() func() {
	saved := l.first
	l.first = nil
	return func() { l.first = saved }
}

// Take empties the log and combines what it held with err, the error of the
// code that ran since the last call.
func (l *StubLog) Take(err error) error {
	misuse := l.first
	l.first = nil
	if misuse == nil {
		return err
	}
	if reported := (*stubMisuse)(nil); errors.As(err, &reported) {
		return err
	}
	return errors.Join(misuse, err)
}

// IsStubMisuse reports whether err includes the use of a placeholder, which is never the
// failure that an xfail mark expects.
func IsStubMisuse(err error) bool {
	misuse := (*stubMisuse)(nil)
	return errors.As(err, &misuse)
}

// hostValue stands for a host value of which only the type is known. A module
// also has members.
type hostValue struct {
	name    string
	typ     string
	members starlark.StringDict
	log     *StubLog
}

var (
	_ starlark.Callable   = (*hostValue)(nil)
	_ starlark.HasAttrs   = (*hostValue)(nil)
	_ starlark.HasBinary  = (*hostValue)(nil)
	_ starlark.HasUnary   = (*hostValue)(nil)
	_ starlark.Comparable = (*hostValue)(nil)
	_ starlark.Sequence   = (*hostValue)(nil)
)

func (v *hostValue) Name() string { return v.name }
func (v *hostValue) Freeze()      {}

// Type never returns v.typ. That name can be the one of a core type, whose
// comparison would then expect its own Go type.
func (v *hostValue) Type() string {
	_ = v.log.record(v.name, "compared with, or used as, another type")
	return "host stub"
}

func (v *hostValue) String() string {
	_ = v.log.record(v.name, "converted to a string")
	return "<host stub " + v.name + ">"
}

func (v *hostValue) Truth() starlark.Bool {
	_ = v.log.record(v.name, "used as a condition")
	return true
}

func (v *hostValue) Hash() (uint32, error) { return 0, v.log.record(v.name, "used as a key") }

func (v *hostValue) CallInternal(*starlark.Thread, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
	return nil, v.log.record(v.name, "called")
}

func (v *hostValue) Attr(name string) (starlark.Value, error) {
	if member, ok := v.members[name]; ok {
		return member, nil
	}
	return nil, v.log.record(v.name+"."+name, "read")
}

func (v *hostValue) AttrNames() []string {
	_ = v.log.record(v.name, "listed")
	return v.members.Keys()
}

func (v *hostValue) Binary(op syntax.Token, _ starlark.Value, _ starlark.Side) (starlark.Value, error) {
	return nil, v.log.record(v.name, "used with "+op.String())
}

func (v *hostValue) Unary(op syntax.Token) (starlark.Value, error) {
	return nil, v.log.record(v.name, "used with "+op.String())
}

func (v *hostValue) CompareSameType(op syntax.Token, y starlark.Value, _ int) (bool, error) {
	if other, ok := y.(*hostValue); ok && v == other && (op == syntax.EQL || op == syntax.NEQ) {
		return op == syntax.EQL, nil
	}
	return false, v.log.record(v.name, "compared")
}

func (v *hostValue) Len() int {
	_ = v.log.record(v.name, "measured")
	return 0
}

func (v *hostValue) Iterate() starlark.Iterator {
	_ = v.log.record(v.name, "iterated")
	return starlark.Tuple(nil).Iterate()
}

// MarshalJSON is the first thing json.encode asks for.
func (v *hostValue) MarshalJSON() ([]byte, error) {
	return nil, v.log.record(v.name, "encoded")
}

// recordType makes structs that are equal only to structs of the same record
// type. It is a working value, not a placeholder, except that its text is not
// known.
type recordType struct {
	typ    string
	fields []string // sorted; nil allows any name
	init   starlark.Callable
	tag    *recordTag
	log    *StubLog
}

func (t *recordType) Type() string          { return t.typ }
func (t *recordType) Name() string          { return t.typ }
func (t *recordType) Freeze()               {}
func (t *recordType) Truth() starlark.Bool  { return true }
func (t *recordType) Hash() (uint32, error) { return starlark.String(t.typ).Hash() }

func (t *recordType) String() string {
	_ = t.log.record(t.typ, "converted to a string")
	return "<host stub " + t.typ + ">"
}

func (t *recordType) CallInternal(thread *starlark.Thread, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if t.init != nil {
		result, err := starlark.Call(thread, t.init, args, kwargs)
		if err != nil {
			return nil, err
		}
		fields, ok := result.(*starlark.Dict)
		if !ok {
			return nil, fmt.Errorf("%s: init must return a dict, got %s", t.typ, result.Type())
		}
		args, kwargs = nil, fields.Items()
	}
	if len(args) > 0 {
		return nil, fmt.Errorf("%s: unexpected positional arguments", t.typ)
	}
	for _, kwarg := range kwargs {
		name, ok := starlark.AsString(kwarg[0])
		if !ok {
			return nil, fmt.Errorf("%s: field names must be strings, got %s", t.typ, kwarg[0].Type())
		}
		if t.fields != nil && !slices.Contains(t.fields, name) {
			return nil, fmt.Errorf("%s: unexpected field %q (declared: %s)", t.typ, name, strings.Join(t.fields, ", "))
		}
	}
	return starlarkstruct.FromKeywords(t.tag, kwargs), nil
}

// recordTag is what the structs of one record type have in common. It is only
// visible as the start of their text.
type recordTag struct{ *recordType }

func (*recordTag) String() string { return "struct" }

// typeOf replaces the type function where stubs are in use. The functions of a
// stub file stand for functions built into the host.
func (r *Runner) typeOf(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) == 1 && len(kwargs) == 0 {
		switch v := args[0].(type) {
		case *hostValue:
			return starlark.String(v.typ), nil
		case *starlark.Function:
			if r.inStubFile(v) {
				return starlark.String("builtin_function_or_method"), nil
			}
		}
	}
	return callUniverse(thread, "type", args, kwargs)
}

// intOf replaces the int function where stubs are in use. With a base, int
// rejects a value that is not a string without asking for its type.
func intOf(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	values := slices.Clone(args)
	for _, kwarg := range kwargs {
		values = append(values, kwarg[1])
	}
	for _, arg := range values {
		if v, ok := arg.(*hostValue); ok {
			return nil, v.log.record(v.name, "converted to an int")
		}
	}
	return callUniverse(thread, "int", args, kwargs)
}

// callUniverse calls a function of the language without a line of its own in
// tracebacks.
func callUniverse(thread *starlark.Thread, name string, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return starlark.Universe[name].(*starlark.Builtin).CallInternal(thread, args, kwargs)
}

func (r *Runner) inStubFile(fn *starlark.Function) bool {
	return slices.Contains(r.stubNames, fn.Position().Filename())
}

// coreTypes are the names that type() returns for the values of the language.
// Records may not reuse them, because some comparisons trust the name.
var coreTypes = []string{
	"NoneType", "bool", "builtin_function_or_method", "bytes", "dict",
	"float", "function", "int", "list", "module",
	"range", "set", "string", "struct", "tuple",
}

var errEmptyType = errors.New("the type must not be empty")

// realTypes are the types that a placeholder may not have. The interpreter
// finds a string unequal to anything else without asking the other value, and
// the % operator treats tuples and dicts specially. The others are plain values
// that a stub file can write down as well.
var realTypes = []string{"string", "bytes", "int", "float", "bool", "NoneType", "tuple", "dict"}

func checkPlaceholderType(typ string) error {
	if typ == "" {
		return errEmptyType
	}
	if slices.Contains(realTypes, typ) {
		return fmt.Errorf("a placeholder cannot have type %q: give a real value", typ)
	}
	return nil
}

// newStubModule returns the module "stub", predeclared only in stub files.
func newStubModule(log *StubLog) starlark.Value {
	return &starlarkstruct.Module{
		Name: "stub",
		Members: starlark.StringDict{
			"value": starlark.NewBuiltin("stub.value", func(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
				v := &hostValue{log: log}
				if err := starlark.UnpackArgs(b.Name(), args, kwargs, "name", &v.name, "type", &v.typ); err != nil {
					return nil, err
				}
				if err := checkPlaceholderType(v.typ); err != nil {
					return nil, fmt.Errorf("%s: %w", b.Name(), err)
				}
				return v, nil
			}),
			"module": starlark.NewBuiltin("stub.module", func(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
				v := &hostValue{members: make(starlark.StringDict, len(kwargs)), log: log}
				if err := starlark.UnpackPositionalArgs(b.Name(), args, nil, 1, &v.name); err != nil {
					return nil, err
				}
				for _, kwarg := range kwargs {
					v.members[string(kwarg[0].(starlark.String))] = kwarg[1]
				}
				// A host names the type of a module after the module.
				v.typ = v.name
				if err := checkPlaceholderType(v.typ); err != nil {
					return nil, fmt.Errorf("%s: %w", b.Name(), err)
				}
				return v, nil
			}),
			"record": starlark.NewBuiltin("stub.record", func(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
				t := &recordType{log: log}
				var fields, init starlark.Value = starlark.None, starlark.None
				if err := starlark.UnpackArgs(b.Name(), args, kwargs, "type", &t.typ, "fields?", &fields, "init?", &init); err != nil {
					return nil, err
				}
				if t.typ == "" {
					return nil, fmt.Errorf("%s: %w", b.Name(), errEmptyType)
				}
				if slices.Contains(coreTypes, t.typ) {
					return nil, fmt.Errorf("%s: type %q belongs to the language", b.Name(), t.typ)
				}
				if fields != starlark.None {
					names, ok := fields.(starlark.Iterable)
					if !ok {
						return nil, fmt.Errorf("%s: fields must be a list or a dict of names, got %s", b.Name(), fields.Type())
					}
					t.fields = []string{}
					for name := range starlark.Elements(names) {
						s, ok := starlark.AsString(name)
						if !ok {
							return nil, fmt.Errorf("%s: field names must be strings, got %s", b.Name(), name.Type())
						}
						t.fields = append(t.fields, s)
					}
					slices.Sort(t.fields)
				}
				t.tag = &recordTag{t}
				if init == starlark.None {
					return t, nil
				}
				fn, ok := init.(starlark.Callable)
				if !ok {
					return nil, fmt.Errorf("%s: init must be a function, got %s", b.Name(), init.Type())
				}
				raw := *t
				raw.typ = "RawConstructor"
				t.init = fn
				return starlark.Tuple{t, &raw}, nil
			}),
		},
	}
}

// loadStubs runs the stub files in order and adds their public names to
// predeclared, so that every later file sees them. Each stub file sees the
// names of the ones before it. The names are frozen, like those of any module.
func (r *Runner) loadStubs(predeclared starlark.StringDict) error {
	if len(r.opts.Stubs) > 0 {
		predeclared["type"] = starlark.NewBuiltin("type", r.typeOf)
		predeclared["int"] = starlark.NewBuiltin("int", intOf)
	}
	for _, path := range r.opts.Stubs {
		src, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("reading stubs %s: %w", path, err)
		}
		env := make(starlark.StringDict, len(predeclared)+1)
		maps.Copy(env, predeclared)
		env["stub"] = newStubModule(&r.stubs)
		thread := &starlark.Thread{
			Name:  path,
			Print: r.capturePrint,
			Load: func(*starlark.Thread, string) (starlark.StringDict, error) {
				return nil, errors.New("a stub file cannot load other files; pass each one to skytest")
			},
		}
		globals, err := r.execFile(thread, path, src, env)
		if err != nil {
			return fmt.Errorf("executing stubs %s: %w", r.names.Name(path), err)
		}
		for name, value := range globals {
			if !strings.HasPrefix(name, "_") {
				predeclared[name] = value
			}
		}
	}
	return nil
}

// applyStubMisuse fails a test that used a placeholder in its body, setup,
// fixtures or teardown. That is never the failure an xfail mark expects.
// Fixture values that outlive the test may hold what it got from a placeholder,
// so they are computed again for the next test.
func (r *Runner) applyStubMisuse(result *TestResult, fixtures *FixtureRegistry) {
	if r.stubs.first == nil {
		return
	}
	clear(fixtures.cache)
	result.Error = r.stubs.Take(result.Error)
	result.Passed = false
	result.bodyFailed = false
}
