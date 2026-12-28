package parsecompat

import (
	"strings"
	"testing"

	"github.com/bazel-contrib/buildtools/v10/build"
)

// buildtools reads 0x1e+5 as one number.
func TestParseHexSums(t *testing.T) {
	for src, want := range map[string]string{
		"x = 0x1e+5.5\n":                 "x = 0x1e + 5.5\n",
		"x = 0X1E-y\n":                   "x = 0X1E - y\n",
		"x = 0xe+y.z\n":                  "x = 0xe + y.z\n",
		"x = (0x1e+5)*2\n":               "x = (0x1e + 5) * 2\n",
		"x = 0x1e+0xe-1\n":               "x = 0x1e + 0xe - 1\n",
		"cast(0x1e-cast)\n":              "cast(0x1e - cast)\n",
		"x: [0x1e+1, None] = 0x1f+1\n":   "x: [0x1e + 1, None] = 0x1f + 1\n",
		"x = 0x1e+\\\r\n  1\n":           "x = 0x1e + \\\n    1\n",
		"x = \"0x1e+5\"  # 0x1e+5\n":     "x = \"0x1e+5\"  # 0x1e+5\n",
		"x = 1.5e+5\n":                   "x = 1.5e+5\n",
		"x = \"é\" + str(0x1e+1)  # é\n": "x = \"é\" + str(0x1e + 1)  # é\n",
	} {
		f, err := Parse(build.TypeBzl, "x.bzl", []byte(src))
		if err != nil {
			t.Errorf("%q: %v", src, err)
		} else if got := string(build.FormatWithoutRewriting(f)); got != want {
			t.Errorf("%q: got %q, want %q", src, got, want)
		}
	}
}

func TestParseHexSumErrors(t *testing.T) {
	for src, want := range map[string]string{
		"x = 1 0x1e+5\n":        "x.bzl:1:11: syntax error near 0x1e",
		"x = 0x1e+5  # a\rb\n":  "x.bzl:1:5: add a space after the hex number in 0x1e+5",
		"x = 0x1e+5 5\ny = 1\n": "x.bzl:1:13: syntax error near 5",
	} {
		_, err := Parse(build.TypeBzl, "x.bzl", []byte(src))
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%q: got %v, want %s", src, err, want)
		}
	}
}
