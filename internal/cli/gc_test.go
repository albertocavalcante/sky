package cli

import (
	"math"
	"runtime"
	"runtime/debug"
	"testing"
)

func TestCollectLessOften(t *testing.T) {
	defer debug.SetGCPercent(debug.SetGCPercent(100))
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(math.MaxInt64))
	defer func() { reserve = nil }()
	for _, tc := range []struct {
		gogc, limit string
		want        bool
	}{
		{"", "", true},
		{"50", "", false}, // the runtime reads GOGC when it starts, not here
		{"", "1GiB", false},
	} {
		t.Setenv("GOGC", tc.gogc)
		t.Setenv("GOMEMLIMIT", tc.limit)
		debug.SetGCPercent(100)
		reserve = nil
		CollectLessOften()
		runtime.GC()
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		// The heap grows to three times what is in use, with the reserve.
		got := stats.NextGC >= 3*batchReserve
		percent := debug.SetGCPercent(100)
		if got != tc.want || (percent == 200) != tc.want {
			t.Errorf("GOGC=%q GOMEMLIMIT=%q: next collection at %d bytes with %d%%, want it later: %v", tc.gogc, tc.limit, stats.NextGC, percent, tc.want)
		}
	}
}
