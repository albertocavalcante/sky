package tester

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.starlark.net/starlark"
)

func TestRunFileContextCancelsActiveTest(t *testing.T) {
	started := make(chan struct{})
	opts := DefaultOptions()
	opts.Predeclared["started"] = starlark.NewBuiltin("started", func(_ *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		close(started)
		return starlark.None, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := New(opts).RunFileContext(ctx, "test.star", []byte("def test_loop():\n    started()\n    for i in range(1000000000):\n        pass\n"))
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("test ended before starting: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("test did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled test did not stop")
	}
}
