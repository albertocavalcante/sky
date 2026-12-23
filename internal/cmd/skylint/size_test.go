package skylint

import (
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

func TestDriverGetsTheLoadCacheLimit(t *testing.T) {
	for _, want := range []int64{0, 5 << 20} {
		if got := newDriver(linter.NewRegistry(), nil, want).LoadCacheBytes; got != want {
			t.Errorf("limit = %d, want %d", got, want)
		}
	}
}

func TestParseSize(t *testing.T) {
	for value, want := range map[string]int64{
		"0":     0,
		"0MB":   0,
		"512":   512,
		"8KB":   8 << 10,
		"64MB":  64 << 20,
		"64 mb": 64 << 20,
		"2GB":   2 << 30,
	} {
		if got, err := parseSize(value); err != nil || got != want {
			t.Errorf("parseSize(%q) = %d, %v; want %d", value, got, err, want)
		}
	}
	for _, value := range []string{"", "MB", "-1", "-1MB", "1.5GB", "64M", "64TB", "9223372036854775807KB"} {
		if got, err := parseSize(value); err == nil {
			t.Errorf("parseSize(%q) = %d; want an error", value, got)
		}
	}
}
