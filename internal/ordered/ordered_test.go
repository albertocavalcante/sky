package ordered

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

// procs sets GOMAXPROCS for a test.
func procs(t *testing.T, n int) {
	t.Helper()
	old := runtime.GOMAXPROCS(n)
	t.Cleanup(func() { runtime.GOMAXPROCS(old) })
}

func numbers(n int) []int {
	items := make([]int, n)
	for i := range items {
		items[i] = i
	}
	return items
}

func TestMapKeepsOrder(t *testing.T) {
	procs(t, 4)
	// The first item ends only after a later one did.
	later := make(chan struct{})
	work := func(i int) string {
		switch i {
		case 0:
			<-later
		case 1:
			close(later)
		}
		return strconv.Itoa(i)
	}
	var got []string
	for r, err := range Map(t.Context(), numbers(100), work) {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	if len(got) != 100 {
		t.Fatalf("%d results, want 100", len(got))
	}
	for i, r := range got {
		if r != strconv.Itoa(i) {
			t.Fatalf("result %d = %q", i, r)
		}
	}
}

func TestMapSameWithOneAndManyWorkers(t *testing.T) {
	run := func(n int) (got []error) {
		procs(t, n)
		work := func(i int) error {
			if i == 7 {
				return errors.New("item 7")
			}
			return nil
		}
		for r, err := range Map(t.Context(), numbers(20), work) {
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, r)
		}
		return got
	}
	for _, n := range []int{1, 8} {
		got := run(n)
		// An error of one item is a result like any other.
		if len(got) != 20 || slices.IndexFunc(got, func(err error) bool { return err != nil }) != 7 {
			t.Errorf("GOMAXPROCS=%d: %v", n, got)
		}
	}
}

func TestMapLimitsTheWorkAhead(t *testing.T) {
	for _, tc := range []struct{ procs, workers int }{{3, 3}, {16, 4}} {
		procs(t, tc.procs)
		var running, most, started atomic.Int64
		work := func(i int) int {
			started.Add(1)
			now := running.Add(1)
			for old := most.Load(); now > old && !most.CompareAndSwap(old, now); old = most.Load() {
			}
			running.Add(-1)
			return i
		}
		read := 0
		for _, err := range Map(t.Context(), numbers(1000), work) {
			if err != nil {
				t.Fatal(err)
			}
			read++
			// read counts the result that the loop holds. Beyond it, only the
			// results that wait for the loop can have been started.
			if ahead := int(started.Load()) - read; ahead > 2*tc.workers {
				t.Fatalf("GOMAXPROCS=%d: %d results ahead of the caller", tc.procs, ahead)
			}
		}
		if most.Load() > int64(tc.workers) {
			t.Errorf("GOMAXPROCS=%d: %d calls at once, want at most %d", tc.procs, most.Load(), tc.workers)
		}
	}
}

// The second panic happens first, but the caller sees the one of the earlier
// item, after all results before it.
func TestMapRaisesPanicsInOrder(t *testing.T) {
	procs(t, 4)
	later := make(chan struct{})
	work := func(i int) int {
		switch i {
		case 5:
			<-later
			panic("item 5")
		case 6:
			defer close(later)
			panic("item 6")
		}
		return i
	}
	read := 0
	defer func() {
		p, ok := recover().(*Panic)
		if !ok || p.Value != "item 5" || read != 5 {
			t.Fatalf("panic %v after %d results", p, read)
		}
		// The stack is that of the worker.
		if !strings.Contains(p.Error(), "item 5") || !strings.Contains(p.Error(), "TestMapRaisesPanicsInOrder.func") {
			t.Errorf("message:\n%s", p.Error())
		}
	}()
	for _, err := range Map(t.Context(), numbers(20), work) {
		if err != nil {
			t.Error(err)
		}
		read++
	}
}

func TestMapCanceled(t *testing.T) {
	procs(t, 4)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var calls, running atomic.Int64
	work := func(i int) int {
		running.Add(1)
		defer running.Add(-1)
		calls.Add(1)
		return i
	}
	read := 0
	var last error
	for _, err := range Map(ctx, numbers(1000), work) {
		if last = err; err != nil {
			break
		}
		read++
		cancel()
	}
	if !errors.Is(last, context.Canceled) {
		t.Errorf("error = %v after %d results", last, read)
	}
	if running.Load() != 0 || calls.Load() > 2*4+1 {
		t.Errorf("%d calls, %d still running", calls.Load(), running.Load())
	}

	calls.Store(0)
	for _, err := range Map(ctx, numbers(10), work) {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v", err)
		}
	}
	if calls.Load() != 0 {
		t.Errorf("%d calls after cancellation", calls.Load())
	}
}

func TestMapStopsWithTheLoop(t *testing.T) {
	procs(t, 4)
	synctest.Test(t, func(t *testing.T) {
		entered, release, ended := make(chan struct{}), make(chan struct{}), make(chan struct{})
		work := func(i int) int {
			if i == 1 {
				close(entered)
				<-release
			}
			return i
		}
		go func() {
			defer close(ended)
			for _, err := range Map(t.Context(), numbers(1000), work) {
				if err != nil {
					t.Error(err)
				}
				<-entered
				break
			}
		}()
		// Wait returns when every goroutine here is blocked or done.
		synctest.Wait()
		select {
		case <-ended:
			t.Error("the loop ended while a call was still running")
		default:
		}
		close(release)
		<-ended
	})
}

func TestMapOfNothing(t *testing.T) {
	for _, err := range Map(t.Context(), nil, func(i int) int { return i }) {
		t.Errorf("a result for no item, error %v", err)
	}
}

func TestLazy(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	work := func(i int) int { calls++; return i }
	var last error
	for r, err := range Lazy(ctx, numbers(10), work) {
		if last = err; err != nil {
			break
		}
		if calls != r+1 {
			t.Fatalf("%d calls at result %d", calls, r)
		}
		if r == 2 {
			cancel()
		}
	}
	if !errors.Is(last, context.Canceled) || calls != 3 {
		t.Errorf("error = %v, %d calls", last, calls)
	}
}
