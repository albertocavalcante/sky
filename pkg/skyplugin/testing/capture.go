package testing

import (
	"bytes"
	"io"
	"os"
	"sync"
)

// CaptureResult holds captured output from a function.
type CaptureResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// CaptureOutput captures stdout and stderr from a function.
// It also catches os.Exit calls and records the exit code.
//
// Note: This function is not safe for concurrent use and should
// only be used in tests.
//
// Usage:
//
//	result := testing.CaptureOutput(func() {
//		fmt.Println("Hello")
//		os.Exit(0)
//	})
//	if result.Stdout != "Hello\n" {
//		t.Error("unexpected output")
//	}
func CaptureOutput(fn func()) CaptureResult {
	result := CaptureResult{ExitCode: -1}
	result.Stdout, result.Stderr = captureStreams(func() {
		defer func() {
			if r := recover(); r != nil {
				if exitCode, ok := r.(ExitCode); ok {
					result.ExitCode = int(exitCode)
					return
				}
				panic(r) // Re-panic for other panics
			}
		}()

		fn()
		result.ExitCode = 0
	})
	return result
}

// ExitFunc can be set to capture os.Exit calls in tests.
// Set this before calling the function under test.
//
// Usage:
//
//	testing.ExitFunc = func(code int) { panic(testing.ExitCode(code)) }
//	defer func() { testing.ExitFunc = nil }()
var ExitFunc func(code int)

// ExitCode is used with panic to simulate os.Exit in tests.
type ExitCode int

// CaptureOutputSimple captures stdout and stderr without exit handling.
// Use this when the function under test doesn't call os.Exit.
func CaptureOutputSimple(fn func()) (stdout, stderr string) {
	return captureStreams(fn)
}

func captureStreams(fn func()) (stdout, stderr string) {
	oldStdout := os.Stdout
	oldStderr := os.Stderr

	rOut, wOut, err := os.Pipe()
	if err != nil {
		panic(err)
	}
	rErr, wErr, err := os.Pipe()
	if err != nil {
		_ = rOut.Close()
		_ = wOut.Close()
		panic(err)
	}

	os.Stdout = wOut
	os.Stderr = wErr

	var outBuf, errBuf bytes.Buffer
	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		_, _ = io.Copy(&outBuf, rOut)
	}()

	go func() {
		defer wg.Done()
		_, _ = io.Copy(&errBuf, rErr)
	}()

	defer func() {
		os.Stdout = oldStdout
		os.Stderr = oldStderr
		_ = wOut.Close()
		_ = wErr.Close()
		wg.Wait()
		_ = rOut.Close()
		_ = rErr.Close()
		stdout = outBuf.String()
		stderr = errBuf.String()
	}()

	fn()
	return "", ""
}
