package cli

import (
	"os"
	"runtime/debug"
)

// CollectLessOften lets the heap grow to three times the data in use before the garbage
// collector runs, not twice. A tool that reads many files and exits has little data in
// use, so it would collect every few megabytes. Someone who sets GOGC or GOMEMLIMIT gets
// what they asked for. It is for the start of a process that runs one such tool.
func CollectLessOften() {
	if os.Getenv("GOGC") == "" && os.Getenv("GOMEMLIMIT") == "" {
		debug.SetGCPercent(200)
	}
}
