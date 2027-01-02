package cli

import (
	"os"
	"runtime/debug"
)

// batchReserve is small enough that allocating it normally does not start a collection:
// with a percentage of 200, the first one is at almost 8 MB.
const batchReserve = 4 << 20

// reserve is never read or written. It normally takes address space and no memory.
var reserve []byte //nolint:unused // the variable keeps the reserve in use

// CollectLessOften lets the heap grow to three times the data in use before the garbage
// collector runs, not twice. A tool that reads many files and exits has little data in
// use, so it would collect every few megabytes. The reserve counts as data in use. Once a
// tool has a few megabytes of its own, each collection waits for up to 8 MB more garbage.
// With less, it changes little, and the first collection comes sooner than without
// the reserve.
//
// Someone who sets GOGC or GOMEMLIMIT gets what they asked for. It is for the start of a
// process that runs one such tool. Later, the reserve could get pages that were in use
// before, and then Go writes zeros to all of it.
func CollectLessOften() {
	if os.Getenv("GOGC") == "" && os.Getenv("GOMEMLIMIT") == "" {
		debug.SetGCPercent(200)
		reserve = make([]byte, batchReserve)
	}
}
