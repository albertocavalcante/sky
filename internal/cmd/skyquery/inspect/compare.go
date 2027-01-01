package inspect

import (
	"context"
	"errors"
	"fmt"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

type options struct {
	host, workspace, binary, isolation, label, provider string
	left, right                                         []string
}

type sample struct {
	Arguments []string `json:"configurationArguments"`
	observation
}

type report struct {
	Host       string   `json:"host"`
	Executable string   `json:"executable"`
	Version    string   `json:"version"`
	Workspace  string   `json:"workspace"`
	Label      string   `json:"requestedLabel"`
	Isolation  string   `json:"isolationDir,omitempty"`
	Scope      string   `json:"scope"`
	Left       sample   `json:"left"`
	Right      sample   `json:"right"`
	Providers  []string `json:"changedProviders"`
	Writes     []string `json:"changedPlannedWrites"`
}

var (
	labelPattern     = regexp.MustCompile(`^//([a-zA-Z0-9_./-]*):[a-zA-Z0-9_.-]+$`)
	providerPattern  = regexp.MustCompile(`^//[a-zA-Z0-9_./-]*:[a-zA-Z0-9_.-]+\.bzl%[a-zA-Z_][a-zA-Z_0-9]*$`)
	settingPattern   = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]*=[a-zA-Z0-9_.+/-]+$`)
	isolationPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
)

func (o options) validate() error {
	m := labelPattern.FindStringSubmatch(o.label)
	if m == nil || strings.HasPrefix(m[1], "/") || (m[1] != "" && (path.Clean(m[1]) != m[1] || m[1] == "." || m[1] == ".." || strings.HasPrefix(m[1], "../"))) {
		return errors.New("specify one target label such as //pkg:hello")
	}
	switch o.host {
	case "bazel":
		if strings.HasSuffix(o.label, ":all") || strings.HasSuffix(o.label, ":all-targets") {
			return errors.New("choose one Bazel target, not a package wildcard")
		}
		if !providerPattern.MatchString(o.provider) || o.isolation != "" {
			return errors.New("use --provider=//pkg:rules.bzl%Info without --isolation-dir for Bazel")
		}
	case "buck2":
		if !isolationPattern.MatchString(o.isolation) || o.provider != "" {
			return errors.New("Buck2 requires --isolation-dir=NAME (lowercase letters, digits, hyphens and underscores) and no --provider")
		}
	default:
		return errors.New("choose --host=bazel or --host=buck2")
	}
	if len(o.left) == 0 || len(o.right) == 0 {
		return errors.New("supply both --left and --right settings")
	}
	for _, settings := range [][]string{o.left, o.right} {
		for _, s := range settings {
			name, _, _ := strings.Cut(s, "=")
			if !settingPattern.MatchString(s) || (o.host == "buck2" && !strings.Contains(name, ".")) {
				return errors.New("expected a simple name=value setting (section.name=value for Buck2)")
			}
		}
	}
	return nil
}

type invoke func(context.Context, ...string) ([]byte, error)

func compare(ctx context.Context, o options, run invoke) (report, error) {
	var r report
	if err := o.validate(); err != nil {
		return r, err
	}
	version, err := run(ctx, "--version")
	if err != nil {
		return r, fmt.Errorf("host version: %w", err)
	}
	r = report{
		Host: o.host, Executable: o.binary, Workspace: o.workspace, Label: o.label,
		Isolation: o.isolation, Version: strings.TrimSpace(string(version)),
		Scope: "Sequential queries compare returned providers and planned writes. Source state may change. Execution is unknown.",
	}
	if o.host == "bazel" {
		r.Scope += " The checksum identifies only the action configuration. The provider configuration is unverified. Command-specific rc options can differ."
	}
	if r.Version == "" {
		return report{}, errors.New("host did not report its version")
	}
	r.Left, err = o.read(ctx, o.left, run)
	if err != nil {
		return report{}, fmt.Errorf("left configuration: %w", err)
	}
	r.Right, err = o.read(ctx, o.right, run)
	if err != nil {
		return report{}, fmt.Errorf("right configuration: %w", err)
	}
	r.Providers = changed(r.Left.Providers, r.Right.Providers)
	r.Writes = changed(r.Left.Writes, r.Right.Writes)
	return r, ctx.Err()
}

func (o options) read(ctx context.Context, settings []string, run invoke) (sample, error) {
	var s sample
	var c, a []string
	if o.host == "buck2" {
		for _, v := range settings {
			s.Arguments = append(s.Arguments, "-c", v)
		}
		iso := "--isolation-dir=" + o.isolation
		c = []string{iso, "cquery", o.label, "--output-format=json", "--show-providers"}
		a = []string{iso, "aquery", o.label, "--output-format=json", "--output-all-attributes"}
	} else {
		for _, v := range settings {
			s.Arguments = append(s.Arguments, "--define="+v)
		}
		c = []string{"cquery", o.label, "--output=starlark", "--starlark:expr=" + bazelProviderExpr(o.provider)}
		a = []string{"aquery", o.label, "--output=jsonproto", "--include_file_write_contents"}
	}
	p, err := run(ctx, append(c, s.Arguments...)...)
	if err != nil {
		return s, fmt.Errorf("cquery: %w", err)
	}
	w, err := run(ctx, append(a, s.Arguments...)...)
	if err != nil {
		return s, fmt.Errorf("aquery: %w", err)
	}
	if o.host == "buck2" {
		s.observation, err = parseBuck2(o.label, p, w)
	} else {
		s.observation, err = parseBazel(o.label, o.provider, p, w)
	}
	return s, err
}

func changed[T any](a, b map[string]T) []string {
	result := []string{}
	for k, v := range a {
		if other, ok := b[k]; !ok || !reflect.DeepEqual(v, other) {
			result = append(result, k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			result = append(result, k)
		}
	}
	slices.Sort(result)
	return result
}
