package main

import (
	"bytes"
	"strings"
	"testing"

	builtinspb "github.com/albertocavalcante/sky/internal/starlark/builtins/proto"
	buildpb "github.com/bazelbuild/buildtools/build_proto"
	"google.golang.org/protobuf/proto"
)

func TestRefreshBuildPreservesExistingAndUpdatesRules(t *testing.T) {
	base := &builtinspb.Builtins{Types: []*builtinspb.Type{{Name: "provider"}}, Values: []*builtinspb.Value{
		{Name: "legacy_rule", Callable: &builtinspb.Callable{}},
		{Name: "constant", Type: "str", Doc: "keep"},
		{Name: "native_rule", Type: "rule", Doc: "old", Callable: &builtinspb.Callable{}},
	}}
	source := &buildpb.BuildLanguage{Rule: []*buildpb.RuleDefinition{{Name: proto.String("native_rule"), Documentation: proto.String("contains workspace and bzlmod"), Attribute: []*buildpb.AttributeDefinition{{Name: proto.String("srcs"), Type: buildpb.Attribute_LABEL_LIST.Enum()}}}, {Name: proto.String("new_rule")}}}
	got, err := refreshBuild(base, source)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Types) != 1 || got.Types[0].Name != "provider" || len(got.Values) != 4 {
		t.Fatalf("lost existing data: %v", got)
	}
	values := map[string]*builtinspb.Value{}
	for _, v := range got.Values {
		values[v.Name] = v
	}
	if values["constant"].Type != "str" || values["legacy_rule"].Callable == nil || values["native_rule"].Type != "rule" {
		t.Fatalf("legacy data changed: %v", got)
	}
	if values["native_rule"].Doc != "contains workspace and bzlmod" || len(values["native_rule"].Callable.Params) != 1 || values["native_rule"].Callable.Params[0].Type != "list[Label]" || values["new_rule"].Callable == nil {
		t.Fatalf("new rule signatures missing: %v", got)
	}
	if base.Values[2].Doc != "old" {
		t.Fatal("input mutated")
	}
	again, err := refreshBuild(got, source)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := proto.MarshalOptions{Deterministic: true}.Marshal(got)
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(again)
	if !bytes.Equal(a, b) {
		t.Fatal("refresh not idempotent")
	}
}

func TestRefreshBuildRejectsInvalidInputs(t *testing.T) {
	rule := func(name string) *buildpb.RuleDefinition { return &buildpb.RuleDefinition{Name: proto.String(name)} }
	for _, tc := range []struct {
		name   string
		base   *builtinspb.Builtins
		source *buildpb.BuildLanguage
		want   string
	}{
		{"empty source", &builtinspb.Builtins{}, &buildpb.BuildLanguage{}, "no rules"},
		{"empty name", &builtinspb.Builtins{}, &buildpb.BuildLanguage{Rule: []*buildpb.RuleDefinition{rule("")}}, "name"},
		{"duplicate", &builtinspb.Builtins{}, &buildpb.BuildLanguage{Rule: []*buildpb.RuleDefinition{rule("r"), rule("r")}}, "duplicate"},
		{"base duplicate", &builtinspb.Builtins{Values: []*builtinspb.Value{{Name: "r"}, {Name: "r"}}}, &buildpb.BuildLanguage{Rule: []*buildpb.RuleDefinition{rule("r")}}, "duplicate"},
		{"non-rule collision", &builtinspb.Builtins{Values: []*builtinspb.Value{{Name: "r", Type: "str"}}}, &buildpb.BuildLanguage{Rule: []*buildpb.RuleDefinition{rule("r")}}, "non-callable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := refreshBuild(tc.base, tc.source); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err=%v want %q", err, tc.want)
			}
		})
	}
}

func TestRefreshBuildSourceOrderDoesNotChangeOutput(t *testing.T) {
	r1 := &buildpb.RuleDefinition{Name: proto.String("z")}
	r2 := &buildpb.RuleDefinition{Name: proto.String("a")}
	base := &builtinspb.Builtins{Values: []*builtinspb.Value{{Name: "legacy", Callable: &builtinspb.Callable{}}}}
	a, err := refreshBuild(base, &buildpb.BuildLanguage{Rule: []*buildpb.RuleDefinition{r1, r2}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := refreshBuild(base, &buildpb.BuildLanguage{Rule: []*buildpb.RuleDefinition{r2, r1}})
	if err != nil {
		t.Fatal(err)
	}
	ab, _ := proto.MarshalOptions{Deterministic: true}.Marshal(a)
	bb, _ := proto.MarshalOptions{Deterministic: true}.Marshal(b)
	if !bytes.Equal(ab, bb) {
		t.Fatal("rule order affects output")
	}
}

func TestDefaultBooleanUsesStarlarkSpelling(t *testing.T) {
	for _, tc := range []struct {
		value bool
		want  string
	}{{true, "True"}, {false, "False"}} {
		if got := defaultValueToString(&buildpb.AttributeValue{Bool: proto.Bool(tc.value)}); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

func TestRefreshBuildRejectsMalformedAttributes(t *testing.T) {
	attr := func(name string) *buildpb.AttributeDefinition {
		return &buildpb.AttributeDefinition{Name: proto.String(name), Type: buildpb.Attribute_STRING.Enum()}
	}
	for _, attrs := range [][]*buildpb.AttributeDefinition{{attr("")}, {attr("src"), attr("src")}, {nil}} {
		_, err := refreshBuild(&builtinspb.Builtins{}, &buildpb.BuildLanguage{Rule: []*buildpb.RuleDefinition{{Name: proto.String("r"), Attribute: attrs}}})
		if err == nil {
			t.Fatalf("accepted invalid attributes: %v", attrs)
		}
	}
}

func TestRuleSignaturesExcludeInternalAttributes(t *testing.T) {
	attr := func(name string) *buildpb.AttributeDefinition {
		return &buildpb.AttributeDefinition{Name: proto.String(name), Type: buildpb.Attribute_STRING.Enum()}
	}
	got, err := refreshBuild(&builtinspb.Builtins{}, &buildpb.BuildLanguage{Rule: []*buildpb.RuleDefinition{{Name: proto.String("r"), Attribute: []*buildpb.AttributeDefinition{attr("name"), attr("$tool"), attr(":config"), attr("_private"), attr("srcs")}}}})
	if err != nil {
		t.Fatal(err)
	}
	params := got.Values[0].Callable.Params
	if len(params) != 2 || params[0].Name != "name" || params[1].Name != "srcs" {
		t.Fatalf("public params = %v", params)
	}
}
