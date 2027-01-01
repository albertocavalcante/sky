// Package inspect compares selected observations from explicit host queries.
package inspect

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"
)

type observation struct {
	ProviderTarget string            `json:"providerTarget"`
	ActionTarget   string            `json:"actionTarget"`
	ActionChecksum string            `json:"actionConfigurationChecksum,omitempty"`
	Providers      map[string]any    `json:"providers"`
	Writes         map[string]string `json:"plannedWrites"`
}

// Query results use object keys as identities. encoding/json normally
// accepts repeated keys and silently keeps the last one.
func decode(data []byte, dest any) error {
	if !utf8.Valid(data) || !json.Valid(data) {
		return errors.New("host returned invalid JSON")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := checkValue(d, 0); err != nil {
		return err
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	return d.Decode(dest)
}

func checkValue(d *json.Decoder, depth int) error {
	if depth > 100 {
		return errors.New("host result is nested too deeply")
	}
	tok, err := d.Token()
	if err != nil {
		return err
	}
	if tok != json.Delim('{') && tok != json.Delim('[') {
		return nil
	}
	keys := map[string]bool{}
	for d.More() {
		if tok == json.Delim('{') {
			name, err := d.Token()
			if err != nil {
				return err
			}
			key, ok := name.(string)
			if !ok || keys[key] {
				return fmt.Errorf("invalid or duplicate JSON key %q", name)
			}
			keys[key] = true
		}
		if err := checkValue(d, depth+1); err != nil {
			return err
		}
	}
	_, err = d.Token()
	return err
}
