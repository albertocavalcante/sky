package cli

import (
	"bytes"
	"errors"
	"testing"
)

// limited accepts n bytes, like a disk that fills up.
type limited struct {
	bytes.Buffer
	n   int
	err error
}

func (l *limited) Write(p []byte) (int, error) {
	if room := l.n - l.Len(); room < len(p) {
		n, _ := l.Buffer.Write(p[:room])
		return n, l.err
	}
	return l.Buffer.Write(p)
}

func TestReport(t *testing.T) {
	for _, tt := range []struct {
		name         string
		room         int
		err          error
		code         int
		out, message string
	}{
		{"complete", 100, nil, 1, "one\ntwo\n", ""},
		{"disk full", 5, errors.New("no space left"), 2, "one\nt", "tool: writing output: no space left\n"},
		{"short write without an error", 5, nil, 2, "one\nt", "tool: writing output: short write\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := &limited{n: tt.room, err: tt.err}
			report := NewReport(w)
			Writeln(report, "one")
			Writeln(report, "two")
			Write(report, "")
			var stderr bytes.Buffer
			if code := report.Exit("tool", 1, 2, &stderr); code != tt.code {
				t.Errorf("exit = %d, want %d", code, tt.code)
			}
			if w.String() != tt.out || stderr.String() != tt.message {
				t.Errorf("output %q, message %q", w.String(), stderr.String())
			}
		})
	}
}
