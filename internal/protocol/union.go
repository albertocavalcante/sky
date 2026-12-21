package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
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
		if _, ok := m[k]; !ok {
			return -1
		}
	}
	return len(required)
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
		if _, ok := m[k]; ok {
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
