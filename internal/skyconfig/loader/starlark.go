package loader

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/albertocavalcante/sky/internal/skyconfig"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/source"
	"go.starlark.net/starlark"
)

// DefaultStarlarkTimeout is the default execution timeout for Starlark config files.
const DefaultStarlarkTimeout = 5 * time.Second

// ErrConfigureNotFound is returned when sky.star doesn't define a configure() function.
var ErrConfigureNotFound = errors.New("sky.star must define a configure() function")

// ErrConfigureReturnType is returned when configure() doesn't return a dict.
var ErrConfigureReturnType = errors.New("configure() must return a dict")

// LoadStarlarkConfig loads a configuration from a Starlark file.
// The file must define a configure() function that returns a dict.
// The execution is sandboxed: no filesystem or network access, with a timeout.
func LoadStarlarkConfig(path string, timeout time.Duration) (*skyconfig.Config, error) {
	return loadStarlarkConfigContext(context.Background(), path, timeout)
}

func loadStarlarkConfigContext(parent context.Context, path string, timeout time.Duration) (*skyconfig.Config, error) {
	data, err := filekind.ReadConfigFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading config file %s: %w", path, err)
	}

	// Create a cancellable context for timeout
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	// Create thread with timeout
	thread := &starlark.Thread{
		Name: path,
	}

	// Set up cancellation
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			reason := ctx.Err().Error()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				reason = "execution timeout"
			}
			thread.Cancel(reason)
		case <-done:
		}
	}()
	defer close(done)

	// Execute the file with sandboxed predeclared
	globals, err := starlark.ExecFile(thread, path, source.WithoutBOM(data), configPredeclared())
	if err != nil {
		return nil, fmt.Errorf("executing config %s: %w", path, err)
	}

	// Look for configure function
	configureFn, ok := globals["configure"]
	if !ok {
		return nil, fmt.Errorf("%s: %w", path, ErrConfigureNotFound)
	}

	fn, ok := configureFn.(*starlark.Function)
	if !ok {
		return nil, fmt.Errorf("%s: configure must be a function, got %s", path, configureFn.Type())
	}

	// Call configure()
	result, err := starlark.Call(thread, fn, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: calling configure(): %w", path, err)
	}

	// Convert result to Config
	dict, ok := result.(*starlark.Dict)
	if !ok {
		return nil, fmt.Errorf("%s: %w, got %s", path, ErrConfigureReturnType, result.Type())
	}

	known := skyconfig.KnownKeyPaths()
	if unknown := unknownDictKeys(dict, "", known); len(unknown) > 0 {
		// The paths in the error have dots, but a dictionary key must not.
		const nested = `use nested tables, such as {"test": {"coverage": {"fail_under": 90}}}, not keys with dots`
		return nil, fmt.Errorf("%w; %s", skyconfig.UnknownKeysError(path, unknown, known), nested)
	}

	return dictToConfig(dict)
}

// configPredeclared returns the predeclared values for config Starlark files.
// This is a sandboxed environment with no filesystem or network access.
func configPredeclared() starlark.StringDict {
	return starlark.StringDict{
		"getenv":    starlark.NewBuiltin("getenv", builtinGetenv),
		"host_os":   starlark.String(runtime.GOOS),
		"host_arch": starlark.String(runtime.GOARCH),
		"duration":  starlark.NewBuiltin("duration", builtinDuration),
		"struct":    starlark.NewBuiltin("struct", builtinStruct),
	}
}

// builtinGetenv implements getenv(name, default="") -> string.
func builtinGetenv(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var name string
	var defaultVal starlark.String
	if err := starlark.UnpackArgs("getenv", args, kwargs, "name", &name, "default?", &defaultVal); err != nil {
		return nil, err
	}

	val := os.Getenv(name)
	if val == "" {
		return defaultVal, nil
	}
	return starlark.String(val), nil
}

// builtinDuration implements duration(s) -> string.
// Validates that the string is a valid Go duration.
func builtinDuration(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var s string
	if err := starlark.UnpackArgs("duration", args, kwargs, "s", &s); err != nil {
		return nil, err
	}

	// Validate the duration format
	if _, err := time.ParseDuration(s); err != nil {
		return nil, fmt.Errorf("invalid duration %q: %w", s, err)
	}

	return starlark.String(s), nil
}

// builtinStruct implements a simple struct constructor.
func builtinStruct(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) > 0 {
		return nil, errors.New("struct: positional arguments not allowed")
	}

	// Create a dict from kwargs
	d := starlark.NewDict(len(kwargs))
	for _, kv := range kwargs {
		if err := d.SetKey(starlark.String(string(kv[0].(starlark.String))), kv[1]); err != nil {
			return nil, err
		}
	}
	return d, nil
}

