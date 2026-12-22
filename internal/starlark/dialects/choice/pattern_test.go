package choice

import (
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestPattern(t *testing.T) {
	for _, tc := range []struct {
		pattern string
		yes, no []string
	}{
		{"defs.bzl", []string{"defs.bzl"}, []string{"a/defs.bzl", "defs.bzl2", "Defs.bzl"}},
		{"*.bzl", []string{"defs.bzl"}, []string{"a/defs.bzl", "a.star"}},
		{"**/*.bzl", []string{"defs.bzl", "a/b/defs.bzl"}, []string{"a/b.star"}},
		{"third_party", []string{"third_party/a.bzl", "third_party/x/a.bzl"}, []string{"x/third_party/a.bzl", "third_party2/a.bzl"}},
		{"third_party/", []string{"third_party/a.bzl"}, []string{"a.bzl"}},
		{"third_party/**", []string{"third_party/a.bzl", "third_party/x/a.bzl"}, []string{"third_party", "a.bzl"}},
		{"third_party/*", []string{"third_party/a.bzl", "third_party/x/a.bzl"}, []string{"third_party"}},
		{"**", []string{"a.bzl", "a/b.bzl"}, nil},
		{"a/**/z.bzl", []string{"a/z.bzl", "a/b/z.bzl", "a/b/c/z.bzl"}, []string{"z.bzl", "b/a/z.bzl", "a/zz.bzl"}},
		{"**/bazel/**", []string{"bazel/a.bzl", "x/bazel/y/a.bzl"}, []string{"bazel", "x/bazel", "x/bazels/a.bzl"}},
		{"lib?/[ab].bzl", []string{"lib1/a.bzl"}, []string{"lib/a.bzl", "lib1/c.bzl", "lib//a.bzl"}},
		{"with space/ü.bzl", []string{"with space/ü.bzl"}, nil},
	} {
		p, err := parsePattern(tc.pattern)
		if err != nil {
			t.Errorf("%s: %v", tc.pattern, err)
			continue
		}
		for _, path := range tc.yes {
			if !p.match(strings.Split(path, "/")) {
				t.Errorf("%s does not match %s", tc.pattern, path)
			}
		}
		for _, path := range tc.no {
			if p.match(strings.Split(path, "/")) {
				t.Errorf("%s matches %s", tc.pattern, path)
			}
		}
		if p.match(nil) {
			t.Errorf("%s matches a file outside the directory", tc.pattern)
		}
	}
}

func TestParsePatternRejects(t *testing.T) {
	for text, want := range map[string]string{
		"":                       "without empty parts",
		"/":                      "without empty parts",
		"/abs/**":                "relative to the config file",
		"a//b":                   "without empty parts",
		"./a":                    `"." is not allowed`,
		"../a":                   `".." is not allowed`,
		"a/../b":                 `".." is not allowed`,
		`third_party\bazel\**`:   `use "/"`,
		`C:\repo\**`:             `use "/"`,
		"a**/b":                  "must stand alone",
		"**.bzl":                 "must stand alone",
		"a[":                     "syntax error",
		"a/[]b":                  "syntax error",
		"third_party/bazel/***/": "must stand alone",
	} {
		if p, err := parsePattern(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: pattern %q, error %v, want %q", text, p, err, want)
		}
	}
}

// asRegexp says the same as a pattern of a, b, *, ? and ** in another way.
func asRegexp(p pattern) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")
	for i, part := range p {
		last := i == len(p)-1
		switch {
		case part == "**" && last:
			b.WriteString("[^/]+(/[^/]+)*")
		case part == "**":
			b.WriteString("([^/]+/)*")
		default:
			b.WriteString(strings.NewReplacer("*", "[^/]*", "?", "[^/]").Replace(part))
			if !last {
				b.WriteString("/")
			}
		}
	}
	b.WriteString("(/.*)?$") // a directory covers what is below it
	return regexp.MustCompile(b.String())
}

func TestPatternAgreesWithRegexp(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	random := func(words []string, most int) []string {
		parts := make([]string, 1+r.IntN(most))
		for i := range parts {
			parts[i] = words[r.IntN(len(words))]
		}
		return parts
	}
	matched := 0
	const runs = 50_000
	for range runs {
		text := strings.Join(random([]string{"a", "b", "ab", "*", "a*", "?", "**", "**"}, 5), "/")
		p, err := parsePattern(text)
		if err != nil {
			t.Fatal(err)
		}
		path := random([]string{"a", "b", "ab", "ba"}, 6)
		want := asRegexp(p).MatchString(strings.Join(path, "/"))
		if got := p.match(path); got != want {
			t.Fatalf("%s on %v: %v, want %v", text, path, got, want)
		}
		if want {
			matched++
		}
	}
	if matched < runs/10 || matched > runs*9/10 {
		t.Errorf("%d of %d match, so the test says little", matched, runs)
	}
}

// Many "**" must not take exponential time.
func TestPatternTime(t *testing.T) {
	p, err := parsePattern(strings.Repeat("**/a/", 200) + "b")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if p.match(strings.Split(strings.Repeat("a/", 400)+"c", "/")) {
		t.Error("matches")
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %v", took)
	}
}
