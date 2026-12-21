package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeRun(text string, code int) runFunc {
	return func(_ context.Context, _ []string, _ io.Reader, out, _ io.Writer) int {
		_, _ = io.WriteString(out, text)
		return code
	}
}

func TestGenerateUsesHelpAndRules(t *testing.T) {
	lint := func(_ context.Context, args []string, _ io.Reader, out, _ io.Writer) int {
		_, _ = io.WriteString(out, strings.Join(args, " "))
		return 0
	}
	pages, err := generate([]command{{"demo", fakeRun("Usage: demo\r\n  -v\t`verbose`\r\n", 0)}}, lint, []string{"rule-a", "rule-b"})
	if err != nil {
		t.Fatal(err)
	}
	flags := string(pages["cli-flags.mdx"])
	if !strings.Contains(flags, "## demo\n") || !strings.Contains(flags, "Usage: demo\n") || strings.ContainsAny(flags, "\r\t") || strings.HasSuffix(flags, "\n\n") {
		t.Fatalf("bad flags page: %q", flags)
	}
	if page := string(pages["lint-rules.mdx"]); !strings.Contains(page, "--list-rules") || !strings.Contains(page, "## rule-a\n\n```text\n--explain rule-a") || !strings.Contains(page, "## rule-b\n") {
		t.Fatalf("bad rules page: %q", pages["lint-rules.mdx"])
	}
}

func TestGeneratePropagatesFailure(t *testing.T) {
	if _, err := generate([]command{{"bad", fakeRun("failed", 2)}}, fakeRun("", 0), nil); err == nil || !strings.Contains(err.Error(), "bad") {
		t.Fatalf("got %v", err)
	}
}

func TestFenceOutlastsEmbeddedBackticks(t *testing.T) {
	if got := fenced("````"); !strings.HasPrefix(got, "`````text\n") {
		t.Fatalf("unsafe fence: %q", got)
	}
}

func TestCheckDetectsMissingAndStalePages(t *testing.T) {
	dir := t.TempDir()
	pages := map[string][]byte{"cli-flags.mdx": []byte("flags\n"), "lint-rules.mdx": []byte("rules\n")}
	if err := writePages(dir, pages, true); err == nil {
		t.Fatal("missing pages passed")
	}
	if err := writePages(dir, pages, false); err != nil {
		t.Fatal(err)
	}
	if err := writePages(dir, pages, true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lint-rules.mdx"), []byte("stale"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := writePages(dir, pages, true); err == nil {
		t.Fatal("stale page passed")
	}
}
