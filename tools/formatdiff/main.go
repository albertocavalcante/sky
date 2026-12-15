// Command formatdiff is a differential test that compares skyfmt against the
// real buildifier binary on a corpus of Bazel files.
//
// For every corpus file it runs skyfmt with -engine=buildtools and
// -engine=cst, runs a pinned buildifier with the matching --type, and
// compares the outputs byte for byte. A mismatch must be listed in the
// allowlist with a reason; an allowlist entry whose pair now matches is
// stale and also fails, so the list stays honest.
//
// Corpus layout: <corpus>/<dialect>/<type>/<file>, where <type> is one of
// build, bzl, module or workspace. The directory, not the file name, picks
// the file type, and the type is passed explicitly to both tools.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/pmezard/go-difflib/difflib"
)

const (
	oracleName     = "buildifier"
	commandTimeout = 60 * time.Second
	exitMismatch   = 1
	exitUsage      = 2
)

// engines are the skyfmt engines compared against the oracle.
var engines = []string{"buildtools", "cst"}

// fileTypes maps a corpus type directory to the --type value understood by
// both skyfmt and buildifier.
var fileTypes = map[string]string{
	"build":     "build",
	"bzl":       "bzl",
	"module":    "module",
	"workspace": "workspace",
}

// Status is the outcome of one (file, engine) pair.
type Status string

const (
	statusMatch Status = "match"
	statusDiff  Status = "diff"
	statusError Status = "error"
)

// AllowEntry is one intentional difference.
type AllowEntry struct {
	File   string `json:"file"`
	Engine string `json:"engine"`
	Oracle string `json:"oracle"`
	Reason string `json:"reason"`
	Issue  string `json:"issue,omitempty"`
}

// Result is the comparison of one engine against the oracle on one file.
type Result struct {
	File   string
	Engine string
	Status Status
	// Detail is a unified diff for statusDiff and the error text for statusError.
	Detail string
}

func (r Result) key() string { return r.File + "\x00" + r.Engine }

// Problem is a reason the run fails.
type Problem struct {
	File, Engine, Message string
}

// loadAllowlist reads and validates the allowlist.
func loadAllowlist(path string) ([]AllowEntry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var entries []AllowEntry
	if err := dec.Decode(&entries); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	seen := map[string]bool{}
	for i, e := range entries {
		switch {
		case e.File == "" || e.Engine == "" || strings.TrimSpace(e.Reason) == "":
			return nil, fmt.Errorf("%s: entry %d needs file, engine and reason", path, i)
		case e.Oracle != oracleName:
			return nil, fmt.Errorf("%s: entry %d (%s): oracle must be %q", path, i, e.File, oracleName)
		case !isEngine(e.Engine):
			return nil, fmt.Errorf("%s: entry %d (%s): unknown engine %q", path, i, e.File, e.Engine)
		}
		k := e.File + "\x00" + e.Engine
		if seen[k] {
			return nil, fmt.Errorf("%s: duplicate entry for %s [%s]", path, e.File, e.Engine)
		}
		seen[k] = true
	}
	return entries, nil
}

func isEngine(name string) bool {
	for _, e := range engines {
		if e == name {
			return true
		}
	}
	return false
}

// evaluate decides which results fail the run. A non-matching pair fails
// unless it is allowlisted. An allowlisted pair that matches, or that has no
// corpus file, is stale and fails.
func evaluate(results []Result, allow []AllowEntry) []Problem {
	allowed := map[string]AllowEntry{}
	for _, e := range allow {
		allowed[e.File+"\x00"+e.Engine] = e
	}
	var problems []Problem
	present := map[string]bool{}
	for _, r := range results {
		present[r.key()] = true
		_, ok := allowed[r.key()]
		switch {
		case r.Status != statusMatch && !ok:
			problems = append(problems, Problem{r.File, r.Engine, "unexpected " + string(r.Status) + " (fix skyfmt or add an allowlist entry with a reason)"})
		case r.Status == statusMatch && ok:
			problems = append(problems, Problem{r.File, r.Engine, "stale allowlist entry: outputs now match (remove it)"})
		}
	}
	for _, e := range allow {
		if !present[e.File+"\x00"+e.Engine] {
			problems = append(problems, Problem{e.File, e.Engine, "stale allowlist entry: no such corpus file"})
		}
	}
	sort.Slice(problems, func(i, j int) bool {
		a, b := problems[i], problems[j]
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Engine < b.Engine
	})
	return problems
}

// corpusFile is one input with its type.
type corpusFile struct {
	rel  string // slash-separated path relative to the corpus root
	typ  string
	data []byte
}

func loadCorpus(root string) ([]corpusFile, error) {
	var files []corpusFile
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(path) == ".json" {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		parts := strings.Split(rel, "/")
		if len(parts) != 3 {
			return fmt.Errorf("corpus file %s must be <dialect>/<type>/<file>", rel)
		}
		typ, ok := fileTypes[parts[1]]
		if !ok {
			return fmt.Errorf("corpus file %s: unknown type directory %q", rel, parts[1])
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files = append(files, corpusFile{rel: rel, typ: typ, data: data})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })
	return files, nil
}

// run executes a tool with src on stdin and returns stdout.
func run(bin string, args []string, src []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = bytes.NewReader(src)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s %s: %w: %s", filepath.Base(bin), strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

func unifiedDiff(file, engine string, want, got []byte) string {
	text, err := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{
		A:        difflib.SplitLines(string(want)),
		B:        difflib.SplitLines(string(got)),
		FromFile: file + " [buildifier]",
		ToFile:   file + " [skyfmt " + engine + "]",
		Context:  3,
	})
	if err != nil {
		return "diff failed: " + err.Error()
	}
	return text
}

