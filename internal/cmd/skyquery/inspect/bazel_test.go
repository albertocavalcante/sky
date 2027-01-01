package inspect

import (
	"encoding/json"
	"strings"
	"testing"
)

const providerName = "//:greeting.bzl%GreetingInfo"

const bazelProviders = `{"label":"@@//:hello","provider":{"names":["Al","Bo"],"text":"Hi, Al and Bo!"}}`

// This minimal graph has the same joins and fileContents representation as a
// Bazel 9.4.0 aquery --output=jsonproto response for the greeting fixture.
const bazelActions = `{
  "actions":[{"actionKey":"abc","configurationId":1,"fileContents":"Hi, Al and Bo!","mnemonic":"FileWrite","outputIds":[1],"primaryOutputId":1,"targetId":1}],
  "artifacts":[{"id":1,"pathFragmentId":1}],
  "configuration":[{"id":1,"checksum":"80b6e69db0e1081e0b97c2d2902ff4bfc4962464a84e60ea7221d85a1ab6d18f","mnemonic":"darwin_arm64-fastbuild","platformName":"darwin_arm64"}],
  "pathFragments":[{"id":4,"label":"bazel-out"},{"id":3,"label":"darwin_arm64-fastbuild","parentId":4},{"id":2,"label":"bin","parentId":3},{"id":1,"label":"hello.txt","parentId":2}],
  "targets":[{"id":1,"label":"//:hello","ruleClassId":1}]
}`

func TestParseBazelGreeting(t *testing.T) {
	got, err := parseBazel("//:hello", providerName, []byte(bazelProviders), []byte(bazelActions))
	if err != nil {
		t.Fatal(err)
	}
	if got.Target != "//:hello (80b6e69db0e1081e0b97c2d2902ff4bfc4962464a84e60ea7221d85a1ab6d18f)" {
		t.Fatalf("target: %q", got.Target)
	}
	provider, ok := got.Providers[providerName].(map[string]any)
	if !ok || provider["text"] != "Hi, Al and Bo!" {
		t.Fatalf("provider: %#v", got.Providers)
	}
	if got.Writes["bazel-out/darwin_arm64-fastbuild/bin/hello.txt"] != "Hi, Al and Bo!" {
		t.Fatalf("writes: %#v", got.Writes)
	}
}

func TestParseBazelRejectsAmbiguity(t *testing.T) {
	for _, tc := range []struct{ name, providers, actions string }{
		{"other provider target", strings.Replace(bazelProviders, "@@//:hello", "@@//:other", 1), bazelActions},
		{"missing provider", `{"label":"//:hello","provider":null}`, bazelActions},
		{"duplicate provider key", `{"label":"//:hello","provider":{"text":"one","text":"two"}}`, bazelActions},
		{"missing file contents", bazelProviders, strings.Replace(bazelActions, `"fileContents":"Hi, Al and Bo!",`, "", 1)},
		{"non FileWrite", bazelProviders, strings.Replace(bazelActions, `"FileWrite"`, `"Spawn"`, 1)},
		{"missing output", bazelProviders, strings.Replace(bazelActions, `"outputIds":[1]`, `"outputIds":[]`, 1)},
		{"unknown output", bazelProviders, strings.Replace(bazelActions, `"pathFragmentId":1`, `"pathFragmentId":99`, 1)},
		{"cycle", bazelProviders, strings.Replace(bazelActions, `"id":4,"label":"bazel-out"`, `"id":4,"label":"bazel-out","parentId":1`, 1)},
		{"unsafe fragment", bazelProviders, strings.Replace(bazelActions, `"hello.txt"`, `".."`, 1)},
		{"different target", bazelProviders, strings.Replace(bazelActions, `"label":"//:hello"`, `"label":"//:other"`, 1)},
		{"wrong action target", bazelProviders, strings.Replace(bazelActions, `"targetId":1`, `"targetId":2`, 1)},
		{"wrong action configuration", bazelProviders, strings.Replace(bazelActions, `"configurationId":1`, `"configurationId":2`, 1)},
		{"missing configuration checksum", bazelProviders, strings.Replace(bazelActions, `"checksum":"80b6e69db0e1081e0b97c2d2902ff4bfc4962464a84e60ea7221d85a1ab6d18f",`, "", 1)},
		{"duplicate id", bazelProviders, strings.Replace(bazelActions, `{"id":4,"label":"bazel-out"}`, `{"id":4,"label":"bazel-out"},{"id":4,"label":"other"}`, 1)},
		{"duplicate output action", bazelProviders, strings.Replace(bazelActions, `"actions":[`, `"actions":[{"configurationId":1,"fileContents":"other","mnemonic":"FileWrite","outputIds":[1],"primaryOutputId":1,"targetId":1},`, 1)},
		{"tree artifact", bazelProviders, strings.Replace(bazelActions, `"pathFragmentId":1`, `"pathFragmentId":1,"isTreeArtifact":true`, 1)},
		{"invalid graph json", bazelProviders, `{`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseBazel("//:hello", providerName, []byte(tc.providers), []byte(tc.actions)); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestBazelProviderExprQuotesInput(t *testing.T) {
	name := `//:file.bzl%Odd"Name`
	expr := bazelProviderExpr(name)
	encoded, _ := json.Marshal(name)
	if !strings.Contains(expr, string(encoded)) {
		t.Fatalf("provider not safely quoted: %s", expr)
	}
}
