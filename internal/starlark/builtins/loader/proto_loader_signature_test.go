package loader

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	builtinspb "github.com/albertocavalcante/sky/internal/starlark/builtins/proto"
)

// Bazel marks implicit attributes with a "$" prefix and late-bound ones with
// ":". Users cannot set either, so they are not part of a callable signature.
func TestConvertCallableToSignatureOmitsImplicitAttributes(t *testing.T) {
	provider := newTestProtoProvider()
	sig := provider.convertCallableToSignature("py_binary", &builtinspb.Callable{Params: []*builtinspb.Param{
		{Name: "$cc_toolchain_type", Type: "str", DefaultValue: "@bazel_tools//tools/cpp:toolchain_type"},
		{Name: "name", Type: "str", IsMandatory: true},
		{Name: ":launcher", Type: "Label"},
		{Name: "srcs", Type: "list[Label]"},
		{Name: "$is_executable", Type: "bool"},
		{Name: "kwargs", IsStarStarArg: true},
	}})

	var got []string
	for _, p := range sig.Params {
		got = append(got, p.Name)
	}
	if diff := cmp.Diff([]string{"name", "srcs", "kwargs"}, got); diff != "" {
		t.Errorf("parameters (-want +got):\n%s", diff)
	}
}