// dictToConfig converts a Starlark dict to a Config struct.
func dictToConfig(d *starlark.Dict) (*skyconfig.Config, error) {
	cfg := skyconfig.DefaultConfig()

	if value, found, _ := d.Get(starlark.String("check")); found {
		section, ok := value.(*starlark.Dict)
		if !ok {
			return nil, fmt.Errorf("check must be a dict, got %s", value.Type())
		}
		if err := parseCheckConfig(section, &cfg.Check); err != nil {
			return nil, fmt.Errorf("parsing check config: %w", err)
		}
	}

	// Extract "test" section
	if testVal, found, _ := d.Get(starlark.String("test")); found {
		testDict, ok := testVal.(*starlark.Dict)
		if !ok {
			return nil, fmt.Errorf("test must be a dict, got %s", testVal.Type())
		}
		if err := parseTestConfig(testDict, &cfg.Test); err != nil {
			return nil, fmt.Errorf("parsing test config: %w", err)
		}
	}

	// Extract "lint" section
	if lintVal, found, _ := d.Get(starlark.String("lint")); found {
		lintDict, ok := lintVal.(*starlark.Dict)
		if !ok {
			return nil, fmt.Errorf("lint must be a dict, got %s", lintVal.Type())
		}
		if err := parseLintConfig(lintDict, &cfg.Lint); err != nil {
			return nil, fmt.Errorf("parsing lint config: %w", err)
		}
	}

	if value, found, _ := d.Get(starlark.String("dialect")); found {
		section, ok := value.(*starlark.Dict)
		if !ok {
			return nil, fmt.Errorf("dialect must be a dict, got %s", value.Type())
		}
		if err := parseDialectConfig(section, &cfg.Dialect); err != nil {
			return nil, fmt.Errorf("parsing dialect config: %w", err)
		}
	}

	return cfg, nil
}

// parseDialectConfig parses the dialect section from a Starlark dict.
func parseDialectConfig(d *starlark.Dict, cfg *skyconfig.DialectConfig) error {
	if err := parseString(d, "default", &cfg.Default); err != nil {
		return err
	}
	if err := parseStringList(d, "definitions", &cfg.Definitions); err != nil {
		return err
	}
	value, found, _ := d.Get(starlark.String("rules"))
	if !found {
		return nil
	}
	list, ok := value.(*starlark.List)
	if !ok {
		return fmt.Errorf("rules must be a list, got %s", value.Type())
	}
	for i := range list.Len() {
		dict, ok := list.Index(i).(*starlark.Dict)
		if !ok {
			return fmt.Errorf("rules[%d] must be a dict, got %s", i, list.Index(i).Type())
		}
		var rule skyconfig.DialectRule
		if err := parseStringList(dict, "paths", &rule.Paths); err != nil {
			return fmt.Errorf("rules[%d]: %w", i, err)
		}
		if err := parseString(dict, "use", &rule.Use); err != nil {
			return fmt.Errorf("rules[%d]: %w", i, err)
		}
		cfg.Rules = append(cfg.Rules, rule)
	}
	return nil
}

func parseCheckConfig(d *starlark.Dict, cfg *skyconfig.CheckConfig) error {
	if value, found, _ := d.Get(starlark.String("warnings_as_errors")); found {
		flag, ok := value.(starlark.Bool)
		if !ok {
			return fmt.Errorf("warnings_as_errors must be a bool")
		}
		cfg.WarningsAsErrors = bool(flag)
	}
	if value, found, _ := d.Get(starlark.String("severity")); found {
		severity, ok := value.(*starlark.Dict)
		if !ok {
			return fmt.Errorf("severity must be a dict")
		}
		for _, entry := range []struct {
			key string
			dst *string
		}{{"unknown_name", &cfg.Severity.UnknownName}, {"unused", &cfg.Severity.Unused}, {"rejected_syntax", &cfg.Severity.RejectedSyntax}} {
			if v, found, _ := severity.Get(starlark.String(entry.key)); found {
				text, ok := starlark.AsString(v)
				if !ok {
					return fmt.Errorf("severity.%s must be a string", entry.key)
				}
				*entry.dst = text
			}
		}
	}
	return nil
}

