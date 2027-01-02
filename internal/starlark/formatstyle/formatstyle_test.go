package formatstyle

import (
	"slices"
	"testing"
)

func TestFind(t *testing.T) {
	names := Names()
	if len(names) == 0 || !slices.IsSorted(names) || len(slices.Compact(slices.Clone(names))) != len(names) {
		t.Errorf("names %q are empty, not sorted or not unique", names)
	}
	for _, name := range names {
		if s, ok := Find(name); !ok || s.Name != name || s == (Style{Name: name}) {
			t.Errorf("%q: %+v, %v", name, s, ok)
		}
	}
	for _, name := range []string{"", "Lucicfg", "other"} {
		if s, ok := Find(name); ok || s != (Style{}) {
			t.Errorf("%q: %+v, %v", name, s, ok)
		}
	}
}
