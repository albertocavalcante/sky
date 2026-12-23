package skylint

import (
	"errors"
	"math"
	"strconv"
	"strings"
)

// parseSize reads a number of bytes, with KB, MB or GB for multiples of 1024.
func parseSize(value string) (int64, error) {
	number, unit := strings.ToUpper(strings.TrimSpace(value)), int64(1)
	for _, u := range []struct {
		suffix string
		bytes  int64
	}{
		{"KB", 1 << 10},
		{"MB", 1 << 20},
		{"GB", 1 << 30},
	} {
		if rest, ok := strings.CutSuffix(number, u.suffix); ok {
			number, unit = strings.TrimSpace(rest), u.bytes
			break
		}
	}
	n, err := strconv.ParseInt(number, 10, 64)
	if err != nil || n < 0 || n > math.MaxInt64/unit {
		return 0, errors.New("want a size such as 64MB, or 0")
	}
	return n * unit, nil
}