// parseTestConfig parses the test section from a Starlark dict.
func parseTestConfig(d *starlark.Dict, cfg *skyconfig.TestConfig) error {
	// timeout
	if v, found, _ := d.Get(starlark.String("timeout")); found {
		s, ok := starlark.AsString(v)
		if !ok {
			return fmt.Errorf("timeout must be a string, got %s", v.Type())
		}
		dur, err := time.ParseDuration(s)
		if err != nil {
			return fmt.Errorf("invalid timeout %q: %w", s, err)
		}
		if dur < 0 {
			return fmt.Errorf("timeout must be nonnegative: %q", s)
		}
		cfg.Timeout = skyconfig.Duration{Duration: dur, Set: true}
	}

	// parallel
	if v, found, _ := d.Get(starlark.String("parallel")); found {
		switch val := v.(type) {
		case starlark.String:
			cfg.Parallel = string(val)
		case starlark.Int:
			i, ok := val.Int64()
			if !ok {
				return fmt.Errorf("parallel integer out of range: %s", val)
			}
			cfg.Parallel = fmt.Sprintf("%d", i)
		default:
			return fmt.Errorf("parallel must be a string or int, got %s", v.Type())
		}
	}

	// prelude
	if err := parseStringList(d, "prelude", &cfg.Prelude); err != nil {
		return err
	}

	// stubs
	if err := parseStringList(d, "stubs", &cfg.Stubs); err != nil {
		return err
	}

	// repos
	if v, found, _ := d.Get(starlark.String("repos")); found {
		dict, ok := v.(*starlark.Dict)
		if !ok {
			return fmt.Errorf("repos must be a dict, got %s", v.Type())
		}
		cfg.Repos = make(map[string]string, dict.Len())
		for _, item := range dict.Items() {
			name, ok := starlark.AsString(item[0])
			if !ok {
				return fmt.Errorf("repos key must be a string, got %s", item[0].Type())
			}
			dir, ok := starlark.AsString(item[1])
			if !ok {
				return fmt.Errorf("repos[%q] must be a string, got %s", name, item[1].Type())
			}
			cfg.Repos[name] = dir
		}
	}

	// prefix
	if v, found, _ := d.Get(starlark.String("prefix")); found {
		s, ok := starlark.AsString(v)
		if !ok {
			return fmt.Errorf("prefix must be a string, got %s", v.Type())
		}
		cfg.Prefix = s
	}

	// fail_fast
	if v, found, _ := d.Get(starlark.String("fail_fast")); found {
		b, ok := v.(starlark.Bool)
		if !ok {
			return fmt.Errorf("fail_fast must be a bool, got %s", v.Type())
		}
		cfg.FailFast = bool(b)
	}

	// verbose
	if v, found, _ := d.Get(starlark.String("verbose")); found {
		b, ok := v.(starlark.Bool)
		if !ok {
			return fmt.Errorf("verbose must be a bool, got %s", v.Type())
		}
		cfg.Verbose = bool(b)
	}

	// coverage
	if v, found, _ := d.Get(starlark.String("coverage")); found {
		coverageDict, ok := v.(*starlark.Dict)
		if !ok {
			return fmt.Errorf("coverage must be a dict, got %s", v.Type())
		}
		if err := parseCoverageConfig(coverageDict, &cfg.Coverage); err != nil {
			return fmt.Errorf("parsing coverage config: %w", err)
		}
	}

	return nil
}

// parseCoverageConfig parses the coverage section from a Starlark dict.
func parseCoverageConfig(d *starlark.Dict, cfg *skyconfig.CoverageConfig) error {
	// enabled
	if v, found, _ := d.Get(starlark.String("enabled")); found {
		b, ok := v.(starlark.Bool)
		if !ok {
			return fmt.Errorf("enabled must be a bool, got %s", v.Type())
		}
		cfg.Enabled = bool(b)
	}

	// fail_under
	if v, found, _ := d.Get(starlark.String("fail_under")); found {
		switch val := v.(type) {
		case starlark.Int:
			i, ok := val.Int64()
			if !ok {
				return fmt.Errorf("fail_under: %s is out of range: must be between 0 and 100", val)
			}
			cfg.FailUnder = float64(i)
		case starlark.Float:
			cfg.FailUnder = float64(val)
		default:
			return fmt.Errorf("fail_under must be a number, got %s", v.Type())
		}
		if err := skyconfig.ValidateCoverageThreshold(cfg.FailUnder); err != nil {
			return fmt.Errorf("fail_under: %w", err)
		}
	}

	// output
	if v, found, _ := d.Get(starlark.String("output")); found {
		s, ok := starlark.AsString(v)
		if !ok {
			return fmt.Errorf("output must be a string, got %s", v.Type())
		}
		cfg.Output = s
	}

	// repos
	return parseStringList(d, "repos", &cfg.Repos)
}

