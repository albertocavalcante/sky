package skylint

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

var loadCacheHelp = fmt.Sprintf("about how much memory to keep parsed loaded files in, as a `size` such as 32MB. "+
	"0 keeps none, which is slower. The findings are the same (default %dMB)", linter.DefaultLoadCacheBytes>>20)

// newDriver takes the limit as a parameter, so that a caller cannot forget it. A
// driver without it gives the same findings, so no other test would notice.
func newDriver(registry *linter.Registry, cls classifier.Classifier, loadCacheBytes int64) *linter.Driver {
	driver := linter.NewDriverWithClassifier(registry, cls)
	driver.LoadCacheBytes = loadCacheBytes
	return driver
}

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
