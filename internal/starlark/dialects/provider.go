// Package dialects composes the builtin sources shipped with Sky.
package dialects

import (
	"errors"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/builtins/loader"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// NewProvider combines dialect metadata and core documentation.
func NewProvider() builtins.Provider {
	return provider{
		ChainProvider: builtins.NewChainProvider(loader.NewProtoProvider(), loader.NewJSONProvider()),
		cache:         newProviderCache(),
	}
}

type builtinsKey struct {
	dialect string
	kind    filekind.Kind
	pin     string
}

type pinCacheEntry struct {
	pin   bazelPin
	mtime time.Time
	size  int64
	mode  fs.FileMode
	safe  bool
}

type providerCache struct {
	builtinsFast atomic.Pointer[map[builtinsKey]builtins.Builtins]
	modulesFast  atomic.Pointer[map[string][]builtins.TypeDef]

	mu       sync.Mutex
	builtins map[builtinsKey]builtins.Builtins
	modules  map[string][]builtins.TypeDef

	hoverOnce  sync.Once
	hoverTable map[string]builtins.Builtins

	pinMu sync.RWMutex
	pins  map[string]pinCacheEntry
}

func newProviderCache() *providerCache {
	return &providerCache{
		builtins: make(map[builtinsKey]builtins.Builtins),
		modules:  make(map[string][]builtins.TypeDef),
		pins:     make(map[string]pinCacheEntry),
	}
}

type provider struct {
	*builtins.ChainProvider
	cache   *providerCache
	root    string
	pinPath string
}

// ForProject returns a copy. Only the embedded data and derived caches are shared.
func (p provider) ForProject(root string) builtins.Provider {
	p.root = root
	if root != "" {
		p.pinPath = filepath.Join(root, ".bazelversion")
	} else {
		p.pinPath = ""
	}
	return p
}

// Builtins returns the names a file of the given kind can use.
// Callers treat the returned Builtins and its slices as read-only.
func (p provider) Builtins(dialect string, kind filekind.Kind) (builtins.Builtins, error) {
	d := strings.ToLower(dialect)
	var pin bazelPin
	if d == "bazel" && kind == filekind.KindMODULE {
		pin = p.bazelPin()
	}
	if p.cache == nil {
		return p.computeBuiltins(d, kind, pin)
	}
	key := builtinsKey{dialect: d, kind: kind, pin: pin.version}
	if m := p.cache.builtinsFast.Load(); m != nil {
		if cached, ok := (*m)[key]; ok {
			return cached, nil
		}
	}
	p.cache.mu.Lock()
	defer p.cache.mu.Unlock()
	if cached, ok := p.cache.builtins[key]; ok {
		return cached, nil
	}
	result, err := p.computeBuiltins(d, kind, pin)
	if err != nil {
		return builtins.Builtins{}, err
	}
	result = clipBuiltins(result)
	p.cache.builtins[key] = result
	next := make(map[builtinsKey]builtins.Builtins, len(p.cache.builtins))
	maps.Copy(next, p.cache.builtins)
	p.cache.builtinsFast.Store(&next)
	return result, nil
}

func (p provider) computeBuiltins(dialect string, kind filekind.Kind, pin bazelPin) (builtins.Builtins, error) {
	if dialect == "bazel" && kind == filekind.KindScl {
		// Reuse Bazel's documented signatures, but do not expose .bzl-only
		// globals to editor features in an .scl file.
		source, _ := p.ChainProvider.Builtins("bazel", filekind.KindBzl)
		env, _ := (predeclared.Provider{}).Environment("bazel", kind)
		result, _ := p.bazelCore()
		functions := make([]builtins.Signature, len(result.Functions), len(result.Functions)+len(env.Names))
		copy(functions, result.Functions)
		for _, name := range env.Names {
			found := false
			for _, fn := range source.Functions {
				if fn.Name == name {
					functions = append(functions, fn)
					found = true
					break
				}
			}
			if !found {
				functions = append(functions, builtins.Signature{Name: name})
			}
		}
		result.Functions = functions
		return result, nil
	}
	if dialect == "bazel" && (kind == filekind.KindREPO || kind == filekind.KindVENDOR) {
		env, _ := (predeclared.Provider{}).Environment("bazel", kind)
		result, err := p.bazelCore()
		// The core types repeat dict and list, and string is not a global.
		result.Types = nil
		functions := make([]builtins.Signature, len(result.Functions), len(result.Functions)+len(env.Names))
		copy(functions, result.Functions)
		for _, name := range env.Names {
			functions = append(functions, builtins.Signature{Name: name})
		}
		result.Functions = functions
		return result, err
	}
	if dialect == "bazel" && bazelCoreKinds[kind] {
		return p.withCore(kind, pin)
	}
	if p.UsesNativeCatalog(dialect, kind) {
		return p.buck2Core()
	}
	// The classifier gives Please's .plz files the generic dialect.
	if dialect == "starlark" && kind == filekind.KindBUILD {
		return p.pleaseCore()
	}
	return p.ChainProvider.Builtins(dialect, kind)
}

// bazelCore returns the core Starlark declarations as Bazel predeclares them.
func (p provider) bazelCore() (builtins.Builtins, error) {
	core, err := p.ChainProvider.Builtins("starlark", filekind.KindStarlark)
	if err != nil {
		return builtins.Builtins{}, err
	}
	functions := make([]builtins.Signature, 0, len(bazelGlobalFunctions))
	for _, fn := range core.Functions {
		if bazelGlobalFunctions[fn.Name] {
			functions = append(functions, adaptBazelCore(fn))
		}
	}
	return builtins.Builtins{
		Functions: functions,
		Types:     core.Types,
		Globals:   core.Globals,
	}, nil
}

// bazelCoreKinds are the Bazel files whose core builtins are layered under
// bundled host documentation by withCore.
var bazelCoreKinds = map[filekind.Kind]bool{
	filekind.KindBUILD:     true,
	filekind.KindBzl:       true,
	filekind.KindMODULE:    true,
	filekind.KindWORKSPACE: true,
}

// withCore composes the bundled Bazel documentation for kind, then the names
// the host predeclares without documentation, then the core Starlark
// builtins. Earlier sources win, so documented host signatures are kept.
// Missing generated host data is tolerated because the other layers still
// describe the file; any other load failure is reported.
func (p provider) withCore(kind filekind.Kind, pin bazelPin) (builtins.Builtins, error) {
	base, err := p.ChainProvider.Builtins("bazel", kind)
	if err != nil && !errors.Is(err, loader.ErrEmptyData) {
		return builtins.Builtins{}, err
	}
	core, err := p.bazelCore()
	if err != nil {
		return builtins.Builtins{}, err
	}
	known := make(map[string]bool, len(base.Functions)+len(base.Types)+len(base.Globals)+len(bundledModules)+2)
	for _, f := range base.Functions {
		known[f.Name] = true
	}
	for _, t := range base.Types {
		known[t.Name] = true
	}
	for _, g := range base.Globals {
		known[g.Name] = true
	}

	// Copy top-level slices so we never mutate the underlying provider's cache.
	functions := make([]builtins.Signature, len(base.Functions), len(base.Functions)+len(core.Functions))
	copy(functions, base.Functions)

	types := base.Types
	// The proto stores attr's methods on a type. Offer it once, as a
	// module, so completion never inserts a constructor call for attr.
	if kind == filekind.KindBzl {
		filtered := make([]builtins.TypeDef, 0, len(base.Types))
		for _, t := range base.Types {
			if t.Name != "attr" {
				filtered = append(filtered, t)
			}
		}
		types = filtered
	}

	// Modules are offered separately, see Modules.
	for _, m := range bundledModules {
		known[m.Name] = true
	}
	// These exist, but new code should not use them: do not offer them.
	known["proto_common_do_not_use"], known["py_internal"] = true, true

	env, _ := (predeclared.Provider{}).Environment("bazel", kind)
	globals := make([]builtins.Field, len(base.Globals), len(base.Globals)+len(env.Names)+len(core.Globals))
	copy(globals, base.Globals)
	for _, name := range env.Names {
		if !known[name] {
			known[name] = true
			globals = append(globals, builtins.Field{Name: name})
		}
	}
	for _, fn := range core.Functions {
		if !known[fn.Name] {
			functions = append(functions, fn)
		}
	}
	for _, g := range core.Globals {
		if !known[g.Name] {
			globals = append(globals, g)
		}
	}
	result := builtins.Builtins{
		Functions: functions,
		Types:     types,
		Globals:   globals,
	}
	// Apply release differences last so the predeclared names above cannot
	// restore a function that the project pin excludes.
	if kind == filekind.KindMODULE {
		pin.adjustModule(&result)
	}
	return result, nil
}

func (p provider) HoverFallback(dialect string, _ filekind.Kind, name string) builtins.Builtins {
	if strings.EqualFold(dialect, "bazel") {
		return p.bazelCoreHover(name)
	}
	return builtins.Builtins{}
}

// A project can select Buck2 for a .bzl file while keeping KindBzl.
func (provider) UsesNativeCatalog(dialect string, kind filekind.Kind) bool {
	return strings.EqualFold(dialect, "buck2") && (kind == filekind.KindBUCK || kind == filekind.KindBzl || kind == filekind.KindBzlBuck)
}

func (provider) DynamicExporter() string { return "load_symbols" }

func (p provider) NativeCatalog() (string, []builtins.Signature) {
	core, err := p.Builtins("buck2", filekind.KindBUCK)
	if err != nil {
		return "", nil
	}
	return "Sky’s bundled Buck2 core functions", core.Functions
}

// buck2Core returns the core Starlark builtins that starlark-rust, Buck2's
// interpreter, predeclares.
// https://github.com/facebook/starlark-rust/tree/main/starlark/src/stdlib
func (p provider) buck2Core() (builtins.Builtins, error) {
	core, err := p.ChainProvider.Builtins("starlark", filekind.KindStarlark)
	if err != nil {
		return builtins.Builtins{}, err
	}
	functions := make([]builtins.Signature, 0, len(core.Functions))
	for _, fn := range core.Functions {
		switch fn.Name {
		case "fail":
			fn.Params = []builtins.Param{{Name: "args", Variadic: true}}
		case "print":
			fn.Doc = "Prints a debug message to stderr."
		case "sorted":
			fn = adaptBazelCore(fn) // reverse is keyword-only here too
		}
		functions = append(functions, fn)
	}
	return builtins.Builtins{Functions: functions, Globals: core.Globals}, nil
}

// pleaseBuiltins are the core functions Please predeclares, with the
// parameters it declares for them.
// https://github.com/thought-machine/please/blob/master/rules/builtins.build_defs
var pleaseBuiltins = map[string][]builtins.Param{
	"all":       {{Name: "seq", Type: "list", Required: true}},
	"any":       {{Name: "seq", Type: "list", Required: true}},
	"bool":      {{Name: "b", Required: true}},
	"chr":       {{Name: "i", Type: "int", Required: true}},
	"enumerate": {{Name: "seq", Type: "list", Required: true}},
	"fail":      {{Name: "msg", Type: "str", Required: true}},
	"int":       {{Name: "s", Type: "str", Required: true}},
	"len":       {{Name: "obj", Type: "list | dict | str", Required: true}},
	"max":       {{Name: "seq", Type: "list", Required: true}, {Name: "key", Type: "function", Default: "None"}},
	"min":       {{Name: "seq", Type: "list", Required: true}, {Name: "key", Type: "function", Default: "None"}},
	"ord":       {{Name: "c", Type: "str", Required: true}},
	"range":     {{Name: "start", Type: "int", Required: true}, {Name: "stop", Type: "int", Default: "None"}, {Name: "step", Type: "int", Default: "1"}},
	"reversed":  {{Name: "seq", Type: "list", Required: true}},
	"sorted":    {{Name: "seq", Type: "list", Required: true}, {Name: "key", Type: "function", Default: "None"}, {Name: "reverse", Type: "bool", Default: "False"}},
	"str":       {{Name: "s", Required: true}},
	"zip":       {{Name: "args", Variadic: true}},
}

// pleaseDocs replaces the core documentation where it describes arguments
// that Please does not accept.
var pleaseDocs = map[string]string{
	"fail": "Stops evaluation with an error message",
	"int":  "Converts a string to an integer",
	"max":  "Returns the greatest item of a list",
	"min":  "Returns the least item of a list",
	"ord":  "Returns the code point of a single-character string",
}

// pleaseCore returns the core builtins of a Please BUILD file.
func (p provider) pleaseCore() (builtins.Builtins, error) {
	core, err := p.ChainProvider.Builtins("starlark", filekind.KindStarlark)
	if err != nil {
		return builtins.Builtins{}, err
	}
	functions := make([]builtins.Signature, 0, len(pleaseBuiltins))
	for _, fn := range core.Functions {
		if params, ok := pleaseBuiltins[fn.Name]; ok {
			fn.Params = slices.Clone(params)
			if doc, ok := pleaseDocs[fn.Name]; ok {
				fn.Doc = doc
			}
			functions = append(functions, fn)
		}
	}
	// Calling either fails; they exist to be named, as in isinstance(x, list).
	globals := make([]builtins.Field, len(core.Globals), len(core.Globals)+2)
	copy(globals, core.Globals)
	for _, name := range []string{"dict", "list"} {
		globals = append(globals, builtins.Field{Name: name, Doc: "Type name for isinstance(). Please cannot call it."})
	}
	return builtins.Builtins{Functions: functions, Globals: globals}, nil
}

func (provider) SemanticRules(dialect string, kind filekind.Kind) builtins.SemanticRules {
	var rules builtins.SemanticRules
	if dialect == "bazel" || dialect == "buck2" {
		rules.LabelPrefixes = []string{"//", ":", "@"}
	}
	if dialect == "bazel" && (kind == filekind.KindBzl || kind == filekind.KindBzlmod) {
		rules.Namespaces = []string{"native"}
	}
	return rules
}

// Modules adds Bazel's attr namespace only in .bzl files.
// Callers treat the returned slice and its contents as read-only.
func (p provider) Modules(dialect string, kind filekind.Kind) []builtins.TypeDef {
	if strings.EqualFold(dialect, "bazel") && kind == filekind.KindScl {
		return nil
	}
	if !strings.EqualFold(dialect, "bazel") || kind != filekind.KindBzl {
		return bundledModules
	}
	pin := p.bazelPin()
	if p.cache == nil {
		return p.computeBazelBzlModules(pin)
	}
	if m := p.cache.modulesFast.Load(); m != nil {
		if cached, ok := (*m)[pin.version]; ok {
			return cached
		}
	}
	p.cache.mu.Lock()
	defer p.cache.mu.Unlock()
	if cached, ok := p.cache.modules[pin.version]; ok {
		return cached
	}
	modules := p.computeBazelBzlModules(pin)
	p.cache.modules[pin.version] = modules
	next := make(map[string][]builtins.TypeDef, len(p.cache.modules))
	maps.Copy(next, p.cache.modules)
	p.cache.modulesFast.Store(&next)
	return modules
}

func (p provider) computeBazelBzlModules(pin bazelPin) []builtins.TypeDef {
	modules := make([]builtins.TypeDef, len(bundledModules), len(bundledModules)+1)
	copy(modules, bundledModules)
	source, _ := p.ChainProvider.Builtins("bazel", filekind.KindBzl)
	for _, t := range source.Types {
		if t.Name == "attr" {
			t.Methods = slices.Clone(t.Methods)
			pin.adjustAttr(&t)
			t.Methods = slices.Clip(t.Methods)
			t.Fields = slices.Clip(t.Fields)
			modules = append(modules, t)
		}
	}
	return slices.Clip(modules)
}

func clipBuiltins(b builtins.Builtins) builtins.Builtins {
	b.Functions = slices.Clip(b.Functions)
	for i := range b.Functions {
		b.Functions[i].Params = slices.Clip(b.Functions[i].Params)
	}
	b.Types = slices.Clip(b.Types)
	for i := range b.Types {
		b.Types[i].Fields = slices.Clip(b.Types[i].Fields)
		b.Types[i].Methods = slices.Clip(b.Types[i].Methods)
		for j := range b.Types[i].Methods {
			b.Types[i].Methods[j].Params = slices.Clip(b.Types[i].Methods[j].Params)
		}
	}
	b.Globals = slices.Clip(b.Globals)
	return b
}

var bundledModules = []builtins.TypeDef{
	{Name: "json", Methods: methods("decode", "encode", "indent")},
	{
		Name:    "math",
		Methods: methods("ceil", "floor", "round", "sqrt", "pow", "log", "exp"),
		Fields:  []builtins.Field{{Name: "pi"}, {Name: "e"}, {Name: "inf"}},
	},
	{Name: "time", Methods: methods("now", "parse_time", "parse_duration", "time", "from_timestamp")},
}

func methods(names ...string) []builtins.Signature {
	out := make([]builtins.Signature, len(names))
	for i, name := range names {
		out[i] = builtins.Signature{Name: name}
	}
	return out
}
