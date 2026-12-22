package validator

import (
	"encoding/json"
	"testing"
)

func TestSeverityJSON(t *testing.T) {
	for _, severity := range []Severity{SeverityError, SeverityWarning, SeverityInfo, SeverityHint} {
		data, err := json.Marshal(severity)
		if err != nil || string(data) != "\""+severity.String()+"\"" {
			t.Fatalf("marshal %v: %s, %v", severity, data, err)
		}
		var got Severity
		if err := json.Unmarshal(data, &got); err != nil || got != severity {
			t.Fatalf("unmarshal %s: %v, %v", data, got, err)
		}
	}
	for _, data := range []string{`"bad"`, `3`, `null`} {
		var got Severity
		if err := json.Unmarshal([]byte(data), &got); err == nil {
			t.Errorf("accepted %s", data)
		}
	}
	if _, err := json.Marshal(Severity(99)); err == nil {
		t.Error("marshaled invalid severity")
	}
}

func TestSeverity_String(t *testing.T) {
	tests := []struct {
		name     string
		severity Severity
		want     string
	}{
		{"error", SeverityError, "error"},
		{"warning", SeverityWarning, "warning"},
		{"info", SeverityInfo, "info"},
		{"hint", SeverityHint, "hint"},
		{"unknown", Severity(99), "unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.severity.String(); got != tt.want {
				t.Errorf("Severity.String() = %q, want %q", got, tt.want)
			}
		})
	}
}
