package inspect

import (
	"fmt"
	"strings"
)

// parseBuck2 reads the provider and action JSON for exactly one configured
// target. Write contents are planned action inputs, not materialized outputs.
func parseBuck2(label string, providers, actions []byte) (observation, error) {
	var result observation
	targetLabel, err := buck2Label(label)
	if err != nil {
		return result, err
	}
	var providerRows map[string]any
	if err := decode(providers, &providerRows); err != nil {
		return result, fmt.Errorf("Buck2 providers: %w", err)
	}
	if len(providerRows) != 1 {
		return result, fmt.Errorf("Buck2 providers: expected exactly one configured target, got %d", len(providerRows))
	}
	for key, value := range providerRows {
		actual, ok := buck2ConfiguredLabel(key)
		if !ok || actual != targetLabel {
			return result, fmt.Errorf("Buck2 providers: target %q does not match %q", key, label)
		}
		row, ok := value.(map[string]any)
		if !ok {
			return result, fmt.Errorf("Buck2 providers: target %q has invalid data", key)
		}
		values, ok := row["buck.providers"].(map[string]any)
		if !ok || len(values) == 0 {
			return result, fmt.Errorf("Buck2 providers: missing providers for %q", key)
		}
		result.ProviderTarget = key
		result.ActionTarget = key
		result.Providers = values
	}
	var actionRows map[string]any
	if err := decode(actions, &actionRows); err != nil {
		return observation{}, fmt.Errorf("Buck2 actions: %w", err)
	}
	result.Writes = make(map[string]string)
	for key, value := range actionRows {
		row, ok := value.(map[string]any)
		if !ok {
			return observation{}, fmt.Errorf("Buck2 actions: invalid action %q", key)
		}
		kind, ok := row["kind"].(string)
		if !ok {
			return observation{}, fmt.Errorf("Buck2 actions: missing kind for %q", key)
		}
		if kind == "analysis" {
			if key != result.ProviderTarget {
				return observation{}, fmt.Errorf("Buck2 actions: unexpected analysis target %q", key)
			}
			continue
		}
		if kind != "write" {
			return observation{}, fmt.Errorf("Buck2 actions: unsupported kind %q", kind)
		}
		owner, ok := buck2ActionOwner(key)
		if !ok || owner != result.ProviderTarget {
			return observation{}, fmt.Errorf("Buck2 actions: unexpected action owner %q", key)
		}
		id, ok := row["identifier"].(string)
		if !ok || strings.TrimSpace(id) == "" {
			return observation{}, fmt.Errorf("Buck2 actions: missing write identifier for %q", key)
		}
		contents, ok := row["contents"].(string)
		if !ok {
			return observation{}, fmt.Errorf("Buck2 actions: missing write contents for %q", key)
		}
		if _, exists := result.Writes[id]; exists {
			return observation{}, fmt.Errorf("Buck2 actions: ambiguous write identifier %q", id)
		}
		result.Writes[id] = contents
	}
	if len(result.Writes) == 0 {
		return observation{}, fmt.Errorf("Buck2 actions: no supported write actions for %q", result.ProviderTarget)
	}
	return result, nil
}

// buck2Label accepts an explicit cell or the root-cell shorthand only.
func buck2Label(label string) (string, error) {
	if strings.HasPrefix(label, "//") {
		label = "root" + label
	}
	cell, rest, ok := strings.Cut(label, "//")
	if !ok || cell == "" || strings.ContainsAny(cell, " /:\t\r\n`()") || strings.ContainsAny(rest, " \t\r\n`()") {
		return "", fmt.Errorf("invalid Buck2 target label %q", label)
	}
	pkg, name, ok := strings.Cut(rest, ":")
	if !ok || name == "" || strings.Contains(name, ":") || strings.HasPrefix(pkg, "/") {
		return "", fmt.Errorf("invalid Buck2 target label %q", label)
	}
	return label, nil
}

func buck2ConfiguredLabel(target string) (string, bool) {
	if !strings.HasSuffix(target, ")") {
		return "", false
	}
	i := strings.LastIndex(target, " (")
	if i <= 0 || i+2 >= len(target)-1 {
		return "", false
	}
	return target[:i], true
}

func buck2ActionOwner(key string) (string, bool) {
	const prefix = "(target: `"
	const separator = "`, id: `"
	const suffix = "`)"
	if !strings.HasPrefix(key, prefix) || !strings.HasSuffix(key, suffix) {
		return "", false
	}
	owner, id, ok := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(key, prefix), suffix), separator)
	if !ok || owner == "" || id == "" || strings.Contains(id, "`") {
		return "", false
	}
	return owner, true
}
