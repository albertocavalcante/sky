package skylint

import (
	"errors"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

func TestRetainDiscoveryFailuresAfterRelint(t *testing.T) {
	initial := errors.New("first scan: blocked directory")
	result := &linter.Result{}
	retainDiscoveryFailures(result, initial, nil)
	if len(result.Errors) != 1 || !errors.Is(result.Errors[0].Err, initial) || exitCodeFor(result, false) != exitError {
		t.Fatalf("lost initial scan error after successful relint: %+v", result.Errors)
	}
	result = &linter.Result{}
	retainDiscoveryFailures(result, initial, errors.New(initial.Error()))
	if len(result.Errors) != 1 {
		t.Fatalf("duplicated same traversal error: %+v", result.Errors)
	}
}
