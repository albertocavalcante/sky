// Package lintconfig finds and loads the project configuration of skylint. The
// command and the language server share it, so both apply the same rules.
package lintconfig

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/albertocavalcante/sky/internal/skyconfig"
	"github.com/albertocavalcante/sky/internal/skyconfig/pathpattern"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"github.com/albertocavalcante/sky/internal/starlark/source"
	"go.starlark.net/syntax"
)

// jsonName is the file that takes precedence over the unified configuration.
const jsonName = ".skylint.json"

// Source is the file that configures skylint for a directory. An empty Path
// means that no file does.
type Source struct {
	Path string
	// JSON is true for .skylint.json and false for a unified sky configuration.
	JSON bool
}

// Find returns the configuration file for dir without reading it. A
// .skylint.json in dir or any directory above it wins over the file that
// skyconfig.FindConfig selects.
func Find(dir string) (Source, error) {
	path, err := linter.FindConfigFile(dir)
	if err != nil {
		return Source{}, err
	}
	if path != "" {
		if shadowed := Shadowed(dir); shadowed != "" {
			return Source{}, fmt.Errorf("%s has lint bans, requirements or checks, which %s turns off; move its settings into %s and delete it", shadowed, path, shadowed)
		}
		return Source{Path: path, JSON: true}, nil
	}
	path, err = skyconfig.FindConfig(dir)
	return Source{Path: path}, err
}

// Load reads the configuration, or returns an empty one without a file. The
// caller chooses with load how a unified configuration is read: loader.LoadConfig
// for every format, or skyconfig.LoadStaticConfig to never execute one.
func (s Source) Load(load func(path string) (*skyconfig.Config, error)) (*linter.Config, error) {
	if s.Path == "" {
		return &linter.Config{}, nil
	}
	if s.JSON {
		return linter.LoadConfig(s.Path)
	}
	project, err := load(s.Path)
	if err != nil {
		if os.Getenv(skyconfig.EnvConfig) != "" {
			err = fmt.Errorf("loading config from %s: %w", skyconfig.EnvConfig, err)
		}
		return nil, err
	}
	rules, err := policies(project.Lint, filepath.Dir(s.Path))
	if err != nil {
		return nil, fmt.Errorf("config %s: %w", s.Path, err)
	}
	return &linter.Config{
		Checks:           checks(project.Lint),
		ChecksDir:        filepath.Dir(s.Path),
		Enable:           project.Lint.Enable,
		Disable:          project.Lint.Disable,
		WarningsAsErrors: project.Lint.WarningsAsErrors,
		Rules:            ruleOverrides(project.Lint),
		Policies:         rules,
	}, nil
}

// ruleOverrides turns the settings of single rules into what the linter applies.
func ruleOverrides(config skyconfig.LintConfig) map[string]linter.RuleConfigOverride {
	out := make(map[string]linter.RuleConfigOverride, len(config.Rules))
	for name, rule := range config.Rules {
		out[name] = linter.RuleConfigOverride{Severity: rule.Severity}
	}
	return out
}

// severities are the values that skyconfig accepts for a policy.
var severities = map[string]linter.Severity{
	"error":   linter.SeverityError,
	"warning": linter.SeverityWarning,
	"info":    linter.SeverityInfo,
	"hint":    linter.SeverityHint,
}

