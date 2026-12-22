package skycheck

import (
	"bytes"
	"context"
	"os"
	"slices"
	"strings"
	"testing"
)

// annotated is the example of #455 with a misspelt type.
const annotated = "load(\":t.bzl\", \"T\")\n\ndef g(x: str, y: list[T]) -> strr:\n    \"\"\"d\"\"\"\n    return x, y\n"

func TestAnnotationsNeedADialect(t *testing.T) {
	const (
		notAllowed = " error parse-error type annotations are not allowed in "
		hint       = " (bazel and buck2 allow them: use --dialect or the [dialect] config)"
		typo       = " warning unknown-name undefined: strr (did you mean str?)"
	)
	files := map[string]string{"a.bzl": annotated, "b.star": annotated, "c.bxl": annotated, "d.scl": annotated, "BUCK": "x: int = 1\n", "BUILD.bazel": "x: int = 1\n"}
	for flag, want := range map[string][]string{
		"--dialect=buck2": {
			"BUCK:" + notAllowed + "build files of the buck2 dialect",
			"BUILD.bazel:" + notAllowed + "BUILD files of the bazel dialect",
			"a.bzl:" + typo, "b.star:" + typo, "c.bxl:" + typo,
			"d.scl:" + notAllowed + ".scl files of the bazel dialect",
		},
		"--quiet=false": {
			"BUCK:" + notAllowed + "build files of the buck2 dialect",
			"BUILD.bazel:" + notAllowed + "BUILD files of the bazel dialect",
			"b.star:" + notAllowed + "the starlark dialect" + hint,
			"c.bxl:" + typo,
			"d.scl:" + notAllowed + ".scl files of the bazel dialect",
		},
	} {
		if got := checkTree(t, files, flag); !slices.Equal(got, want) {
			t.Errorf("%s:\ngot  %q\nwant %q", flag, got, want)
		}
	}
}

// Only Buck2 reads files with these names, and it takes no types in them. So another
// dialect is no way out. A .bzl file keeps the hint, whatever its name starts with.
func TestNoTypesHintForFilesOfOneTool(t *testing.T) {
	const hint = "--dialect or the [dialect] config"
	for name, want := range map[string]bool{
		"PACKAGE": false, "BUCK_TREE": false, "TARGETS": false, "TARGETS.v2": false, "BUCK": false, "BUCK.v2": false,
		"TARGETS.bzl": true, "PACKAGE.bzl": true, "a.star": true,
	} {
		for _, flag := range []string{"", "--dialect=buck2", "--dialect=starlark"} {
			t.Chdir(t.TempDir())
			if err := os.WriteFile(name, []byte("x: int = 1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			args := slices.DeleteFunc([]string{flag, name}, func(arg string) bool { return arg == "" })
			var stdout, stderr bytes.Buffer
			RunWithIO(context.Background(), args, nil, &stdout, &stderr)
			refused := strings.Contains(stdout.String(), "type annotations are not allowed")
			if got := strings.Contains(stdout.String(), hint); got != (want && refused) || !want && !refused {
				t.Errorf("%q %s: hint %v:\n%s%s", flag, name, got, stdout.String(), stderr.String())
			}
		}
	}
}

// Only a report with such a finding lists its rule.
func TestSARIFRuleOfInvalidType(t *testing.T) {
	checkTree(t, map[string]string{"a.bxl": "X: \"str\" = 1\n", "b.bxl": "X: str = 1\n"})
	for file, want := range map[string]int{"a.bxl": 2, "b.bxl": 0} { // the finding and its rule
		var stdout, stderr bytes.Buffer
		RunWithIO(context.Background(), []string{"--format=sarif", file}, nil, &stdout, &stderr)
		if got := strings.Count(stdout.String(), `"invalid-type"`); got != want || stderr.Len() != 0 {
			t.Errorf("%s: %d times, want %d: %s%s", file, got, want, stdout.String(), stderr.String())
		}
	}
}