// parseString sets dst to the string at key, if there is one.
func parseString(d *starlark.Dict, key string, dst *string) error {
	v, found, _ := d.Get(starlark.String(key))
	if !found {
		return nil
	}
	s, ok := starlark.AsString(v)
	if !ok {
		return fmt.Errorf("%s must be a string, got %s", key, v.Type())
	}
	*dst = s
	return nil
}

// parseBool points dst to the bool at key, if there is one.
func parseBool(d *starlark.Dict, key string, dst **bool) error {
	v, found, _ := d.Get(starlark.String(key))
	if !found {
		return nil
	}
	b, ok := v.(starlark.Bool)
	if !ok {
		return fmt.Errorf("%s must be a bool, got %s", key, v.Type())
	}
	*dst = new(bool(b))
	return nil
}

// parseStringList sets dst to the list of strings at key, if there is one.
func parseStringList(d *starlark.Dict, key string, dst *[]string) error {
	v, found, _ := d.Get(starlark.String(key))
	if !found {
		return nil
	}
	list, ok := v.(*starlark.List)
	if !ok {
		return fmt.Errorf("%s must be a list, got %s", key, v.Type())
	}
	*dst = nil
	for i := range list.Len() {
		s, ok := starlark.AsString(list.Index(i))
		if !ok {
			return fmt.Errorf("%s[%d] must be a string", key, i)
		}
		*dst = append(*dst, s)
	}
	return nil
}

// parsePolicyList preserves an explicitly empty list for validation.
func parsePolicyList(d *starlark.Dict, key string, dst *[]string) error {
	err := parseStringList(d, key, dst)
	if err == nil {
		if _, found, _ := d.Get(starlark.String(key)); found && *dst == nil {
			*dst = []string{}
		}
	}
	return err
}

// parseLintConfig parses the lint section from a Starlark dict.
func parseLintConfig(d *starlark.Dict, cfg *skyconfig.LintConfig) error {
	// enable
	if v, found, _ := d.Get(starlark.String("enable")); found {
		list, ok := v.(*starlark.List)
		if !ok {
			return fmt.Errorf("enable must be a list, got %s", v.Type())
		}
		cfg.Enable = nil
		for i := 0; i < list.Len(); i++ {
			s, ok := starlark.AsString(list.Index(i))
			if !ok {
				return fmt.Errorf("enable[%d] must be a string", i)
			}
			cfg.Enable = append(cfg.Enable, s)
		}
	}

	// disable
	if v, found, _ := d.Get(starlark.String("disable")); found {
		list, ok := v.(*starlark.List)
		if !ok {
			return fmt.Errorf("disable must be a list, got %s", v.Type())
		}
		cfg.Disable = nil
		for i := 0; i < list.Len(); i++ {
			s, ok := starlark.AsString(list.Index(i))
			if !ok {
				return fmt.Errorf("disable[%d] must be a string", i)
			}
			cfg.Disable = append(cfg.Disable, s)
		}
	}

	// warnings_as_errors
	if v, found, _ := d.Get(starlark.String("warnings_as_errors")); found {
		b, ok := v.(starlark.Bool)
		if !ok {
			return fmt.Errorf("warnings_as_errors must be a bool, got %s", v.Type())
		}
		cfg.WarningsAsErrors = bool(b)
	}

	if err := parseLintRules(d, cfg); err != nil {
		return err
	}
	if err := parseTables(d, "ban", func(table *starlark.Dict) error {
		var ban skyconfig.LintBan
		err := errors.Join(
			parseString(table, "id", &ban.ID),
			parseString(table, "call", &ban.Call),
			parseBool(table, "allow_loaded", &ban.AllowLoaded),
			parseString(table, "load", &ban.Load),
			parsePolicyList(table, "symbols", &ban.Symbols),
			parsePolicyList(table, "paths", &ban.Paths),
			parsePolicyList(table, "exclude_paths", &ban.ExcludePaths),
			parseString(table, "message", &ban.Message),
			parseString(table, "severity", &ban.Severity),
		)
		cfg.Bans = append(cfg.Bans, ban)
		return err
	}); err != nil {
		return err
	}
	if err := parseTables(d, "require", func(table *starlark.Dict) error {
		var requirement skyconfig.LintRequirement
		err := errors.Join(
			parseString(table, "id", &requirement.ID),
			parseString(table, "call", &requirement.Call),
			parseStringList(table, "args", &requirement.Args),
			parsePolicyList(table, "paths", &requirement.Paths),
			parsePolicyList(table, "exclude_paths", &requirement.ExcludePaths),
			parseString(table, "message", &requirement.Message),
			parseString(table, "severity", &requirement.Severity),
		)
		cfg.Requirements = append(cfg.Requirements, requirement)
		return err
	}); err != nil {
		return err
	}
	if err := parseTables(d, "check", func(table *starlark.Dict) error {
		var check skyconfig.LintCheck
		err := errors.Join(
			parseString(table, "id", &check.ID),
			parseString(table, "file", &check.File),
			parseString(table, "function", &check.Function),
			parseString(table, "doc", &check.Doc),
			parseString(table, "severity", &check.Severity),
		)
		cfg.Checks = append(cfg.Checks, check)
		return err
	}); err != nil {
		return err
	}
	return cfg.ValidatePolicies()
}

