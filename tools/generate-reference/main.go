// Command generate-reference derives CLI and lint references from their implementations.
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/albertocavalcante/sky/internal/ci"
	"github.com/albertocavalcante/sky/internal/cmd/skycheck"
	"github.com/albertocavalcante/sky/internal/cmd/skycov"
	"github.com/albertocavalcante/sky/internal/cmd/skydoc"
	"github.com/albertocavalcante/sky/internal/cmd/skyfmt"
	"github.com/albertocavalcante/sky/internal/cmd/skylint"
	"github.com/albertocavalcante/sky/internal/cmd/skyls"
	"github.com/albertocavalcante/sky/internal/cmd/skyquery"
	"github.com/albertocavalcante/sky/internal/cmd/skyrepl"
	"github.com/albertocavalcante/sky/internal/cmd/skytest"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/linter/lintrules"
)

type runFunc func(context.Context, []string, io.Reader, io.Writer, io.Writer) int

type command struct {
	name string
	run  runFunc
}

var commands = []command{
	{"sky-ci", func(_ context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
		return ci.Run(args, stdin, stdout, stderr)
	}},
	{"skycheck", skycheck.RunWithIO}, {"skycov", skycov.RunWithIO},
	{"skydoc", skydoc.RunWithIO}, {"skyfmt", skyfmt.RunWithIO},
	{"skylint", skylint.RunWithIO}, {"skyls", skyls.RunWithIO},
	{"skyquery", skyquery.RunWithIO}, {"skyrepl", skyrepl.RunWithIO},
	{"skytest", skytest.RunWithIO},
}

func capture(run runFunc, args ...string) (string, error) {
	var output bytes.Buffer
	code := run(context.Background(), args, strings.NewReader(""), &output, &output)
	if code != 0 {
		return "", fmt.Errorf("command %v exited %d: %s", args, code, output.String())
	}
	text := strings.ReplaceAll(output.String(), "\r\n", "\n")
	return strings.ReplaceAll(text, "\t", "    "), nil
}

func fenced(text string) string {
	// Help text may contain backticks. A longer fence prevents accidental closure.
	longest, run := 0, 0
	for _, c := range text {
		if c == '`' {
			run++
			if run > longest {
				longest = run
			}
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", max(3, longest+1))
	return fence + "text\n" + strings.TrimRight(text, "\n") + "\n" + fence + "\n"
}

func generate(cmds []command, lint runFunc, ruleNames []string) (map[string][]byte, error) {
	var flags strings.Builder
	flags.WriteString("---\ntitle: CLI flag reference\n---\n\nThis page is generated from each command's `--help` output. Run `go run -tags=sky_no_lint_checks ./tools/generate-reference` after changing flags.\n\n")
	for _, cmd := range cmds {
		out, err := capture(cmd.run, "--help")
		if err != nil {
			return nil, fmt.Errorf("%s help: %w", cmd.name, err)
		}
		fmt.Fprintf(&flags, "## %s\n\n%s\n", cmd.name, fenced(out))
	}
	rules, err := capture(lint, "--list-rules")
	if err != nil {
		return nil, fmt.Errorf("skylint rules: %w", err)
	}
	var lintPage strings.Builder
	lintPage.WriteString("---\ntitle: Skylint rule reference\n---\n\nThis page is generated from `skylint --list-rules` and `--explain`. Run `go run -tags=sky_no_lint_checks ./tools/generate-reference` after changing rules.\n\n")
	lintPage.WriteString(fenced(rules))
	for _, name := range ruleNames {
		explanation, err := capture(lint, "--explain", name)
		if err != nil {
			return nil, fmt.Errorf("skylint explain %s: %w", name, err)
		}
		fmt.Fprintf(&lintPage, "\n## %s\n\n%s", name, fenced(explanation))
	}
	return map[string][]byte{"cli-flags.mdx": []byte(strings.TrimRight(flags.String(), "\n") + "\n"), "lint-rules.mdx": []byte(lintPage.String())}, nil
}

func writePages(dir string, pages map[string][]byte, check bool) error {
	for _, name := range []string{"cli-flags.mdx", "lint-rules.mdx"} {
		path := filepath.Join(dir, name)
		if check {
			current, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(current, pages[name]) {
				return fmt.Errorf("%s is missing or stale; run go run -tags=sky_no_lint_checks ./tools/generate-reference", path)
			}
		} else if err := os.WriteFile(path, pages[name], 0644); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	check := flag.Bool("check", false, "fail if checked-in references differ")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "unexpected arguments")
		os.Exit(2)
	}
	var names []string
	for _, rule := range lintrules.All(predeclared.Provider{}) {
		names = append(names, rule.Name)
	}
	pages, err := generate(commands, skylint.RunWithIO, names)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := writePages(filepath.Join("docs", "website", "src", "content", "docs", "reference"), pages, *check); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