// policies turns the bans and requirements of a validated configuration into
// what the linter applies.
func policies(config skyconfig.LintConfig, dir string) ([]linter.Policy, error) {
	var out []linter.Policy
	add := func(policy linter.Policy, severity string, paths, exclude []string) error {
		policy.Severity, policy.HasSeverity = severities[severity]
		if paths != nil || exclude != nil {
			var err error
			if policy.Root, err = filepath.Abs(dir); err != nil {
				return err
			}
			if policy.Paths, err = pathpattern.ParseList(paths); err != nil {
				return fmt.Errorf("%s paths: %w", policy.ID, err)
			}
			if policy.ExcludePaths, err = pathpattern.ParseList(exclude); err != nil {
				return fmt.Errorf("%s exclude_paths: %w", policy.ID, err)
			}
		}
		out = append(out, policy)
		return nil
	}
	for _, ban := range config.Bans {
		if err := add(linter.Policy{
			ID: ban.ID, Message: ban.Message, Call: ban.Call, Load: ban.Load, Symbols: ban.Symbols,
			AllowLoaded: ban.AllowLoaded != nil && *ban.AllowLoaded,
		}, ban.Severity, ban.Paths, ban.ExcludePaths); err != nil {
			return nil, err
		}
	}
	for _, req := range config.Requirements {
		if err := add(linter.Policy{
			ID: req.ID, Message: req.Message, Call: req.Call, Args: req.Args,
		}, req.Severity, req.Paths, req.ExcludePaths); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// checks turns the declared checks of a validated configuration into what the
// linter registers.
func checks(config skyconfig.LintConfig) []linter.Check {
	var out []linter.Check
	for _, check := range config.Checks {
		severity, has := severities[check.Severity]
		out = append(out, linter.Check{ID: check.ID, File: check.File, Function: check.Function, Doc: strings.Join(strings.Fields(check.Doc), " "), Severity: severity, HasSeverity: has})
	}
	return out
}

// Shadowed returns the unified configuration for dir if it has bans,
// requirements or checks, which a .skylint.json that selects the rules would silently turn
// off. A Starlark configuration is not run to find out. A file that cannot be read
// counts if it mentions them; other errors are left to whoever reads it for its
// own purpose.
func Shadowed(dir string) string {
	path, err := skyconfig.FindConfig(dir)
	if err != nil || path == "" {
		return ""
	}
	project, err := skyconfig.LoadStaticConfig(path)
	switch {
	case errors.Is(err, skyconfig.ErrStarlarkConfig):
		return ""
	case err != nil:
		if !MentionsPolicies(path) {
			return ""
		}
	case len(project.Lint.Bans) == 0 && len(project.Lint.Requirements) == 0 && len(project.Lint.Checks) == 0:
		return ""
	}
	return path
}

func isASCIISpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f'
}

func isWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func skipASCIISpace(s string, i int) int {
	for i < len(s) && isASCIISpace(s[i]) {
		i++
	}
	return i
}

// mentionsPolicyText finds a ban, requirement or check in a file that is not
// Starlark, such as TOML with a syntax error. A list tells checks from the
// [check] table of skycheck.
func mentionsPolicyText(data []byte) bool {
	s := string(data)

	// 1. Dotted lint section/key: lint . (ban|require|check)\b
	for pos := 0; pos < len(s); {
		idx := strings.Index(s[pos:], "lint")
		if idx < 0 {
			break
		}
		i := skipASCIISpace(s, pos+idx+len("lint"))
		if i < len(s) && s[i] == '.' {
			j := skipASCIISpace(s, i+1)
			for _, kw := range []string{"ban", "require", "check"} {
				if strings.HasPrefix(s[j:], kw) {
					end := j + len(kw)
					if end == len(s) || !isWordByte(s[end]) {
						return true
					}
				}
			}
		}
		pos += idx + len("lint")
	}

	// 2. Quoted keys: ["'](ban|require)["'] or ["']check["'] \s* [:=] \s* \[
	for i := 0; i < len(s); i++ {
		if s[i] != '"' && s[i] != '\'' {
			continue
		}
		rest := s[i+1:]
		for _, kw := range []string{"ban", "require"} {
			if strings.HasPrefix(rest, kw) && len(rest) > len(kw) && (rest[len(kw)] == '"' || rest[len(kw)] == '\'') {
				return true
			}
		}
		if strings.HasPrefix(rest, "check") && len(rest) > len("check") && (rest[len("check")] == '"' || rest[len("check")] == '\'') {
			j := skipASCIISpace(s, i+1+len("check")+1)
			if j < len(s) && (s[j] == ':' || s[j] == '=') {
				j = skipASCIISpace(s, j+1)
				if j < len(s) && s[j] == '[' {
					return true
				}
			}
		}
	}

	// 3. Unquoted line-leading keys: ^\s*(ban|require)\s*= or ^\s*check\s*=\s*\[
	for line := range strings.SplitSeq(s, "\n") {
		i := skipASCIISpace(line, 0)
		for _, kw := range []string{"ban", "require"} {
			if strings.HasPrefix(line[i:], kw) {
				j := skipASCIISpace(line, i+len(kw))
				if j < len(line) && line[j] == '=' {
					return true
				}
			}
		}
		if strings.HasPrefix(line[i:], "check") {
			j := skipASCIISpace(line, i+len("check"))
			if j < len(line) && line[j] == '=' {
				j = skipASCIISpace(line, j+1)
				if j < len(line) && line[j] == '[' {
					return true
				}
			}
		}
	}

	return false
}

// MentionsPolicies reports whether a configuration seems to have bans,
// requirements or checks, for a file that cannot be read without running it or at
// all. A Starlark file with a syntax error counts, because nobody can tell.
func MentionsPolicies(path string) bool {
	data, err := filekind.ReadConfigFile(path)
	if err != nil {
		return false
	}
	if ext := filepath.Ext(path); ext != ".sky" && ext != ".star" {
		return mentionsPolicyText(data)
	}
	file, err := syntax.LegacyFileOptions().Parse(path, source.WithoutBOM(data), 0)
	if err != nil {
		return true
	}
	found := false
	syntax.Walk(file, func(n syntax.Node) bool {
		found = found || mentionsPolicy(n)
		return !found
	})
	return found
}

// mentionsPolicy reports whether n names a ban, requirement or check as a setting.
func mentionsPolicy(n syntax.Node) bool {
	switch n := n.(type) {
	case *syntax.Literal:
		return n.Value == "ban" || n.Value == "require"
	case *syntax.DictEntry:
		return isCheck(n.Key) && !isDict(n.Value)
	case *syntax.AssignStmt:
		index, ok := n.LHS.(*syntax.IndexExpr)
		return ok && isCheck(index.Y) && !isDict(n.RHS)
	case *syntax.CallExpr:
		for _, arg := range n.Args {
			arg, ok := arg.(*syntax.BinaryExpr)
			if !ok || arg.Op != syntax.EQ {
				continue
			}
			switch arg.X.(*syntax.Ident).Name {
			case "ban", "require":
				return true
			case "check":
				if !isDict(arg.Y) {
					return true
				}
			}
		}
	}
	return false
}

func isCheck(e syntax.Expr) bool {
	literal, ok := e.(*syntax.Literal)
	return ok && literal.Value == "check"
}

// isDict tells the "check" table of skycheck from the checks of skylint, a list.
// It is false for a value that only running the file can tell, such as a name.
func isDict(e syntax.Expr) bool {
	if paren, ok := e.(*syntax.ParenExpr); ok {
		return isDict(paren.X)
	}
	if call, ok := e.(*syntax.CallExpr); ok {
		name, ok := call.Fn.(*syntax.Ident)
		return ok && name.Name == "dict"
	}
	_, ok := e.(*syntax.DictExpr)
	return ok
}

// IsConfigName reports whether a file of this name can configure skylint.
func IsConfigName(name string) bool {
	switch name {
	case jsonName, skyconfig.ConfigSky, skyconfig.ConfigStarLegacy, skyconfig.ConfigTOML:
		return true
	}
	env := os.Getenv(skyconfig.EnvConfig)
	return env != "" && name == filepath.Base(env)
}
