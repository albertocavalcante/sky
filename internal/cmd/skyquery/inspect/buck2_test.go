package inspect

import (
	"encoding/json"
	"testing"
)

func TestParseBuck2Observation(t *testing.T) {
	providers := []byte(`{"root//:hello (<unspecified>)":{"buck.providers":{"DefaultInfo":{"default_outputs":["<artifact>"]},"DemoInfo":{"style":"formal","count":9007199254740993}}}}`)
	actions := []byte("{\"(target: `root//:hello (<unspecified>)`, id: `0`)\":{\"kind\":\"write\",\"category\":\"write\",\"identifier\":\"greeting.txt\",\"contents\":\"Good day!\\n\"},\"root//:hello (<unspecified>)\":{\"kind\":\"analysis\"}}")
	got, err := parseBuck2("//:hello", providers, actions)
	if err != nil {
		t.Fatal(err)
	}
	if got.ProviderTarget != "root//:hello (<unspecified>)" {
		t.Fatalf("target = %q", got.ProviderTarget)
	}
	if got.Writes["greeting.txt"] != "Good day!\n" {
		t.Fatalf("writes = %#v", got.Writes)
	}
	demo, ok := got.Providers["DemoInfo"].(map[string]any)
	if !ok {
		t.Fatalf("providers = %#v", got.Providers)
	}
	if demo["count"] != json.Number("9007199254740993") {
		t.Fatalf("lost numeric precision: %#v", demo["count"])
	}
}

func TestParseBuck2RejectsUnsafeInput(t *testing.T) {
	goodProviders := `{"root//:hello (<unspecified>)":{"buck.providers":{"DemoInfo":{"style":"formal"}}}}`
	goodActions := "{\"(target: `root//:hello (<unspecified>)`, id: `0`)\":{\"kind\":\"write\",\"identifier\":\"greeting.txt\",\"contents\":\"hello\"}}"
	cases := []struct{ name, label, providers, actions string }{
		{"wrong label", "//:other", goodProviders, goodActions},
		{"other cell", "other//:hello", goodProviders, goodActions},
		{"duplicate provider key", "//:hello", `{"root//:hello (<unspecified>)":{"buck.providers":{}},"root//:hello (<unspecified>)":{"buck.providers":{}}}`, goodActions},
		{"extra target", "//:hello", `{"root//:hello (<unspecified>)":{"buck.providers":{}},"root//:hello (other)":{"buck.providers":{}}}`, goodActions},
		{"missing providers", "//:hello", `{"root//:hello (<unspecified>)":{}}`, goodActions},
		{"missing action", "//:hello", goodProviders, `{}`},
		{"wrong action target", "//:hello", goodProviders, "{\"(target: `root//:other (<unspecified>)`, id: `0`)\":{\"kind\":\"write\",\"identifier\":\"greeting.txt\",\"contents\":\"hello\"}}"},
		{"missing text", "//:hello", goodProviders, "{\"(target: `root//:hello (<unspecified>)`, id: `0`)\":{\"kind\":\"write\",\"identifier\":\"greeting.txt\"}}"},
		{"unknown action", "//:hello", goodProviders, "{\"(target: `root//:hello (<unspecified>)`, id: `0`)\":{\"kind\":\"run\",\"identifier\":\"x\"}}"},
		{"duplicate identifier", "//:hello", goodProviders, "{\"(target: `root//:hello (<unspecified>)`, id: `0`)\":{\"kind\":\"write\",\"identifier\":\"x\",\"contents\":\"a\"},\"(target: `root//:hello (<unspecified>)`, id: `1`)\":{\"kind\":\"write\",\"identifier\":\"x\",\"contents\":\"b\"}}"},
		{"trailing JSON", "//:hello", goodProviders, goodActions + ` {}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseBuck2(tc.label, []byte(tc.providers), []byte(tc.actions)); err == nil {
				t.Fatal("accepted invalid observation")
			}
		})
	}
}

func TestParseBuck2EmptyWriteAndExplicitCell(t *testing.T) {
	providers := []byte(`{"tools//pkg:hello (cfg#123)":{"buck.providers":{"DemoInfo":{"style":"x"}}}}`)
	actions := []byte("{\"(target: `tools//pkg:hello (cfg#123)`, id: `7`)\":{\"kind\":\"write\",\"identifier\":\"empty.txt\",\"contents\":\"\"}}")
	got, err := parseBuck2("tools//pkg:hello", providers, actions)
	if err != nil {
		t.Fatal(err)
	}
	if contents, ok := got.Writes["empty.txt"]; !ok || contents != "" {
		t.Fatalf("writes = %#v", got.Writes)
	}
}
