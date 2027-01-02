package inspect

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/targetlabel"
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

const (
	lower  = "abcdefghijklmnopqrstuvwxyz"
	upper  = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	digits = "0123456789"
)

// has reports whether text is not empty and has only these characters.
func has(text, chars string) bool { return text != "" && strings.Trim(text, chars) == "" }

func (o options) target() (targetlabel.Label, error) {
	switch o.host {
	case "bazel":
		return targetlabel.Bazel(o.label)
	case "buck2":
		label, err := targetlabel.Buck2(o.label)
		if err == nil && label.Cell() != "" {
			err = errors.New("leave out the cell; write //pkg:hello for a target of the root cell")
		}
		return label, err
	}
	return targetlabel.Label{}, errors.New("choose --host=bazel or --host=buck2")
}

func (o options) validate() error {
	if _, err := o.target(); err != nil {
		return err
	}
	switch o.host {
	case "bazel":
		if o.provider == "" || o.isolation != "" {
			return errors.New("use --provider=//pkg:rules.bzl%Info without --isolation-dir for Bazel")
		}
		if err := targetlabel.BazelProvider(o.provider); err != nil {
			return fmt.Errorf("--provider: %w", err)
		}
	case "buck2":
		if !has(o.isolation, lower+digits+"_-") || strings.ContainsAny(o.isolation[:1], "_-") || o.provider != "" {
			return errors.New("Buck2 requires --isolation-dir=NAME (lowercase letters, digits, hyphens and underscores) and no --provider")
		}
	}
	if len(o.left) == 0 || len(o.right) == 0 {
		return errors.New("supply both --left and --right settings")
	}
	for _, settings := range [][]string{o.left, o.right} {
		for _, s := range settings {
			name, value, _ := strings.Cut(s, "=")
			valid := has(name, lower+upper+digits+"_.-") &&
				!strings.ContainsAny(name[:1], digits+".-") &&
				has(value, lower+upper+digits+"_.+/-")
			if !valid || (o.host == "buck2" && !strings.Contains(name, ".")) {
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
		Host:       o.host,
		Executable: o.binary,
		Workspace:  o.workspace,
		Label:      o.label,
		Isolation:  o.isolation,
		Version:    strings.TrimSpace(string(version)),
		Scope:      "Sequential queries compare returned providers and planned writes. Source state may change. Execution is unknown.",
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
	label, err := o.target()
	if err != nil {
		return s, err
	}
	query := label.Query()
	if o.host == "buck2" {
		for _, v := range settings {
			s.Arguments = append(s.Arguments, "-c", v)
		}
		iso := "--isolation-dir=" + o.isolation
		c = []string{iso, "cquery", query, "--output-format=json", "--show-providers"}
		a = []string{iso, "aquery", query, "--output-format=json", "--output-all-attributes"}
	} else {
		for _, v := range settings {
			s.Arguments = append(s.Arguments, "--define="+v)
		}
		c = []string{"cquery", query, "--output=starlark", "--starlark:expr=" + bazelProviderExpr(o.provider)}
		a = []string{"aquery", query, "--output=jsonproto", "--include_file_write_contents"}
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
