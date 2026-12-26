package builtins

import (
	"slices"
	"testing"
)

func TestCoreNames(t *testing.T) {
	if !slices.IsSorted(coreFunctions) {
		t.Error("IsCoreFunction needs sorted names")
	}
	for _, name := range CoreNames() {
		if IsCoreConstant(name) == IsCoreFunction(name) {
			t.Errorf("%s: constant and function are both %v", name, IsCoreFunction(name))
		}
	}
	for _, name := range []string{"", "depset", "true"} {
		if IsCoreConstant(name) || IsCoreFunction(name) {
			t.Errorf("%q is a core name", name)
		}
	}
	CoreNames()[0] = "changed"
	if slices.Contains(CoreNames(), "changed") {
		t.Error("a caller can change the core names")
	}
}
