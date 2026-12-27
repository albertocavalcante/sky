// Command skydap is a Debug Adapter Protocol (DAP) server for Starlark.
package main

import (
	"os"

	"github.com/albertocavalcante/sky/internal/cmd/skydap"
)

func main() {
	os.Exit(skydap.Run(os.Args[1:]))
}
