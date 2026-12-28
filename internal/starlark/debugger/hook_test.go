package debugger

import (
	"testing"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// BenchmarkStatementHook runs 300,000 statements with no breakpoint set.
func BenchmarkStatementHook(b *testing.B) {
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
