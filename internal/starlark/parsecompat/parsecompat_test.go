package parsecompat

import (
	"errors"
	"strings"
	"testing"

	"github.com/bazel-contrib/buildtools/v10/build"
)

func TestUnsupportedSyntaxDiagnosis(t *testing.T) {
	for _, tc := range []struct{ name, path, src, want string }{
		{"bytes", "x.star", "MAGIC = b\"PK\"\n", "bytes literal"},
		{"escaped bytes", "x.star", `x = b"\x50\x4b"` + "\n", "bytes literal"},
		{"raw bytes", "x.star", `x = rb"\path"` + "\n", "bytes literal"},
		{"float", "x.star", "x = 5.e10\n", "floating-point exponent"},
		{"multiple", "x.star", "x = b\"A\"\ny = 5.e10\n", "bytes literal"},
		{"invalid bytes escape", "x.star", "x = b\"\\q\"\n", ""},
		{"unterminated bytes", "x.star", "x = b\"PK\n", ""},
		{"invalid exponent", "x.star", "x = 5.e+\n", ""},
		{"ordinary malformed", "x.star", "x = (\n# b\"PK\" and 5.e10\n", ""},
		{"malformed despite bytes", "x.star", "x = b\"PK\"\ny = (\n", ""},
		{"comment and string", "x.star", "x = \"b'PK' 5.e10\"\ny = (\n", ""},
		{"bazel unchanged", "x.bzl", "x = b\"PK\"\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, original := build.ParseDefault(tc.path, []byte(tc.src))
			if original == nil {
				t.Fatal("expected buildtools parse error")
			}
			got := Diagnose(tc.path, []byte(tc.src), original)
			var detail *UnsupportedError
			if (errors.As(got, &detail)) != (tc.want != "") {
				t.Fatalf("error=%v, want %q", got, tc.want)
			}
			if tc.want != "" && (!strings.Contains(got.Error(), tc.want) || !errors.Is(got, original)) {
				t.Fatalf("error=%v", got)
			}
			if tc.want == "" && got != original {
				t.Fatalf("unexpected decoration: %v", got)
			}
		})
	}
}
