package skyconfig

import (
	"strings"
	"testing"
)

func TestKnownKeyPathsCoverEveryConfigField(t *testing.T) {
	got := strings.Join(KnownKeyPaths(), " ")
	for _, k := range []string{"test", "test.timeout", "test.coverage", "test.coverage.fail_under", "lint", "lint.warnings_as_errors"} {
		if !strings.Contains(" "+got+" ", " "+k+" ") {
			t.Errorf("KnownKeyPaths missing %q: %s", k, got)
		}
	}
	if strings.Contains(got, "test.timeout.") {
		t.Errorf("Duration must be a leaf, got %s", got)
	}
}

func TestSuggestKeyThreshold(t *testing.T) {
	known := KnownKeyPaths()
	for key, want := range map[string]string{
		"test.coverage.fail_unde": "test.coverage.fail_under",
		"test.verbos":             "test.verbose",
		"test.zzzzzzzz":           "",
		"x":                       "",
		"test.coverage.enable":    "test.coverage.enabled",
		"test.coverage.enabel":    "test.coverage.enabled",
		"test.parallelism_level":  "",
	} {
		if got := suggestKey(key, known); got != want {
			t.Errorf("suggestKey(%q) = %q, want %q", key, got, want)
		}
	}
}
