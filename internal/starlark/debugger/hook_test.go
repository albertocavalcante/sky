package debugger

import (
	"testing"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// BenchmarkExecHook runs a loop of 100,000 iterations with no breakpoint set. The
// interpreter calls the hook at every instruction.
func BenchmarkExecHook(b *testing.B) {
	const src = "def f():\n    n = 0\n    for i in range(100000):\n        n += i\n        n -= 1\n    return n\nf()\n"
	adapter := NewAdapter()
	b.Cleanup(func() { _ = adapter.Close() })
	for b.Loop() {
		thread := &starlark.Thread{Name: "bench"}
		thread.OnExec = func(fn *starlark.Function, pc uint32) { adapter.onExec(thread, fn, pc) }
		if _, err := starlark.ExecFileOptions(&syntax.FileOptions{}, thread, "bench.star", src, nil); err != nil {
			b.Fatal(err)
		}
	}
}
