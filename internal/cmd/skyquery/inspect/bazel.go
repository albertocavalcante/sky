package inspect

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
)

// bazelProviderExpr requests one provider and its target in a single cquery row.
func bazelProviderExpr(provider string) string {
	// Starlark in Bazel does not read the \u0026 that encoding/json writes for "&".
	quoted := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(provider)
	return `json.encode({"label": str(target.label), "provider": providers(target).get("` + quoted + `")})`
}

type bazelGraph struct {
	Targets []struct {
		ID    int64  `json:"id"`
		Label string `json:"label"`
	} `json:"targets"`
	Configurations []struct {
		ID       int64  `json:"id"`
		Checksum string `json:"checksum"`
	} `json:"configuration"`
	Actions []struct {
		TargetID      int64   `json:"targetId"`
		Configuration int64   `json:"configurationId"`
		Mnemonic      string  `json:"mnemonic"`
		OutputIDs     []int64 `json:"outputIds"`
		PrimaryOutput int64   `json:"primaryOutputId"`
		FileContents  *string `json:"fileContents"`
	} `json:"actions"`
	Artifacts []struct {
		ID         int64 `json:"id"`
		FragmentID int64 `json:"pathFragmentId"`
		Tree       bool  `json:"isTreeArtifact"`
	} `json:"artifacts"`
	Fragments []struct {
		ID       int64  `json:"id"`
		ParentID int64  `json:"parentId"`
		Label    string `json:"label"`
	} `json:"pathFragments"`
}

// parseBazel rejects graphs that cannot be attributed to one target and one
// configuration. Numeric IDs are resolved within this response only.
func parseBazel(label, provider string, providers, actions []byte) (observation, error) {
	if label == "" || provider == "" {
		return observation{}, fmt.Errorf("specify a Bazel target and provider")
	}
	label = bazelMainLabel(label)

	var row struct {
		Label    string          `json:"label"`
		Provider json.RawMessage `json:"provider"`
	}
	if err := decode(providers, &row); err != nil {
		return observation{}, fmt.Errorf("decode Bazel provider: %w", err)
	}
	if bazelMainLabel(row.Label) != label || len(row.Provider) == 0 || string(row.Provider) == "null" {
		return observation{}, fmt.Errorf("the Bazel provider result does not identify target %q and provider %q", label, provider)
	}

	var value any
	if err := decode(row.Provider, &value); err != nil {
		return observation{}, fmt.Errorf("decode Bazel provider value: %w", err)
	}

	var graph bazelGraph
	if err := decode(actions, &graph); err != nil {
		return observation{}, fmt.Errorf("decode Bazel actions: %w", err)
	}
	if len(graph.Targets) != 1 || graph.Targets[0].ID <= 0 || bazelMainLabel(graph.Targets[0].Label) != label {
		return observation{}, fmt.Errorf("the Bazel action graph must contain only target %q", label)
	}
	badConfig := len(graph.Configurations) != 1 ||
		graph.Configurations[0].ID <= 0 ||
		graph.Configurations[0].Checksum == "" ||
		strings.ContainsAny(graph.Configurations[0].Checksum, " \t\r\n()")
	if badConfig {
		return observation{}, fmt.Errorf("the Bazel action graph must contain one identified configuration")
	}
	if len(graph.Actions) == 0 {
		return observation{}, fmt.Errorf("the Bazel action graph has no FileWrite actions")
	}

	fragments := make(map[int64]struct {
		parent int64
		label  string
	}, len(graph.Fragments))
	for _, f := range graph.Fragments {
		badFragment := f.ID <= 0 ||
			f.ParentID < 0 ||
			f.Label == "" ||
			f.Label == "." ||
			f.Label == ".." ||
			strings.ContainsAny(f.Label, "/\\") ||
			strings.IndexFunc(f.Label, unicode.IsControl) >= 0
		if badFragment {
			return observation{}, fmt.Errorf("invalid Bazel path fragment")
		}
		if _, exists := fragments[f.ID]; exists {
			return observation{}, fmt.Errorf("duplicate Bazel path fragment ID %d", f.ID)
		}
		fragments[f.ID] = struct {
			parent int64
			label  string
		}{f.ParentID, f.Label}
	}

	artifacts := make(map[int64]int64, len(graph.Artifacts))
	for _, a := range graph.Artifacts {
		if a.ID <= 0 || a.FragmentID <= 0 || a.Tree {
			return observation{}, fmt.Errorf("invalid Bazel artifact")
		}
		if _, exists := artifacts[a.ID]; exists {
			return observation{}, fmt.Errorf("duplicate Bazel artifact ID %d", a.ID)
		}
		artifacts[a.ID] = a.FragmentID
	}

	// A small graph can share a long prefix among many different outputs.
	// Charge each visit and expanded byte before allocating the joined path.
	visits, budget := 1<<18, outputLimit
	writes := make(map[string]string)
	for _, a := range graph.Actions {
		unsupportedAction := a.TargetID != graph.Targets[0].ID ||
			a.Configuration != graph.Configurations[0].ID ||
			a.Mnemonic != "FileWrite" ||
			a.FileContents == nil ||
			len(a.OutputIDs) != 1 ||
			a.OutputIDs[0] != a.PrimaryOutput
		if unsupportedAction {
			return observation{}, fmt.Errorf("the Bazel graph has an unsupported or ambiguous action")
		}
		id, ok := artifacts[a.OutputIDs[0]]
		if !ok {
			return observation{}, fmt.Errorf("the Bazel action references missing output artifact")
		}
		parts := make([]string, 0)
		visited := make(map[int64]bool)
		for id != 0 {
			if visited[id] {
				return observation{}, fmt.Errorf("cyclic Bazel output path")
			}
			visited[id] = true
			f, ok := fragments[id]
			if !ok {
				return observation{}, fmt.Errorf("the Bazel artifact references missing path fragment")
			}
			visits--
			budget -= len(f.label) + 1
			if visits < 0 || budget < 0 {
				return observation{}, fmt.Errorf("expanded Bazel paths exceed the comparison limit")
			}
			parts = append(parts, f.label)
			id = f.parent
		}
		for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
			parts[i], parts[j] = parts[j], parts[i]
		}
		path := strings.Join(parts, "/")
		if _, exists := writes[path]; exists {
			return observation{}, fmt.Errorf("multiple Bazel actions write %q", path)
		}
		writes[path] = *a.FileContents
	}
	return observation{
		ProviderTarget: row.Label,
		ActionTarget:   graph.Targets[0].Label,
		ActionChecksum: graph.Configurations[0].Checksum,
		Providers:      map[string]any{provider: value},
		Writes:         writes,
	}, nil
}

// Bazel spells the main repository canonically as @@// in cquery but emits
// // in aquery. External repository aliases need a mapping we do not have.
func bazelMainLabel(label string) string {
	if strings.HasPrefix(label, "@@//") {
		return strings.TrimPrefix(label, "@@")
	}
	return label
}
