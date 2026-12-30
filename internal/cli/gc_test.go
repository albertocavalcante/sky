package cli

import (
	"runtime/debug"
	"testing"
)

func TestCollectLessOften(t *testing.T) {
	defer debug.SetGCPercent(debug.SetGCPercent(100))
	for _, tc := range []struct {
		gogc, limit string
		want        int
	}{
		{"", "", 200},
		{"50", "", 100}, // the runtime reads GOGC when it starts, not here
		{"", "1GiB", 100},
	} {
		t.Setenv("GOGC", tc.gogc)
		t.Setenv("GOMEMLIMIT", tc.limit)
		debug.SetGCPercent(100)
		CollectLessOften()
		if got := debug.SetGCPercent(100); got != tc.want {
			t.Errorf("GOGC=%q GOMEMLIMIT=%q: %d, want %d", tc.gogc, tc.limit, got, tc.want)
		}
	}
}