// parseLintRules parses lint.rules, a dict of rule name to settings.
func parseLintRules(d *starlark.Dict, cfg *skyconfig.LintConfig) error {
	value, found, _ := d.Get(starlark.String("rules"))
	if !found {
		return nil
	}
	rules, ok := value.(*starlark.Dict)
	if !ok {
		return fmt.Errorf("rules must be a dict, got %s", value.Type())
	}
	cfg.Rules = make(map[string]skyconfig.LintRule, rules.Len())
	for _, item := range rules.Items() {
		name, ok := starlark.AsString(item[0])
		if !ok {
			return fmt.Errorf("rules: %s is not a rule name", item[0].String())
		}
		table, ok := item[1].(*starlark.Dict)
		if !ok {
			return fmt.Errorf("rules.%q must be a dict, got %s", name, item[1].Type())
		}
		for _, key := range table.Keys() {
			if s, _ := starlark.AsString(key); s != "severity" {
				return fmt.Errorf("rules.%q: unknown key %s: a rule has only severity", name, key.String())
			}
		}
		var rule skyconfig.LintRule
		if err := parseString(table, "severity", &rule.Severity); err != nil {
			return fmt.Errorf("rules.%q: %w", name, err)
		}
		cfg.Rules[name] = rule
	}
	return cfg.ValidateRules()
}

// parseTables calls parse for each dict of the list at key, if there is one.
func parseTables(d *starlark.Dict, key string, parse func(*starlark.Dict) error) error {
	value, found, _ := d.Get(starlark.String(key))
	if !found {
		return nil
	}
	list, ok := value.(*starlark.List)
	if !ok {
		return fmt.Errorf("%s must be a list, got %s", key, value.Type())
	}
	for i := range list.Len() {
		table, ok := list.Index(i).(*starlark.Dict)
		if !ok {
			return fmt.Errorf("%s[%d] must be a dict, got %s", key, i, list.Index(i).Type())
		}
		if err := parse(table); err != nil {
			return fmt.Errorf("%s[%d]: %w", key, i, err)
		}
	}
	return nil
}

// unknownDictKeys returns the dotted paths of keys in d (a table at prefix)
// that are not valid configuration keys, in a stable order. Non-string keys
// are reported too, and keys with a dot, which look like the path of a nested key
// but are never read.
func unknownDictKeys(d *starlark.Dict, prefix string, known []string) []string {
	isKnown := make(map[string]bool, len(known))
	for _, k := range known {
		isKnown[k] = true
	}
	var unknown []string
	items := d.Items()
	sort.Slice(items, func(i, j int) bool { return items[i][0].String() < items[j][0].String() })
	for _, kv := range items {
		name, ok := starlark.AsString(kv[0])
		if !ok {
			unknown = append(unknown, fmt.Sprintf("%s<%s key %s>", prefix, kv[0].Type(), kv[0].String()))
			continue
		}
		path := prefix + name
		if !isKnown[path] || strings.Contains(name, ".") {
			unknown = append(unknown, path)
			continue
		}
		// Descend into tables so nested typos (test.coverage.fail_unde) are found,
		// but not into free-form ones, which can also hold themselves.
		if isKnown[path+skyconfig.AnyKey] {
			continue
		}
		switch value := kv[1].(type) {
		case *starlark.Dict:
			unknown = append(unknown, unknownDictKeys(value, path+".", known)...)
		case *starlark.List:
			// Only a list of tables has keys. The others report a wrong element.
			if !slices.ContainsFunc(known, func(k string) bool { return strings.HasPrefix(k, path+".") }) {
				continue
			}
			for i := range value.Len() {
				if sub, ok := value.Index(i).(*starlark.Dict); ok {
					unknown = append(unknown, unknownDictKeys(sub, path+".", known)...)
				}
			}
		}
	}
	return unknown
}
