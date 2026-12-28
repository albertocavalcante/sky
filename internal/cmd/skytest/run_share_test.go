package skytest

import (
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/tester"
)

// The test files of a run share compiled libraries. The next run starts empty, or
// watch mode would keep every version of a library.
func TestShareRunSharesProgramsForOneRun(t *testing.T) {
	first := shareRun(tester.Options{})
	if first.Programs == nil {
		t.Fatal("no shared programs")
	}
	if shareRun(first).Programs == first.Programs {
		t.Error("two runs share programs")
	}
}
