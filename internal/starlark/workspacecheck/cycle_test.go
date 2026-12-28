package workspacecheck

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// graphCheck returns a check that sees graph as its libraries, without files.
func graphCheck(graph map[string][]string) *check {
	c := New(Options{}).newCheck()
	for file, loads := range graph {
		c.bzl[file] = &bzlFileInfo{valid: true, intraLoads: loads}
	}
	return c
}

// Below the limit, sharing what earlier loads learned must not change any result.
func TestFindCycleSharedSearchMatchesSeparateSearches(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	cycles, clean := 0, 0
	for range 2000 {
		graph := make(map[string][]string)
		n := 2 + rng.IntN(12)
		name := func(i int) string { return fmt.Sprintf("f%d.bzl", i) }
		for i := range n {
			graph[name(i)] = nil
			for range rng.IntN(4) {
				graph[name(i)] = append(graph[name(i)], name(rng.IntN(n)))
			}
		}
		c := graphCheck(graph)
		acyclic := make(map[string]bool)
		for _, target := range graph[name(0)] {
			want := c.findCycle(nil, name(0), target, make(map[string]bool))
			got := c.findCycle(nil, name(0), target, acyclic)
			if !slices.Equal(got, want) {
				t.Fatalf("graph %v, load of %s: got %v, want %v", graph, target, got, want)
			}
			if want == nil {
				clean++
			} else {
				cycles++
			}
		}
	}
	if cycles < 100 || clean < 100 {
		t.Fatalf("%d cycles and %d clean loads: the graphs do not test both", cycles, clean)
	}
}

// A search that gave up at the limit has not proved anything about the files it saw.
func TestFindCycleLimitRulesOutNothing(t *testing.T) {
	const start = "start.bzl"
	graph := map[string][]string{start: {"wide.bzl", "near.bzl"}, "near.bzl": {start}}
	for i := range maxCycleSearchNodes + 10 {
		leaf := fmt.Sprintf("leaf%d.bzl", i)
		graph["wide.bzl"] = append(graph["wide.bzl"], leaf)
		graph[leaf] = nil
	}
	graph["wide.bzl"] = append(graph["wide.bzl"], "near.bzl")
	c := graphCheck(graph)
	acyclic := make(map[string]bool)
	if got := c.findCycle(nil, start, "wide.bzl", acyclic); got != nil {
		t.Fatalf("the search did not stop at the limit: %v", got)
	}
	if want := []string{start, "near.bzl", start}; !slices.Equal(c.findCycle(nil, start, "near.bzl", acyclic), want) {
		t.Errorf("a search that hit the limit hid the cycle %v", want)
	}
}

// The files that one load ruled out leave the next one room to search further.
func TestFindCycleSkipsFilesRuledOutBefore(t *testing.T) {
	const start = "start.bzl"
	graph := map[string][]string{"near.bzl": {"wide.bzl", "far.bzl"}, "far.bzl": nil, "last.bzl": {start}}
	leaves := func(from string, n int) {
		for i := range n {
			leaf := fmt.Sprintf("%s-leaf%d.bzl", from, i)
			graph[from] = append(graph[from], leaf)
			graph[leaf] = nil
		}
	}
	leaves("wide.bzl", maxCycleSearchNodes-10)
	leaves("far.bzl", 100)
	graph["far.bzl"] = append(graph["far.bzl"], "last.bzl")
	c := graphCheck(graph)

	if got := c.findCycle(nil, start, "near.bzl", make(map[string]bool)); got != nil {
		t.Fatalf("the graph is too small to reach the limit: %v", got)
	}
	acyclic := make(map[string]bool)
	if got := c.findCycle(nil, start, "wide.bzl", acyclic); got != nil {
		t.Fatalf("wide.bzl is in no cycle, got %v", got)
	}
	want := []string{start, "near.bzl", "far.bzl", "last.bzl", start}
	if got := c.findCycle(nil, start, "near.bzl", acyclic); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// BenchmarkLoadGraph checks every file of a repository in which each .bzl file
// loads the next ten.
func BenchmarkLoadGraph(b *testing.B) {
	for _, n := range []int{250, 1000, 2000} {
		b.Run(fmt.Sprintf("files=%d", n), func(b *testing.B) {
			root := b.TempDir()
			write := func(name, text string) {
				if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
					b.Fatal(err)
				}
			}
			write("MODULE.bazel", "module(name = \"demo\")\n")
			write("BUILD.bazel", "")
			files, sources := make([]string, n), make([][]byte, n)
			for i := range n {
				var text strings.Builder
				for j := i + 1; j <= min(i+10, n-1); j++ {
					fmt.Fprintf(&text, "load(\":f%d.bzl\", x%d = \"x\")\n", j, j)
				}
				text.WriteString("def x():\n    pass\n")
				name := fmt.Sprintf("f%d.bzl", i)
				write(name, text.String())
				files[i], sources[i] = filepath.Join(root, name), []byte(text.String())
			}
			c := New(Options{AssumeUnchanged: true})
			for b.Loop() {
				for i := range files {
					if diags := c.CheckFile(files[i], sources[i]); len(diags) != 0 {
						b.Fatal(diags)
					}
				}
			}
		})
	}
}
