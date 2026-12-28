package skyls

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// skyls reads the projects it is pointed at and must not be able to run code
// from them. The interpreter would also add about 0.6 MB to the binary.
func TestDoesNotLinkStarlarkInterpreter(t *testing.T) {
	if os.Getenv("TEST_SRCDIR") != "" {
		t.Skip("Bazel tests have no module to list")
	}
	const module = "github.com/albertocavalcante/sky/"
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", module+"cmd/skyls").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	deps := strings.Fields(string(out))
	if !slices.Contains(deps, module+"internal/lsp") {
		t.Fatalf("unexpected dependency list: %s", out)
	}
	for _, banned := range []string{"go.starlark.net/starlark", module + "internal/skyconfig/loader", module + "internal/starlark/linter/starcheck"} {
		if slices.Contains(deps, banned) {
			t.Errorf("skyls depends on %s", banned)
		}
	}
}
