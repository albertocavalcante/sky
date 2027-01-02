package cli

import (
	"io"
	"sync"
)

// Report is the output that a tool was asked for. The write helpers of this
// package drop errors, so Report keeps the first one for the exit code: a cut
// or empty report must not look like a complete one.
type Report struct {
	w   io.Writer
	mu  sync.Mutex
	err error
}

// NewReport returns a Report that writes to w.
func NewReport(w io.Writer) *Report { return &Report{w: w} }

// Write writes p. After an error it writes nothing more, which would leave a gap.
func (r *Report) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return 0, r.err
	}
	n, err := r.w.Write(p)
	if err == nil && n < len(p) {
		err = io.ErrShortWrite
	}
	r.err = err
	return n, err
}

// Exit returns code, or failed with a message from tool if a write failed.
func (r *Report) Exit(tool string, code, failed int, stderr io.Writer) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err == nil {
		return code
	}
	Writef(stderr, "%s: writing output: %v\n", tool, r.err)
	return failed
}
