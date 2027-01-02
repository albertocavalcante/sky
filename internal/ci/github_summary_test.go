package ci

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type errWriter struct{ err error }

func (w errWriter) Write([]byte) (int, error) {
	return 0, w.err
}

func TestGitHubWriteErrorsPropagate(t *testing.T) {
	wantErr := errors.New("disk full")
	h := &GitHubHandler{Config: Config{Coverage: 85.0}}
	r := &TestResults{Passed: 1, Total: 1}

	if err := h.writeSummaryTo(errWriter{err: wantErr}, r); !errors.Is(err, wantErr) {
		t.Errorf("writeSummaryTo error = %v, want %v", err, wantErr)
	}
	if err := h.writeOutputsTo(errWriter{err: wantErr}, r); !errors.Is(err, wantErr) {
		t.Errorf("writeOutputsTo error = %v, want %v", err, wantErr)
	}
}

func TestSummaryFenceSurvivesBackticksInFailureMessage(t *testing.T) {
	summary := filepath.Join(t.TempDir(), "summary.md")
	t.Setenv("GITHUB_STEP_SUMMARY", summary)
	r := &TestResults{Failed: 1, Total: 1, Results: []FileResult{{
		File:  "a_test.star",
		Tests: []TestResult{{Name: "test_x", Error: "want ```\n# injected heading\n``` got"}},
	}}}
	if err := (&GitHubHandler{}).writeSummary(r); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(summary)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	// The message contains a run of 3 backticks, so the fence must be 4.
	if strings.Count(got, "\n````\n") != 2 {
		t.Errorf("want an opening and a closing 4-backtick fence, got:\n%s", got)
	}
	if !strings.Contains(got, "# injected heading") {
		t.Errorf("message missing from summary:\n%s", got)
	}
}
