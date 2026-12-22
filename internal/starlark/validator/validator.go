// Package validator defines how severe a finding about a Starlark file is.
package validator

import (
	"encoding/json"
	"fmt"
)

// Severity represents the severity of a diagnostic message.
type Severity int

const (
	// SeverityError indicates a blocking issue that prevents further processing.
	SeverityError Severity = iota
	// SeverityWarning indicates a non-blocking issue that should be addressed.
	SeverityWarning
	// SeverityInfo indicates informational messages.
	SeverityInfo
	// SeverityHint indicates suggestions for improvement.
	SeverityHint
)

// String returns the string representation of the Severity.
func (s Severity) String() string {
	switch s {
	case SeverityError:
		return "error"
	case SeverityWarning:
		return "warning"
	case SeverityInfo:
		return "info"
	case SeverityHint:
		return "hint"
	default:
		return "unknown"
	}
}

// MarshalJSON writes a stable human-readable severity.
func (s Severity) MarshalJSON() ([]byte, error) {
	if s < SeverityError || s > SeverityHint {
		return nil, fmt.Errorf("invalid severity %d", s)
	}
	return json.Marshal(s.String())
}

// UnmarshalJSON accepts the documented severity names.
func (s *Severity) UnmarshalJSON(data []byte) error {
	var name string
	if err := json.Unmarshal(data, &name); err != nil {
		return err
	}
	switch name {
	case "error":
		*s = SeverityError
	case "warning":
		*s = SeverityWarning
	case "info":
		*s = SeverityInfo
	case "hint":
		*s = SeverityHint
	default:
		return fmt.Errorf("invalid severity %q", name)
	}
	return nil
}
