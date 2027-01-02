package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func generate(data []byte) ([]byte, error) {
	table, err := parse(data)
	if err != nil {
		return nil, err
	}
	return render(table)
}

func TestObservations(t *testing.T) {
	data, err := os.ReadFile("observations.json")
	if err != nil {
		t.Fatal(err)
	}
	got, err := generate(data)
	if err != nil {
		t.Fatal(err)
	}
	again, err := generate(data)
	if err != nil || !bytes.Equal(got, again) {
		t.Fatalf("generation is not deterministic: %v", err)
	}
	var rows []observation
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 54 {
		t.Fatalf("got %d observations, want 54", len(rows))
	}
	counts := map[string]map[string]int{}
	for _, r := range rows {
		if counts[r.Probe] == nil {
			counts[r.Probe] = map[string]int{}
		}
		counts[r.Probe][r.Decision]++
	}
	for _, tc := range []struct {
		probe                        string
		accepted, rejected, untested int
	}{{"flag", 9, 8, 1}, {"none", 12, 5, 1}, {"eval", 5, 5, 8}} {
		c := counts[tc.probe]
		if c["accepted"] != tc.accepted || c["rejected"] != tc.rejected || c["untested"] != tc.untested {
			t.Errorf("%s: unexpected counts %v", tc.probe, c)
		}
	}
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	reversed, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	reordered, err := generate(reversed)
	if err != nil || !bytes.Equal(got, reordered) {
		t.Fatalf("order changed output: %v", err)
	}
}

func TestRejectInvalidObservations(t *testing.T) {
	data, err := os.ReadFile("observations.json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []observation
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatal(err)
	}
	edit := func(rows []observation, release, probe string, change func(*observation)) []observation {
		for i := range rows {
			if rows[i].Release == release && rows[i].Probe == probe {
				change(&rows[i])
				return rows
			}
		}
		t.Fatalf("missing fixture %s %s", release, probe)
		return nil
	}
	for _, tc := range []struct {
		name   string
		change func([]observation) []observation
		want   string
	}{
		{"duplicate", func(r []observation) []observation { return append(r, r[0]) }, "duplicate"},
		{"contradiction", func(r []observation) []observation {
			return edit(r, "6.6.0", "flag", func(x *observation) { x.Decision = "accepted" })
		}, "contradictory"},
		{"bad profile", func(r []observation) []observation {
			return edit(r, "6.6.0", "flag", func(x *observation) { x.Profile = "other" })
		}, "invalid profile"},
		{"bad reference", func(r []observation) []observation {
			return edit(r, "6.6.0", "flag", func(x *observation) { x.Reference = "https://github.com/albertocavalcante/sky/" })
		}, "invalid public reference"},
		{"bad digest", func(r []observation) []observation {
			return edit(r, "6.6.0", "flag", func(x *observation) { x.LogSHA256 = "invalid" })
		}, "invalid log digest"},
		{"conflicting revision", func(r []observation) []observation {
			return edit(r, "6.6.0", "flag", func(x *observation) { x.SourceRevision = strings.Repeat("a", 40) })
		}, "conflicting source revision"},
		{"missing cell", func(r []observation) []observation {
			for i, x := range r {
				if x.Release == "6.6.0" && x.Probe == "flag" {
					return append(r[:i], r[i+1:]...)
				}
			}
			t.Fatal("missing fixture")
			return nil
		}, "incomplete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			copyRows := append([]observation(nil), rows...)
			input, err := json.Marshal(tc.change(copyRows))
			if err != nil {
				t.Fatal(err)
			}
			_, err = parse(input)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestCheckDetectsMissingAndStaleTable(t *testing.T) {
	output := filepath.Join(t.TempDir(), "table.go")
	if err := run("observations.json", output, true); err == nil {
		t.Fatal("missing table passed")
	}
	if err := run("observations.json", output, false); err != nil {
		t.Fatal(err)
	}
	if err := run("observations.json", output, true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("package dialects\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run("observations.json", output, true); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("stale table: got %v", err)
	}
}