// compareAll runs every engine against the oracle for every file.
func compareAll(files []corpusFile, skyfmt, buildifier string) ([]Result, error) {
	var results []Result
	for _, f := range files {
		want, err := run(buildifier, []string{"--type=" + f.typ, "--lint=off"}, f.data)
		if err != nil {
			// The oracle must accept every corpus file; this is a corpus bug.
			return nil, fmt.Errorf("oracle rejected %s: %w", f.rel, err)
		}
		for _, engine := range engines {
			got, err := run(skyfmt, []string{"-engine=" + engine, "-type=" + f.typ}, f.data)
			r := Result{File: f.rel, Engine: engine}
			switch {
			case err != nil:
				r.Status, r.Detail = statusError, err.Error()
			case bytes.Equal(want, got):
				r.Status = statusMatch
			default:
				r.Status, r.Detail = statusDiff, unifiedDiff(f.rel, engine, want, got)
			}
			results = append(results, r)
		}
	}
	return results, nil
}

func report(w io.Writer, files []corpusFile, results []Result, allow []AllowEntry, problems []Problem) {
	allowed := map[string]bool{}
	for _, e := range allow {
		allowed[e.File+"\x00"+e.Engine] = true
	}
	byKey := map[string]Result{}
	for _, r := range results {
		byKey[r.key()] = r
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "FILE\t%s\t%s\n", strings.ToUpper(engines[0]), strings.ToUpper(engines[1]))
	for _, f := range files {
		fmt.Fprint(tw, f.rel)
		for _, e := range engines {
			r := byKey[f.rel+"\x00"+e]
			cell := string(r.Status)
			if r.Status != statusMatch && allowed[r.key()] {
				cell += " (allowed)"
			}
			fmt.Fprintf(tw, "\t%s", cell)
		}
		fmt.Fprintln(tw)
	}
	_ = tw.Flush()

	fmt.Fprintln(w)
	for _, e := range engines {
		var match, allowedN, unexpected int
		for _, r := range results {
			if r.Engine != e {
				continue
			}
			switch {
			case r.Status == statusMatch:
				match++
			case allowed[r.key()]:
				allowedN++
			default:
				unexpected++
			}
		}
		fmt.Fprintf(w, "engine %-10s %d files: %d match, %d allowed mismatch, %d unexpected\n",
			e, match+allowedN+unexpected, match, allowedN, unexpected)
	}

	failing := map[string]bool{}
	for _, p := range problems {
		failing[p.File+"\x00"+p.Engine] = true
	}
	for _, r := range results {
		if r.Status != statusMatch && failing[r.key()] {
			fmt.Fprintf(w, "\n--- %s [%s]: %s\n%s", r.File, r.Engine, r.Status, r.Detail)
			if !strings.HasSuffix(r.Detail, "\n") {
				fmt.Fprintln(w)
			}
		}
	}
	if len(problems) > 0 {
		fmt.Fprintln(w, "\nFAIL:")
		for _, p := range problems {
			fmt.Fprintf(w, "  %s [%s]: %s\n", p.File, p.Engine, p.Message)
		}
	} else {
		fmt.Fprintln(w, "\nOK: every mismatch is allowlisted and every allowlist entry is still needed")
	}
}

func main() { os.Exit(realMain(os.Args[1:], os.Stdout, os.Stderr)) }

func realMain(args []string, stdout, stderr io.Writer) int {
	var skyfmt, buildifier, corpus, allowPath string
	fset := flag.NewFlagSet("formatdiff", flag.ContinueOnError)
	fset.SetOutput(stderr)
	fset.StringVar(&skyfmt, "skyfmt", "", "path to a built skyfmt binary")
	fset.StringVar(&buildifier, "buildifier", "", "path to the pinned buildifier binary")
	fset.StringVar(&corpus, "corpus", "internal/starlark/formatter/testdata/corpus", "corpus root")
	fset.StringVar(&allowPath, "allowlist", "", "allowlist JSON (default <corpus>/allowlist.json)")
	if err := fset.Parse(args); err != nil {
		return exitUsage
	}
	if skyfmt == "" || buildifier == "" {
		fmt.Fprintln(stderr, "formatdiff: -skyfmt and -buildifier are required")
		return exitUsage
	}
	if allowPath == "" {
		allowPath = filepath.Join(corpus, "allowlist.json")
	}
	allow, err := loadAllowlist(allowPath)
	if err != nil {
		fmt.Fprintf(stderr, "formatdiff: %v\n", err)
		return exitUsage
	}
	files, err := loadCorpus(corpus)
	if err != nil {
		fmt.Fprintf(stderr, "formatdiff: %v\n", err)
		return exitUsage
	}
	if len(files) == 0 {
		fmt.Fprintf(stderr, "formatdiff: no corpus files under %s\n", corpus)
		return exitUsage
	}
	results, err := compareAll(files, skyfmt, buildifier)
	if err != nil {
		fmt.Fprintf(stderr, "formatdiff: %v\n", err)
		return exitUsage
	}
	problems := evaluate(results, allow)
	report(stdout, files, results, allow, problems)
	if len(problems) > 0 {
		return exitMismatch
	}
	return 0
}
