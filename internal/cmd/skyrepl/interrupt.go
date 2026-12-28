package skyrepl

import (
	"os"
	"slices"
	"sync"
	"time"

	"go.starlark.net/starlark"
)

// interrupts cancels every thread that is running for the prompt. load() runs
// each module on its own thread, so cancelling only the prompt's thread would
// leave a slow module running.
type interrupts struct {
	mu          sync.Mutex
	interrupted bool
	threads     []*starlark.Thread
}

// add registers a thread until remove is called. A thread that starts after an
// interrupt, but before the prompt returns, is cancelled at once.
func (i *interrupts) add(thread *starlark.Thread) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.threads = append(i.threads, thread)
	if i.interrupted {
		thread.Cancel("interrupted")
	}
}

// remove forgets a finished thread and reports whether it may have been
// interrupted, in which case its error says nothing about the module.
func (i *interrupts) remove(thread *starlark.Thread) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.threads = slices.DeleteFunc(i.threads, func(t *starlark.Thread) bool { return t == thread })
	return i.interrupted
}

// interrupt cancels all registered threads.
func (i *interrupts) interrupt() {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.interrupted = true
	for _, thread := range i.threads {
		thread.Cancel("interrupted")
	}
}

// reset lets the registered threads run again.
func (i *interrupts) reset() {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.interrupted = false
	for _, thread := range i.threads {
		thread.Uncancel()
	}
}

// handleInterrupts interrupts running for each signal until done is closed. Two
// signals within half a second also call exit.
func handleInterrupts(signals <-chan os.Signal, done <-chan struct{}, running *interrupts, exit func()) {
	var last time.Time
	for {
		select {
		case <-done:
			return
		case <-signals:
			now := time.Now()
			if now.Sub(last) < 500*time.Millisecond {
				exit()
			}
			last = now
			running.interrupt()
		}
	}
}
