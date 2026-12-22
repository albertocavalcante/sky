package tester

import (
	"maps"
	"slices"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// skycheck and skyls check test files against predeclared.SkytestNames. Update
// that list, and the skycheck documentation, when the runner binds a new name
// or finds tests by another pattern (#394).
func TestCheckersKnowRunnerNames(t *testing.T) {
	got := slices.Sorted(maps.Keys(New(DefaultOptions()).buildPredeclared()))
	if want := slices.Sorted(slices.Values(predeclared.SkytestNames)); !slices.Equal(got, want) {
		t.Errorf("skytest binds %v, predeclared.SkytestNames lists %v", got, want)
	}
	if !slices.Equal(DefaultTestPatterns, filekind.SkytestPatterns) {
		t.Errorf("skytest runs %v, filekind.SkytestPatterns lists %v", DefaultTestPatterns, filekind.SkytestPatterns)
	}
}
