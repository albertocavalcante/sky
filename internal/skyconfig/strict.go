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

// CheckKeys returns an error that names the keys (dotted paths in file order) of
// a config file that are not valid.
func CheckKeys(file string, keys []string) error {
	known := knownKeyPaths()
	if unknown := unknownKeys(keys, known); len(unknown) > 0 {
		return unknownKeysError(file, unknown, known)
	}
	return nil
}

// unknownKeys filters keys (dotted paths in file order) down to the unknown
// ones, reporting only the top-most: a key below an unknown table is not
// listed separately.
func unknownKeys(keys, known []string) []string {
	isKnown := make(map[string]bool, len(known))
	for _, k := range known {
		isKnown[k] = true
	}
	var unknown []string
	for _, key := range keys {
		if isKnown[key] || underAny(key, unknown) {
			continue
		}
		unknown = append(unknown, key)
	}
	return unknown
}

func underAny(key string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(key, p+".") {
			return true
		}
	}
	return false
}

// unknownKeysError reports the unknown dotted key paths found in file, adding
// a "did you mean" for the closest valid key of each. The message names the
// file itself, so callers must not wrap it with the file name again.
func unknownKeysError(file string, unknown, known []string) error {
	msgs := make([]string, 0, len(unknown))
	for _, key := range unknown {
		msg := fmt.Sprintf("unknown key %q", key)
		if s := suggestKey(key, known); s != "" {
			msg += fmt.Sprintf(" (did you mean %q?)", s)
		}
		msgs = append(msgs, msg)
	}
	return fmt.Errorf("config %s: %s (unknown keys are always rejected, so a config written for a newer sky fails on an older one)", file, strings.Join(msgs, "; "))
}

// suggestKey returns the full dotted path of the known key whose last
// component is closest to that of key, or "" if nothing is plausibly a typo:
// at most 2 edits and fewer than the length of the name. A key in the same
// table always beats one in another table, whatever the distances.
func suggestKey(key string, known []string) string {
	parent, leaf := splitKey(key)
	var best string
	bestDist, bestSibling := 3, false
	for _, k := range known {
		p, l := splitKey(k)
		d := editDistance(leaf, l)
		if d > 2 || d >= len(leaf) {
			continue
		}
		sibling := p == parent
		better := best == "" ||
			(sibling && !bestSibling) ||
			(sibling == bestSibling && d < bestDist)
		if better {
			best, bestDist, bestSibling = k, d, sibling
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
