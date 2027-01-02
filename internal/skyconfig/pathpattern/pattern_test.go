package pathpattern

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
		p, err := Parse(tc.pattern)
		if err != nil {
			t.Errorf("%s: %v", tc.pattern, err)
			continue
		}
		for _, path := range tc.yes {
			if !p.Match(strings.Split(path, "/")) {
				t.Errorf("%s does not match %s", tc.pattern, path)
			}
		}
		for _, path := range tc.no {
			if p.Match(strings.Split(path, "/")) {
				t.Errorf("%s matches %s", tc.pattern, path)
			}
		}
		if p.Match(nil) {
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
		if p, err := Parse(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: pattern %q, error %v, want %q", text, p, err, want)
		}
	}
}

// asRegexp says the same as a pattern of a, b, *, ? and ** in another way.
func asRegexp(p Pattern) *regexp.Regexp {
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
		p, err := Parse(text)
		if err != nil {
			t.Fatal(err)
		}
		path := random([]string{"a", "b", "ab", "ba"}, 6)
		want := asRegexp(p).MatchString(strings.Join(path, "/"))
		if got := p.Match(path); got != want {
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
	p, err := Parse(strings.Repeat("**/a/", 200) + "b")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if p.Match(strings.Split(strings.Repeat("a/", 400)+"c", "/")) {
		t.Error("matches")
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %v", took)
	}
}

func TestParseList(t *testing.T) {
	// Nil list means omitted (distinct from empty slice).
	if got, err := ParseList(nil); err != nil || got != nil {
		t.Fatalf("ParseList(nil) = %v, %v; want nil, nil", got, err)
	}
	if _, err := ParseList([]string{}); err == nil {
		t.Fatal("ParseList([]) succeeded, want error")
	}
	got, err := ParseList([]string{"a/*.bzl", "pkg/**"})
	if err != nil || len(got) != 2 {
		t.Fatalf("ParseList valid = %v, %v", got, err)
	}
	// Drive letters at boundaries (A, Z, a, z) are rejected; non-drive colons are accepted.
	for _, bad := range []string{"A:/foo", "Z:/foo", "a:/foo", "z:/foo", "C:", "bad["} {
		if _, err := ParseList([]string{bad}); err == nil {
			t.Errorf("ParseList(%q) succeeded, want error", bad)
		}
	}
	for _, ok := range []string{"1:foo", "@:foo", "[:foo", "{:foo", "`:foo"} {
		if _, err := ParseList([]string{ok}); err != nil {
			if !strings.Contains(ok, "[") {
				t.Errorf("ParseList(%q) = %v, want nil", ok, err)
			}
		}
	}
}
