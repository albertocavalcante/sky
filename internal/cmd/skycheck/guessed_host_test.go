package skycheck

import (
	"strings"
	"testing"
)

// A project with the markers of Bazel and of Buck2 does not say which host a
// .bzl file is for. Buck2 has its own rule and attr, so calls of them are not
// checked there.
func TestNoHostSignaturesForAGuessedHost(t *testing.T) {
	const src = "def _impl(ctx):\n    fail(msg = 'x')\n\nr = rule(impl = _impl, attrs = {'a': attr.string(zz = 1)}, is_toolchain_rule = True)\n"
	bazel := map[string]string{"MODULE.bazel": "", "a.bzl": src}
	if code, out := runIn(t, bazel, "a.bzl"); code != exitError || !strings.Contains(out, `unexpected keyword argument "zz"`) {
		t.Fatalf("Bazel project: exit %d:\n%s", code, out)
	}
	both := map[string]string{"MODULE.bazel": "", ".buckconfig": "", "a.bzl": src}
	if code, out := runIn(t, both, "a.bzl"); code != exitOK {
		t.Errorf("both markers: exit %d:\n%s", code, out)
	}
	if code, out := runIn(t, both, "--dialect=bazel", "a.bzl"); code != exitError {
		t.Errorf("--dialect=bazel: exit %d:\n%s", code, out)
	}
}
