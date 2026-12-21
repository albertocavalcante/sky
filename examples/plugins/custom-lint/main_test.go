package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestEmptyJSONArrays(t *testing.T) {
	var out, stderr bytes.Buffer
	if code := run([]string{"-json", t.TempDir()}, &out, &stderr); code != 0 {
		t.Fatalf("exit=%d stderr=%q", code, stderr.String())
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"findings", "errors"} {
		if got := string(payload[name]); got != "[]" {
			t.Errorf("%s = %s, want []", name, got)
		}
	}
}
