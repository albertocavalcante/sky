//go:build unix

package skycheck

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnreadableDirectoryKeepsOtherFiles(t *testing.T) {
	root := t.TempDir()
	good, blocked := filepath.Join(root, "a.star"), filepath.Join(root, "z-blocked")
	if err := os.WriteFile(good, []byte("x = missing_name\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(blocked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(blocked, 0700) })
	if _, err := os.ReadDir(blocked); err == nil {
		t.Skip("permissions do not prevent directory reads")
	}
	var out, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--json", root}, nil, &out, &stderr)
	if code != exitError || !strings.Contains(out.String(), "a.star") || !strings.Contains(stderr.String(), "z-blocked") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), stderr.String())
	}
	out.Reset()
	stderr.Reset()
	code = RunWithIO(context.Background(), []string{"--format=sarif", root}, nil, &out, &stderr)
	if code != exitError || out.Len() != 0 || !strings.Contains(stderr.String(), "z-blocked") {
		t.Fatalf("SARIF exit %d, stdout %q, stderr %q", code, out.String(), stderr.String())
	}

}

// One unreadable file must not hide the findings of the others, before and after it.
func TestUnreadableFileKeepsOtherFiles(t *testing.T) {
	root := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write("a.star", "x = missing_a\n")
	write("z.star", "x = missing_z\n")
	blocked := write("m.star", "x = 1\n")
	if err := os.Chmod(blocked, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(blocked); err == nil {
		t.Skip("permissions do not prevent file reads")
	}

	run := func(args ...string) (code int, stdout, stderr string) {
		var out, errOut bytes.Buffer
		code = RunWithIO(context.Background(), args, nil, &out, &errOut)
		if strings.Count(errOut.String(), "skycheck: "+blocked+": ") != 1 {
			t.Errorf("%q: stderr %q, want one error about %s", args, errOut.String(), blocked)
		}
		return code, out.String(), errOut.String()
	}

	code, stdout, _ := run("--json", root)
	var report jsonOutput
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("stdout %q: %v", stdout, err)
	}
	if code != exitError || report.Files != 2 || report.Errors != 2 || len(report.Dialects) != 2 || !report.Incomplete || len(report.InputErrors) != 1 || report.InputErrors[0].Path != blocked {
		t.Errorf("exit %d, report %+v, want 2 files with an error each", code, report)
	}

	code, stdout, _ = run(root)
	if code != exitError ||
		!strings.Contains(stdout, "missing_a") ||
		!strings.Contains(stdout, "missing_z") ||
		!strings.Contains(stdout, "in 2 file(s)") {
		t.Errorf("exit %d, stdout %q", code, stdout)
	}

	// Without findings, or with only warnings, the exit code still says that the run is
	// incomplete.
	write("a.star", "def f():\n    unused = 1\n")
	write("z.star", "x = 1\n")
	if code, stdout, _ := run(root); code != exitError || !strings.Contains(stdout, "1 warning(s)") {
		t.Errorf("only warnings: exit %d, stdout %q", code, stdout)
	}
	write("a.star", "x = 1\n")
	if code, _, _ := run(root); code != exitError {
		t.Errorf("no findings: exit %d", code)
	}

	// An incomplete SARIF report would close existing alerts, so there is none.
	if code, stdout, _ := run("--format=sarif", root); code != exitError || stdout != "" {
		t.Errorf("SARIF: exit %d, stdout %q", code, stdout)
	}
}

// "Checked 0 file(s), no issues found" reads like a success if the errors are elsewhere.
func TestOnlyUnreadableFilesHaveNoSummary(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "a.star")
	if err := os.WriteFile(blocked, []byte("x = 1\n"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(blocked); err == nil {
		t.Skip("permissions do not prevent file reads")
	}

	run := func(args ...string) string {
		var out, stderr bytes.Buffer
		code := RunWithIO(context.Background(), args, nil, &out, &stderr)
		if code != exitError || !strings.Contains(stderr.String(), blocked) {
			t.Errorf("%q: exit %d, stderr %q, want exit 1 and the read error", args, code, stderr.String())
		}
		return out.String()
	}

	if stdout := run(blocked); stdout != "" {
		t.Errorf("text: stdout %q, want nothing", stdout)
	}
	if stdout := run("--json", blocked); !strings.Contains(stdout, `"files": 0`) {
		t.Errorf("JSON: stdout %q, want a report", stdout)
	}

	// A partial check must not look like a clean run.
	readable := filepath.Join(t.TempDir(), "b.star")
	if err := os.WriteFile(readable, []byte("x = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if stdout := run(blocked, readable); stdout != "Incomplete check: 1 file checked, 1 input failure\n" {
		t.Errorf("with a readable file: stdout %q", stdout)
	}
}
