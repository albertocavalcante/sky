package checker

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// slowNearest is the definition of hints.nearest, with a full table for each candidate.
func slowNearest(name string, candidates []string) string {
	fold := func(s string) []rune {
		return []rune(strings.ToLower(strings.ReplaceAll(s, "_", "")))
	}
	distance := func(a, b []rune) int {
		row := make([]int, len(b)+1)
		for j := range row {
			row[j] = j
		}
		for i := 1; i <= len(a); i++ {
			prev := row[0]
			row[0] = i
			for j := 1; j <= len(b); j++ {
				cost := 1
				if a[i-1] == b[j-1] {
					cost = 0
				}
				prev, row[j] = row[j], min(row[j]+1, row[j-1]+1, prev+cost)
			}
		}
		return row[len(b)]
	}
	x := fold(name)
	best, bestD := "", (len(x)+1)/2
	for _, c := range candidates {
		if c == "" || c == name {
			continue
		}
		candidate := fold(c)
		d := distance(x, candidate)
		if d >= 2 && (len(x) == 0 || len(candidate) == 0 || x[0] != candidate[0]) {
			continue
		}
		if d < bestD {
			best, bestD = c, d
		}
	}
	return best
}

func TestNearestIsTheClosestName(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	letters := []rune("aabbcd_DÉéİ\uFFFD")
	word := func() string {
		out := make([]rune, rng.IntN(9))
		for i := range out {
			out[i] = letters[rng.IntN(len(letters))]
		}
		return string(out)
	}
	found := 0
	for range 20_000 {
		name := word()
		candidates := make([]string, rng.IntN(12))
		for i := range candidates {
			candidates[i] = word()
		}
		if rng.IntN(50) == 0 {
			candidates = append(candidates, name+"\xff") // not UTF-8
		}
		want := slowNearest(name, candidates)
		split := rng.IntN(len(candidates) + 1)
		if got := new(hints).nearest(name, candidates[:split], candidates[split:]...); got != want {
			t.Fatalf("nearest(%q, %q) = %q, want %q", name, candidates, got, want)
		}
		if want != "" {
			found++
		}
	}
	if found < 500 {
		t.Errorf("only %d names had a suggestion", found)
	}
}

func TestNearestStopsAtTheLimit(t *testing.T) {
	h := hints{work: maxHintWork - 20}
	if got := h.nearest("abcd", []string{"abce"}); got != "" { // takes 25
		t.Errorf("nearest over the limit = %q", got)
	}
	h = hints{work: maxHintWork - 25}
	if got := h.nearest("abcd", []string{"abce"}); got != "abce" {
		t.Errorf("nearest at the limit = %q", got)
	}
}

func TestNearestReusesMemory(t *testing.T) {
	candidates := slices.Repeat([]string{"cc_library", "cc_binary", "go_library", "a_much_longer_name_than_the_others"}, 50)
	var h hints
	h.nearest("cc_libary", candidates)
	// The race detector adds a few.
	if n := testing.AllocsPerRun(20, func() { h.nearest("cc_libary", candidates) }); n > 20 {
		t.Errorf("%v allocations for %d candidates", n, len(candidates))
	}
}

func BenchmarkNearest(b *testing.B) {
	var candidates []string
	for i := range 200 {
		candidates = append(candidates, strings.Repeat("x", i%20)+"_library_rule")
	}
	b.ReportAllocs()
	var h hints
	for b.Loop() {
		h.work = 0
		h.nearest("cc_libary", candidates)
	}
}
