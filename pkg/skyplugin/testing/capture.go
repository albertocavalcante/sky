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
// It cannot intercept os.Exit. Code under test can panic(ExitCode(n)) to
// report an exit status. ExitCode in the result is 0 when fn returns.
//
// Note: This function is not safe for concurrent use and should
// only be used in tests.
//
// Usage:
//
//	result := skytesting.CaptureOutput(func() {
//		fmt.Println("Hello")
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

// ExitFunc is a hook for code under test that calls it instead of os.Exit.
// Nothing in this package reads it.
//
// Usage:
//
//	skytesting.ExitFunc = func(code int) { panic(skytesting.ExitCode(code)) }
//	defer func() { skytesting.ExitFunc = nil }()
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
