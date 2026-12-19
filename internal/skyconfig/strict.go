package skyconfig

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
)

// Unknown configuration keys are rejected rather than ignored: a misspelled
// key such as test.coverage.fail_unde would otherwise silently disable the
// setting it was meant to configure. Both sky.toml and config.sky are checked
// against the same key set, derived from the Config struct's toml tags, so
// the two formats cannot drift apart. No table is free-form.

// knownKeyPaths returns every valid dotted key path of Config (tables and
// leaves), such as "test", "test.coverage" and "test.coverage.fail_under".
func knownKeyPaths() []string {
	var out []string
	var walk func(t reflect.Type, prefix string)
	walk = func(t reflect.Type, prefix string) {
		for i := 0; i < t.NumField(); i++ {
			name, _, _ := strings.Cut(t.Field(i).Tag.Get("toml"), ",")
			if name == "" || name == "-" {
				continue
			}
			full := prefix + name
			out = append(out, full)
			if ft := t.Field(i).Type; ft.Kind() == reflect.Struct && ft != reflect.TypeOf(Duration{}) {
				walk(ft, full+".")
			}
		}
	}
	walk(reflect.TypeOf(Config{}), "")
	sort.Strings(out)
	return out
}

// unknownKeysError reports the unknown dotted key paths found in file, adding
// a "did you mean" for the closest valid sibling of each.
func unknownKeysError(file string, unknown, known []string) error {
	msgs := make([]string, 0, len(unknown))
	for _, key := range unknown {
		msg := fmt.Sprintf("unknown key %q", key)
		if s := suggestKey(key, known); s != "" {
			msg += fmt.Sprintf(" (did you mean %q?)", s)
		}
		msgs = append(msgs, msg)
	}
	return fmt.Errorf("config %s: %s", file, strings.Join(msgs, "; "))
}

// suggestKey returns the known key closest to key among those sharing its
// parent table, or "" if nothing is near enough to be a plausible typo.
func suggestKey(key string, known []string) string {
	parent, leaf := splitKey(key)
	best, bestDist := "", len(leaf)/2+1 // at most ~half the name may differ
	for _, k := range known {
		p, l := splitKey(k)
		if p != parent {
			continue
		}
		if d := editDistance(leaf, l); d < bestDist {
			best, bestDist = k, d
		}
	}
	return best
}

func splitKey(key string) (parent, leaf string) {
	if i := strings.LastIndexByte(key, '.'); i >= 0 {
		return key[:i], key[i+1:]
	}
	return "", key
}

// editDistance is the Levenshtein distance between a and b.
func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
