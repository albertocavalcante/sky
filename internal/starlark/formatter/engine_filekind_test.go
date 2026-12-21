package formatter_test

import (
	"bytes"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

func TestCSTDispatchesExplicitBazelFileKinds(t *testing.T) {
	loads := []byte("load(\"@r//:defs.bzl\", \"a\")\nload(\"@r//:defs.bzl\", \"b\")\n")
	for _, tc := range []struct {
		name      string
		kind      filekind.Kind
		wantLoads int
	}{
		{"workspace", filekind.KindWORKSPACE, 1},
		{"bzl", filekind.KindBzl, 2},
		{"bzlmod", filekind.KindBzlmod, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := formatter.CST.Format(loads, tc.name, tc.kind)
			if err != nil || bytes.Count(out, []byte("load(")) != tc.wantLoads {
				t.Fatalf("got %q (%v), want %d loads", out, err, tc.wantLoads)
			}
			again, err := formatter.CST.Format(out, tc.name, tc.kind)
			if err != nil || !bytes.Equal(again, out) {
				t.Fatalf("not idempotent: %q -> %q (%v)", out, again, err)
			}
		})
	}
}
