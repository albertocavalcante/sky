package testing

import (
	"fmt"
	"os"
	"testing"
)

func TestCaptureOutput_ExitCode(t *testing.T) {
	res := CaptureOutput(func() {
		fmt.Println("hello stdout")
		fmt.Fprintln(os.Stderr, "hello stderr")
		panic(ExitCode(42))
	})

	if res.ExitCode != 42 {
		t.Fatalf("ExitCode = %d, want 42", res.ExitCode)
	}
	if res.Stdout != "hello stdout\n" {
		t.Fatalf("Stdout = %q, want %q", res.Stdout, "hello stdout\n")
	}
	if res.Stderr != "hello stderr\n" {
		t.Fatalf("Stderr = %q, want %q", res.Stderr, "hello stderr\n")
	}
}

func TestCaptureOutput_ExitCodeZero(t *testing.T) {
	res := CaptureOutput(func() {
		fmt.Print("ok")
		panic(ExitCode(0))
	})
	if res.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0", res.ExitCode)
	}
	if res.Stdout != "ok" {
		t.Fatalf("Stdout = %q, want %q", res.Stdout, "ok")
	}
}

func TestCaptureOutput_RestoresStreamsOnPanic(t *testing.T) {
	origStdout := os.Stdout
	origStderr := os.Stderr

	var recovered any
	func() {
		defer func() { recovered = recover() }()
		CaptureOutput(func() {
			fmt.Println("before panic")
			panic("boom")
		})
	}()

	if recovered != "boom" {
		t.Fatalf("recovered = %v, want boom", recovered)
	}
	if os.Stdout != origStdout {
		os.Stdout = origStdout
		t.Fatal("os.Stdout was not restored after panic")
	}
	if os.Stderr != origStderr {
		os.Stderr = origStderr
		t.Fatal("os.Stderr was not restored after panic")
	}
}

func TestCaptureOutputSimple_RestoresStreamsOnPanic(t *testing.T) {
	origStdout := os.Stdout
	origStderr := os.Stderr

	var recovered any
	func() {
		defer func() { recovered = recover() }()
		CaptureOutputSimple(func() {
			fmt.Println("before panic")
			panic("boom-simple")
		})
	}()

	if recovered != "boom-simple" {
		t.Fatalf("recovered = %v, want boom-simple", recovered)
	}
	if os.Stdout != origStdout {
		os.Stdout = origStdout
		t.Fatal("os.Stdout was not restored after panic")
	}
	if os.Stderr != origStderr {
		os.Stderr = origStderr
		t.Fatal("os.Stderr was not restored after panic")
	}
}

func TestMockEnvFull_VerboseMultiDigit(t *testing.T) {
	cleanup := MockEnvFull(EnvConfig{
		Mode:    "exec",
		Name:    "demo",
		Verbose: 10,
	})
	defer cleanup()

	if got := os.Getenv("SKY_VERBOSE"); got != "10" {
		t.Fatalf("SKY_VERBOSE = %q, want %q", got, "10")
	}
}
