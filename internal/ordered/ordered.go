// Package ordered works on the items of a list and yields the results in the
// order of the list, so that a tool can use several processors and still report
// as if it took one file after another.
package ordered

import (
	"context"
	"fmt"
	"iter"
	"runtime"
	"runtime/debug"
	"sync"
)

// More workers than this add no speed, only CPU time, mostly in the garbage
// collector.
const maxWorkers = 4

// Workers is how many calls of work Map makes at the same time for n items.
func Workers(n int) int { return min(runtime.GOMAXPROCS(0), maxWorkers, n) }

// Map calls work for each item on several goroutines, at most GOMAXPROCS and
// four, and yields the results in the order of the items on the goroutine of the
// caller. work must be safe to call concurrently. At most two results per
// goroutine wait for the caller.
//
// A panic in work is raised again on the goroutine of the caller, when the loop
// reaches its item, as a *Panic.
//
// No call of work starts after ctx is done. The first result that is then missing
// is yielded as the error of ctx, which ends the sequence. When the loop over the
// sequence ends, no call of work is still running.
func Map[In, Out any](ctx context.Context, items []In, work func(In) Out) iter.Seq2[Out, error] {
	return func(yield func(Out, error) bool) {
		workers := Workers(len(items))
		if workers == 0 {
			return
		}
		type result struct {
			value Out
			done  bool // false if work was not called
			panic *Panic
		}
		type job struct {
			item In
			out  chan<- result
		}
		jobs := make(chan job)
		// The results to come, in order. Its size limits how far the work runs ahead.
		pending := make(chan (<-chan result), 2*workers)
		stop := make(chan struct{})
		var wg sync.WaitGroup
		defer wg.Wait()
		defer close(stop)

		wg.Go(func() {
			defer close(pending)
			defer close(jobs)
			for _, item := range items {
				out := make(chan result, 1)
				select {
				case pending <- out:
				case <-stop:
					return
				}
				select {
				case jobs <- job{item, out}:
				case <-stop:
					return
				}
			}
		})
		call := func(item In) (r result) {
			defer func() {
				if value := recover(); value != nil {
					r = result{done: true, panic: &Panic{value, debug.Stack()}}
				}
			}()
			return result{value: work(item), done: true}
		}
		for range workers {
			wg.Go(func() {
				for j := range jobs {
					var r result
					select {
					case <-stop:
					default:
						if ctx.Err() == nil {
							r = call(j.item)
						}
					}
					j.out <- r
				}
			})
		}

		for out := range pending {
			r := <-out
			if !r.done {
				var none Out
				yield(none, ctx.Err())
				return
			}
			if r.panic != nil {
				panic(r.panic)
			}
			if !yield(r.value, nil) {
				return
			}
		}
	}
}

// Panic is a panic of work, with the stack of the goroutine that it was on.
type Panic struct {
	Value any
	Stack []byte
}

// Error implements error, so that an unrecovered Panic prints both.
func (p *Panic) Error() string { return fmt.Sprintf("%v\n\n%s", p.Value, p.Stack) }

// Lazy is like Map, but calls work on the goroutine of the caller and only when
// the loop asks for the result. It is for items that depend on what the loop did
// with the items before them.
func Lazy[In, Out any](ctx context.Context, items []In, work func(In) Out) iter.Seq2[Out, error] {
	return func(yield func(Out, error) bool) {
		for _, item := range items {
			if err := ctx.Err(); err != nil {
				var none Out
				yield(none, err)
				return
			}
			if !yield(work(item), nil) {
				return
			}
		}
	}
}
