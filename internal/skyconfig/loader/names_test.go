package loader

import (
	"maps"
	"slices"
	"testing"

	"github.com/albertocavalcante/sky/internal/skyconfig"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// skycheck and skyls check config files against predeclared.SkyConfigNames.
// Update that list, and the skycheck documentation, when the loader binds a new
// name or reads another file.
func TestCheckersKnowConfigNames(t *testing.T) {
	got := slices.Sorted(maps.Keys(configPredeclared()))
	if want := slices.Sorted(slices.Values(predeclared.SkyConfigNames)); !slices.Equal(got, want) {
		t.Errorf("the loader binds %v, predeclared.SkyConfigNames lists %v", got, want)
	}
	if got := []string{skyconfig.ConfigSky, skyconfig.ConfigStarLegacy}; !slices.Equal(got, filekind.SkyConfigFiles) {
		t.Errorf("the loader reads %v, filekind.SkyConfigFiles lists %v", got, filekind.SkyConfigFiles)
	}
}
