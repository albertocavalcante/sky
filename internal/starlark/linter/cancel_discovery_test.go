package linter

import (
	"context"
	"errors"
	"testing"
)

func TestRunCanceledBeforeEmptyDirectoryDiscovery(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewDriver(NewRegistry()).Run(ctx, []string{t.TempDir()})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}
