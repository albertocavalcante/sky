package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

//go:generate go run gen_unions.go

// unionScore reports how well x matches a struct variant with the given
// required JSON keys. It returns -1 if x is not a JSON object or lacks any
// required key, otherwise the number of required keys (higher is more
// specific).
func unionScore(x []byte, required ...string) int {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(x, &m); err != nil || m == nil {
		return -1
	}
	for _, k := range required {
		if _, ok := unionLookup(m, k); !ok {
			return -1
		}
	}
	return len(required)
}

// unionLookup mirrors encoding/json's case-insensitive fallback for special
// discriminators. Exact keys take priority.
func unionLookup(m map[string]json.RawMessage, key string) (json.RawMessage, bool) {
	if v, ok := m[key]; ok {
		return v, true
	}
	for k, v := range m {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	return nil, false
}

// unionCaseMismatch rejects alternate casing for fields in ranked variants.
// It avoids ambiguous combinations of differently cased keys and never
// silently drops a field that encoding/json would otherwise recognize.
func unionCaseMismatch(m map[string]json.RawMessage, sets ...keySet) string {
	for key := range m {
		for _, set := range sets {
			for _, names := range [][]string{set.required, set.optional} {
				for _, name := range names {
					if key != name && strings.EqualFold(key, name) {
						return key
					}
				}
			}
		}
	}
	return ""
}

// boundedUnionError retains useful error context without echoing arbitrarily
// long numeric literals from encoding/json.
func boundedUnionError(err error) error {
	if err == nil {
		return nil
	}
	const limit = 200
	msg := err.Error()
	if len(msg) <= limit {
		return err
	}
	msg = msg[:limit-3]
	for len(msg) > 0 && !utf8.ValidString(msg) {
		msg = msg[:len(msg)-1]
	}
	return errors.New(msg + "...")
}

// keySet describes the required and optional JSON keys of one struct variant.
//
// nonNull lists required keys whose type is not nullable: a JSON null there
// (which encoding/json would silently decode to the zero value) means the
// variant does not match.
type keySet struct {
	required, optional, nonNull []string
}

// unionObject parses x once as a JSON object for unionRank and unionNull. It
// returns nil if x is not an object.
func unionObject(x []byte) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(x, &m); err != nil {
		return nil
	}
	return m
}

// hasRequired reports whether m carries every required key of s.
func (s keySet) hasRequired(m map[string]json.RawMessage) bool {
	for _, k := range s.required {
		if _, ok := m[k]; !ok {
			return false
		}
	}
	return true
}

// nullKey returns the first non-nullable key of s that is JSON null in m, or
// "" if there is none.
func (s keySet) nullKey(m map[string]json.RawMessage) string {
	for _, k := range s.nonNull {
		if string(bytes.TrimSpace(m[k])) == "null" {
			return k
		}
	}
	return ""
}

func (s keySet) rank(m map[string]json.RawMessage) int {
	r := len(s.required) * 1024
	for _, k := range s.optional {
		if value, ok := m[k]; ok && string(bytes.TrimSpace(value)) != "null" {
			r++
		}
	}
	return r
}

// unionRank scores m against the best matching key set. It returns -1 if no
// set matches (m is nil, lacks a required key, or carries null for a
// non-nullable required key). Otherwise the rank is dominated by the number of
// required keys, with the number of optional keys present breaking ties
// between equally specific variants.
func unionRank(m map[string]json.RawMessage, sets ...keySet) int {
	best := -1
	for _, s := range sets {
		if m == nil || !s.hasRequired(m) || s.nullKey(m) != "" {
			continue
		}
		best = max(best, s.rank(m))
	}
	return best
}

// unionNull ranks the sets that unionRank excluded because a non-nullable
// required key is JSON null. It returns the rank such a set would have had
// and the offending key, or -1 and "" if no set is excluded that way. A union
// is malformed, rather than falling back to a less specific variant (which
// would silently drop the null field), only when this rank beats every valid
// variant.
func unionNull(m map[string]json.RawMessage, sets ...keySet) (int, string) {
	best, key := -1, ""
	for _, s := range sets {
		if m == nil || !s.hasRequired(m) {
			continue
		}
		if k := s.nullKey(m); k != "" && s.rank(m) > best {
			best, key = s.rank(m), k
		}
	}
	return best, key
}

// decodeLSPAny decodes the JSON once and converts its containers into the
// public union types. Decoding each nested RawMessage afresh makes a deeply
// nested array quadratic in its depth.
func decodeLSPAny(data []byte) (LSPAny, error) {
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		// The standard library may echo an arbitrarily long numeric literal.
		return LSPAny{}, errors.New("invalid JSON value for LSPAny")
	}
	return wrapLSPAny(value), nil
}

func wrapLSPAny(value any) LSPAny {
	switch v := value.(type) {
	case []any:
		array := make(LSPArray, len(v))
		for i, child := range v {
			array[i] = wrapLSPAny(child)
		}
		return LSPAny{Value: array}
	case map[string]any:
		object := make(LSPObject, len(v))
		for key, child := range v {
			object[key] = wrapLSPAny(child)
		}
		return LSPAny{Value: object}
	default:
		// JSON's default scalar types already match the existing union's
		// first successful variants: nil, bool, float64 and string.
		return LSPAny{Value: value}
	}
}
