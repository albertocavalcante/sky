package linter

import (
	"errors"
	"testing"
)

func TestExactEnableSelectors(t *testing.T) {
	type action struct {
		enable   bool
		selector string
	}
	tests := []struct {
		name         string
		actions      []action
		wantExact    bool
		wantOrdinary bool
	}{
		{name: "default", wantOrdinary: true},
		{name: "all", actions: []action{{true, "all"}}, wantOrdinary: true},
		{name: "category", actions: []action{{true, "performance"}}, wantOrdinary: true},
		{name: "glob", actions: []action{{true, "exp*"}}, wantOrdinary: true},
		{name: "exact", actions: []action{{true, "experimental"}}, wantExact: true, wantOrdinary: true},
		{name: "broad enable preserves enabled", actions: []action{{true, "experimental"}, {true, "all"}}, wantExact: true, wantOrdinary: true},
		{name: "broad disable wins", actions: []action{{true, "experimental"}, {false, "performance"}}},
		{name: "exact enable after broad disable", actions: []action{{false, "all"}, {true, "experimental"}}, wantExact: true},
		{name: "broad enable ordinary after disable", actions: []action{{false, "all"}, {true, "performance"}}, wantOrdinary: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := NewRegistry()
			if err := r.Register(&Rule{Name: "experimental", Category: "performance", ExactEnable: true}, &Rule{Name: "ordinary", Category: "performance"}); err != nil {
				t.Fatal(err)
			}
			for _, action := range tt.actions {
				var err error
				if action.enable {
					err = r.Enable(action.selector)
				} else {
					err = r.Disable(action.selector)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if got := r.enabled["experimental"]; got != tt.wantExact {
				t.Errorf("experimental enabled = %v, want %v", got, tt.wantExact)
			}
			if got := r.enabled["ordinary"]; got != tt.wantOrdinary {
				t.Errorf("ordinary enabled = %v, want %v", got, tt.wantOrdinary)
			}
		})
	}
}

func TestExactEnableMatchedSelectorIsNotUnknown(t *testing.T) {
	r := NewRegistry()
	if err := r.Register(&Rule{Name: "experimental", Category: "performance", ExactEnable: true}); err != nil {
		t.Fatal(err)
	}
	for _, selector := range []string{"all", "performance", "exp*"} {
		if err := r.Enable(selector); err != nil {
			t.Errorf("Enable(%q): %v", selector, err)
		}
	}
	if err := r.Enable("missing*"); !errors.Is(err, ErrUnknownRule) {
		t.Errorf("Enable(missing*) = %v, want ErrUnknownRule", err)
	}
}
