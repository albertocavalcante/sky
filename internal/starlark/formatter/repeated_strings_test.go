package formatter_test

import (
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// The layout gets "\n", and a string keeps its line breaks. New lines in a list must not
// follow the string.
func TestLineBreaksInListNextToString(t *testing.T) {
	const src = "doc = \"\"\"a\r\nb\"\"\"\r\n\r\n# keep sorted\r\nx = [\r\n    \"b\",\r\n    # why\r\n    \"b\",  # n\r\n    \"a\",\r\n]\r\n"
	const want = "doc = \"\"\"a\r\nb\"\"\"\n\n# keep sorted\nx = [\n    \"b\",  # n\n    # why\n    \"a\",\n]\n"
	for _, engine := range []formatter.Engine{formatter.Buildtools, formatter.CST} {
		got, err := checkIdempotent(t, engine, []byte(src), filekind.KindBzl)
		if err != nil || string(got) != want {
			t.Errorf("%s: got\n%q (%v)\nwant\n%q", engine.Name(), got, err, want)
		}
	}
}

// Both engines remove repeated strings from the lists that they sort by the name of the
// argument, in the files where they sort them.
func TestRepeatedStrings(t *testing.T) {
	const src = `cc_library(
    name = "a",
    srcs = [
        "b.cc",
        "a.cc",
        "b.cc",  # why b
    ],
    copts = [
        "-I",
        "b",
        "-I",
        "a",
    ],
    deps = [
        ":a",
        ":b",
        ":a",
    ],
)
`
	const removed = `cc_library(
    name = "a",
    srcs = [
        "a.cc",
        "b.cc",  # why b
    ],
    copts = [
        "-I",
        "b",
        "-I",
        "a",
    ],
    deps = [
        ":a",
        ":b",
    ],
)
`
	for _, kind := range allKinds {
		want := src
		if kind == filekind.KindBUILD || kind == filekind.KindMODULE || kind == filekind.KindWORKSPACE {
			want = removed
		}
		for _, engine := range []formatter.Engine{formatter.Buildtools, formatter.CST} {
			got, err := checkIdempotent(t, engine, []byte(src), kind)
			if err != nil || string(got) != want {
				t.Errorf("%s, %s: got\n%s(%v)\nwant\n%s", kind, engine.Name(), got, err, want)
			}
		}
	}
}
