package ci

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
