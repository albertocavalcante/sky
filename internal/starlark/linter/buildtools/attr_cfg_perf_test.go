package buildtools_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"github.com/albertocavalcante/sky/internal/starlark/linter/buildtools"
)

func generateAttrCfgSource(n int) []byte {
	var sb strings.Builder
	sb.Grow(n * 48)
	sb.WriteString(`"""Generated rules for attr-cfg scaling test."""` + "\n\n")
	for i := range n {
		fmt.Fprintf(&sb, "X_%d = attr.label(cfg = \"host\")\n", i)
	}
	return []byte(sb.String())
}

func attrCfgDriver(t testing.TB) *linter.Driver {
	t.Helper()
	reg := linter.NewRegistry()
	for _, r := range buildtools.AllRules() {
		if r.Name == "attr-cfg" {
			if err := reg.Register(r); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	return linter.NewDriver(reg)
}

func TestAttrCfgLargeFile(t *testing.T) {
	const n = 8000
	findings, err := attrCfgDriver(t).RunContent("defs.bzl", generateAttrCfgSource(n))
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != n {
		t.Fatalf("got %d findings, want %d", len(findings), n)
	}
	for i, finding := range findings {
		if finding.Replacement == nil {
			t.Fatalf("missing replacement for finding %d", i)
		}
	}
}

// Measure scaling without making the test suite depend on machine load.
func BenchmarkAttrCfg(b *testing.B) {
	for _, n := range []int{1000, 2000, 4000, 8000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			driver := attrCfgDriver(b)
			src := generateAttrCfgSource(n)
			for b.Loop() {
				findings, err := driver.RunContent("defs.bzl", src)
				if err != nil || len(findings) != n {
					b.Fatalf("got %d findings, want %d, error %v", len(findings), n, err)
				}
			}
		})
	}
}
