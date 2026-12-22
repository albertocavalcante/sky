package skyfmt

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// skyfmt decides the kind of a file by names and paths. It needs neither the names
// that a dialect defines nor the interpreter, which would only make it bigger.
func TestLinksNoBuiltins(t *testing.T) {
	if os.Getenv("TEST_SRCDIR") != "" {
		t.Skip("Bazel tests have no module to list")
	}
	const module = "github.com/albertocavalcante/sky/"
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", module+"cmd/skyfmt").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	deps := strings.Fields(string(out))
	if !slices.Contains(deps, module+"internal/starlark/dialects/choice") {
		t.Fatalf("unexpected dependency list: %s", out)
	}
	for _, banned := range []string{"go.starlark.net/starlark", module + "internal/starlark/builtins"} {
		if slices.Contains(deps, banned) {
			t.Errorf("skyfmt depends on %s", banned)
		}
	}
}
