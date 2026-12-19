//go:build !unix

package main

import "os/exec"

// configureProcessGroup is a no-op where process groups are unavailable;
// cancellation kills only the tool itself.
func configureProcessGroup(*exec.Cmd) {}
