// Package main implements a custom lint rule plugin for Starlark.
//
// This example demonstrates how to create custom lint rules that extend
// Sky's built-in linting capabilities.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/albertocavalcante/sky/examples/plugins/custom-lint/rules"
)

const (
	pluginName    = "custom-lint"
	pluginVersion = "1.0.0"
	pluginSummary = "Custom lint rules for Starlark files"
)

func main() {
	// Verify we're running as a Sky plugin
	if os.Getenv("SKY_PLUGIN") != "1" {
		fmt.Fprintf(os.Stderr, "This is a Sky plugin. Run it with: sky %s\n", pluginName)
		os.Exit(1)
	}

	// Handle metadata request
	if os.Getenv("SKY_PLUGIN_MODE") == "metadata" {
		outputMetadata()
		return
	}

	// Run the plugin
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func outputMetadata() {
	metadata := map[string]any{
		"api_version": 1,
		"name":        pluginName,
		"version":     pluginVersion,
		"summary":     pluginSummary,
		"commands": []map[string]string{
			{
				"name":    pluginName,
				"summary": pluginSummary,
			},
		},
	}

	enc := json.NewEncoder(os.Stdout)
	if err := enc.Encode(metadata); err != nil {
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(pluginName, flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOutput := fs.Bool("json", false, "output as JSON")
	recursive := fs.Bool("r", false, "recursively scan directories")
	showVersion := fs.Bool("version", false, "show version")
	listRules := fs.Bool("list", false, "list available rules")

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	if *showVersion {
		_, _ = fmt.Fprintf(stdout, "%s %s\n", pluginName, pluginVersion)
		return 0
	}

	if *listRules {
		printRules(stdout)
		return 0
	}

	// Get files to analyze
	paths := fs.Args()
	if len(paths) == 0 {
		paths = []string{"."}
	}

	allFindings := make([]rules.Finding, 0)
	errors := make([]string, 0)

	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			errors = append(errors, inputError(runtime.GOOS, path, err))
			continue
		}

		if info.IsDir() {
			if *recursive {
				findings, errs := lintDirectory(path)
				allFindings = append(allFindings, findings...)
				errors = append(errors, errs...)
			} else {
				// Non-recursive: just lint files in this dir
				entries, err := os.ReadDir(path)
				if err != nil {
					errors = append(errors, inputError(runtime.GOOS, path, err))
					continue
				}
				for _, entry := range entries {
					if entry.IsDir() {
						continue
					}
					if isStarlarkFile(entry.Name()) {
						filePath := filepath.Join(path, entry.Name())
						findings, err := rules.LintFile(filePath)
						if err != nil {
							errors = append(errors, inputError(runtime.GOOS, filePath, err))
						} else {
							allFindings = append(allFindings, findings...)
						}
					}
				}
			}
		} else {
			findings, err := rules.LintFile(path)
			if err != nil {
				errors = append(errors, inputError(runtime.GOOS, path, err))
			} else {
				allFindings = append(allFindings, findings...)
			}
		}
	}

	// Output results
	if *jsonOutput || os.Getenv("SKY_OUTPUT_FORMAT") == "json" {
		result := map[string]any{
			"findings": allFindings,
			"errors":   errors,
			"summary": map[string]int{
				"files":    countUniqueFiles(allFindings),
				"findings": len(allFindings),
				"errors":   len(errors),
			},
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(result); err != nil {
			_, _ = fmt.Fprintf(stderr, "error encoding JSON: %v\n", err)
			return 2
		}
	} else {
		printTextOutput(stdout, allFindings, errors)
	}

	if len(errors) > 0 {
		return 2
	}
	if len(allFindings) > 0 {
		return 1
	}
	return 0
}

func lintDirectory(root string) ([]rules.Finding, []string) {
	var findings []rules.Finding
	var errors []string

	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			errors = append(errors, inputError(runtime.GOOS, path, err))
			return nil
		}
		if info.IsDir() {
			return nil
		}
		if isStarlarkFile(info.Name()) {
			f, err := rules.LintFile(path)
			if err != nil {
				errors = append(errors, inputError(runtime.GOOS, path, err))
			} else {
				findings = append(findings, f...)
			}
		}
		return nil
	})
	if err != nil {
		errors = append(errors, inputError(runtime.GOOS, root, err))
	}

	return findings, errors
}

func isStarlarkFile(name string) bool {
	switch {
	case filepath.Ext(name) == ".star":
		return true
	case filepath.Ext(name) == ".bzl":
		return true
	case name == "BUILD" || name == "BUILD.bazel":
		return true
	case name == "WORKSPACE" || name == "WORKSPACE.bazel":
		return true
	default:
		return false
	}
}

func countUniqueFiles(findings []rules.Finding) int {
	files := make(map[string]bool)
	for _, f := range findings {
		files[f.File] = true
	}
	return len(files)
}

func printRules(stdout io.Writer) {
	_, _ = fmt.Fprintln(stdout, "Available lint rules:")
	_, _ = fmt.Fprintln(stdout)
	for _, rule := range rules.AllRules {
		_, _ = fmt.Fprintf(stdout, "  %-20s %s\n", rule.Name, rule.Description)
	}
}

func printTextOutput(stdout io.Writer, findings []rules.Finding, errors []string) {
	if len(findings) == 0 && len(errors) == 0 {
		_, _ = fmt.Fprintln(stdout, "No issues found")
		return
	}

	// Print findings
	for _, f := range findings {
		_, _ = fmt.Fprintf(stdout, "%s:%d:%d: %s: %s\n", f.File, f.Line, f.Column, f.Rule, f.Message)
	}

	// Print errors
	if len(errors) > 0 {
		_, _ = fmt.Fprintln(stdout)
		_, _ = fmt.Fprintln(stdout, "Errors:")
		for _, e := range errors {
			_, _ = fmt.Fprintf(stdout, "  %s\n", e)
		}
	}

	// Print summary
	_, _ = fmt.Fprintln(stdout)
	_, _ = fmt.Fprintf(stdout, "Found %d issue(s) in %d file(s)", len(findings), countUniqueFiles(findings))
	if len(errors) > 0 {
		_, _ = fmt.Fprintf(stdout, "; %d error(s)", len(errors))
	}
	_, _ = fmt.Fprintln(stdout)
}

func inputError(goos, filename string, err error) string {
	message := fmt.Sprintf("%s: %v", filename, err)
	// WASI guest paths use slashes on every host.
	guest := path.Clean(filename)
	if goos == "wasip1" && (guest == "/workspace" || strings.HasPrefix(guest, "/workspace/")) && errors.Is(err, syscall.EBADF) {
		message += ". The workspace may be unavailable. Pass --wasi-workspace <trusted-directory> to sky plugin run"
	}
	return message
}
