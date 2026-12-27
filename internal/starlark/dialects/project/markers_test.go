package project

import (
	"slices"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/repository"
)

func TestMarkerNames(t *testing.T) {
	var ofBazel []string
	for _, m := range markers {
		if !IsMarkerName(m.name) || (m.dialect != "bazel" && m.dialect != "buck2") {
			t.Errorf("%+v", m)
		}
		if m.dialect == "bazel" {
			ofBazel = append(ofBazel, m.name)
		}
	}
	if want := repository.Markers("bazel"); !slices.Equal(ofBazel, want) {
		t.Errorf("markers of Bazel = %v, repository has %v", ofBazel, want)
	}
	if IsMarkerName("BUILD.bazel") {
		t.Error("BUILD.bazel is no marker")
	}
}
