// Command formatdiff is a differential test that compares skyfmt against the
// real buildifier binary on a corpus of Bazel files.
//
// For every corpus file it runs skyfmt with -engine=buildtools and
// -engine=cst, runs a pinned buildifier with the matching --type, and
// compares the outputs byte for byte. A mismatch must be listed in the
// allowlist with a reason, an issue and the SHA-256 of the engine's actual
// output, so a known difference cannot silently turn into a different (or
// empty) one. An allowlist entry whose pair now matches is stale and also
// fails, so the list stays honest. Run with -update to re-pin the hashes
// after inspecting the new output.
//
// Corpus layout: <corpus>/<dialect>/<type>/<file>, where <type> is one of
// build, bzl, module or workspace. The directory, not the file name, picks
// the file type, and the type is passed explicitly to both tools.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/albertocavalcante/sky/internal/diffutil"
)

const (
	oracleName   = "buildifier"
	exitMismatch = 1
	exitUsage    = 2
)

// commandTimeout bounds every tool invocation; a variable so tests can shorten it.
var commandTimeout = 60 * time.Second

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

// totalTimeout bounds the whole run; commandTimeout bounds one tool call.
// Both are variables so tests can shorten them.
var totalTimeout = 10 * time.Minute

// errTimeout marks a tool call that hit a deadline. It aborts the whole run:
// a hung tool would otherwise cost one timeout per remaining file.
var errTimeout = errors.New("timed out")

// sha256Ref matches a hex SHA-256 digest.
var sha256Ref = regexp.MustCompile(`^[0-9a-f]{64}$`)

// issueRef matches a comma-separated list of issue numbers such as "#148, #152".
var issueRef = regexp.MustCompile(`^#[0-9]+(, #[0-9]+)*$`)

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
	Issue  string `json:"issue"`
	// OutputSHA256 pins the engine's actual output for this file. The entry
	// only covers that exact output; any other output fails the run.
	OutputSHA256 string `json:"output_sha256"`
}

// Result is the comparison of one engine against the oracle on one file.
type Result struct {
	File   string
	Engine string
	Status Status
	// Detail is a unified diff for statusDiff and the error text for statusError.
	Detail string
	// Hash is the SHA-256 of the engine output for statusDiff.
	Hash string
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
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("parsing %s: unexpected data after the JSON array", path)
	}
	seen := map[string]bool{}
	for i, e := range entries {
		switch {
		case e.File == "" || e.Engine == "" || strings.TrimSpace(e.Reason) == "":
			return nil, fmt.Errorf("%s: entry %d needs file, engine and reason", path, i)
		case !issueRef.MatchString(e.Issue):
			return nil, fmt.Errorf("%s: entry %d (%s): issue %q is required and must look like \"#123\" or \"#12, #34\"", path, i, e.File, e.Issue)
		case !sha256Ref.MatchString(e.OutputSHA256):
			return nil, fmt.Errorf("%s: entry %d (%s): output_sha256 is required (run `just formatdiff-update` after inspecting the output)", path, i, e.File)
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

// evaluate decides which results fail the run. An error always fails. A
// differing pair fails unless it is allowlisted. An allowlisted pair that matches, or that has no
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
		entry, ok := allowed[r.key()]
		switch {
		case r.Status == statusError:
			// A crash, timeout or non-zero exit is never an "intentional
			// difference": the allowlist only covers differing output.
			msg := "unexpected error (a tool failed; the allowlist cannot cover errors)"
			if ok {
				msg = "allowlisted pair now errors instead of differing: " + r.Detail
			}
			problems = append(problems, Problem{r.File, r.Engine, msg})
		case r.Status != statusMatch && !ok:
			problems = append(problems, Problem{r.File, r.Engine, "unexpected " + string(r.Status) + " (fix skyfmt or add an allowlist entry with a reason)"})
		case r.Status == statusDiff && ok && r.Hash != entry.OutputSHA256:
			problems = append(problems, Problem{r.File, r.Engine, fmt.Sprintf(
				"allowlisted output changed (sha256 %s, pinned %s): inspect the diff above, then re-pin with `just formatdiff-update` and re-check the issue reference deliberately",
				r.Hash, entry.OutputSHA256)})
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

// run executes a tool with src on stdin and returns stdout. It fails with
// errTimeout when the call or the whole run exceeds its deadline.
func run(ctx context.Context, bin string, args []string, src []byte) ([]byte, error) {
	callCtx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(callCtx, bin, args...)
	configureProcessGroup(cmd)
	cmd.WaitDelay = 5 * time.Second // do not hang on grandchildren holding the pipes
	cmd.Stdin = bytes.NewReader(src)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		switch {
		case ctx.Err() != nil:
			err = fmt.Errorf("%w: total deadline of %s exceeded", errTimeout, totalTimeout)
		case callCtx.Err() == context.DeadlineExceeded:
			err = fmt.Errorf("%w after %s", errTimeout, commandTimeout)
		}
		return nil, fmt.Errorf("%s %s: %w: %s", filepath.Base(bin), strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

func unifiedDiff(file, engine string, want, got []byte) string {
	return diffutil.Unified(file+" [buildifier]", file+" [skyfmt "+engine+"]", want, got)
}

// compareAll runs every engine against the oracle for every file. A
// timeout aborts the run and names the file and tool that hung.
func compareAll(ctx context.Context, files []corpusFile, skyfmt, buildifier string) ([]Result, error) {
	var results []Result
	for _, f := range files {
		oracleArgs := []string{"--type=" + f.typ, "--lint=off"}
		want, err := run(ctx, buildifier, oracleArgs, f.data)
		if err != nil {
			// The oracle must accept every corpus file; this is a corpus bug.
			return nil, fmt.Errorf("oracle rejected %s: %w", f.rel, err)
		}
		for _, engine := range engines {
			got, err := run(ctx, skyfmt, []string{"-engine=" + engine, "-type=" + f.typ}, f.data)
			if errors.Is(err, errTimeout) {
				return nil, fmt.Errorf("aborting: %s [%s]: %w", f.rel, engine, err)
			}
			r := Result{File: f.rel, Engine: engine}
			switch {
			case err != nil:
				r.Status, r.Detail = statusError, err.Error()
			case bytes.Equal(want, got):
				r.Status = statusMatch
			case len(got) == 0:
				r.Status, r.Detail = statusError, "engine produced empty output for a non-empty oracle result"
			default:
				// The output must still be valid input for the oracle's parser.
				if _, perr := run(ctx, buildifier, oracleArgs, got); perr != nil {
					if errors.Is(perr, errTimeout) {
						return nil, fmt.Errorf("aborting: %s [%s] re-parse: %w", f.rel, engine, perr)
					}
					r.Status, r.Detail = statusError, "engine output does not re-parse: "+perr.Error()
					break
				}
				sum := sha256.Sum256(got)
				r.Status, r.Hash = statusDiff, hex.EncodeToString(sum[:])
				r.Detail = unifiedDiff(f.rel, engine, want, got)
			}
			results = append(results, r)
		}
	}
	return results, nil
}

// updateHashes re-pins output_sha256 for every allowlisted pair whose output
// still differs from the oracle, and writes the allowlist back. It never adds,
// removes or re-justifies entries. It returns the number of changed hashes.
func updateHashes(path string, allow []AllowEntry, results []Result) (int, error) {
	byKey := map[string]Result{}
	for _, r := range results {
		byKey[r.key()] = r
	}
	changed := 0
	for i, e := range allow {
		r, ok := byKey[e.File+"\x00"+e.Engine]
		if ok && r.Status == statusDiff && r.Hash != e.OutputSHA256 {
			allow[i].OutputSHA256 = r.Hash
			changed++
		}
	}
	if changed == 0 {
		return 0, nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(allow); err != nil {
		return 0, err
	}
	return changed, os.WriteFile(path, buf.Bytes(), 0o644)
}

// printer writes formatted text and remembers the first write error, so the
// report code does not have to check every call.
type printer struct {
	w   io.Writer
	err error
}

func (p *printer) printf(format string, args ...any) {
	if p.err == nil {
		_, p.err = fmt.Fprintf(p.w, format, args...)
	}
}

func report(w io.Writer, files []corpusFile, results []Result, allow []AllowEntry, problems []Problem) error {
	allowed := map[string]bool{}
	for _, e := range allow {
		allowed[e.File+"\x00"+e.Engine] = true
	}
	// covered reports whether a result is an allowlisted difference; errors
	// are never covered.
	covered := func(r Result) bool { return r.Status == statusDiff && allowed[r.key()] }
	byKey := map[string]Result{}
	for _, r := range results {
		byKey[r.key()] = r
	}

	var rows, table strings.Builder
	fmt.Fprintf(&rows, "FILE\t%s\t%s\n", strings.ToUpper(engines[0]), strings.ToUpper(engines[1]))
	for _, f := range files {
		rows.WriteString(f.rel)
		for _, e := range engines {
			r := byKey[f.rel+"\x00"+e]
			cell := string(r.Status)
			if r.Status != statusMatch && covered(r) {
				cell += " (allowed)"
			}
			rows.WriteString("\t" + cell)
		}
		rows.WriteString("\n")
	}
	tw := tabwriter.NewWriter(&table, 0, 4, 2, ' ', 0)
	if _, err := io.WriteString(tw, rows.String()); err != nil {
		return err
	}
	if err := tw.Flush(); err != nil {
		return err
	}

	p := &printer{w: w}
	p.printf("%s\n", table.String())
	for _, e := range engines {
		var match, allowedN, unexpected int
		for _, r := range results {
			if r.Engine != e {
				continue
			}
			switch {
			case r.Status == statusMatch:
				match++
			case covered(r):
				allowedN++
			default:
				unexpected++
			}
		}
		p.printf("engine %-10s %d files: %d match, %d allowed mismatch, %d unexpected\n",
			e, match+allowedN+unexpected, match, allowedN, unexpected)
	}

	failing := map[string]bool{}
	for _, pr := range problems {
		failing[pr.File+"\x00"+pr.Engine] = true
	}
	for _, r := range results {
		if r.Status != statusMatch && failing[r.key()] {
			p.printf("\n--- %s [%s]: %s\n%s", r.File, r.Engine, r.Status, r.Detail)
			if !strings.HasSuffix(r.Detail, "\n") {
				p.printf("\n")
			}
		}
	}
	if len(problems) > 0 {
		p.printf("\nFAIL:\n")
		for _, pr := range problems {
			p.printf("  %s [%s]: %s\n", pr.File, pr.Engine, pr.Message)
		}
	} else {
		p.printf("\nOK: every mismatch is allowlisted and every allowlist entry is still needed\n")
	}
	return p.err
}

func main() { os.Exit(realMain(os.Args[1:], os.Stdout, os.Stderr)) }

// fail reports a harness error (as opposed to a comparison failure) and
// returns the usage exit status.
func fail(stderr io.Writer, format string, args ...any) int {
	// Nothing useful can be done if stderr itself is unwritable.
	_, _ = fmt.Fprintf(stderr, "formatdiff: "+format+"\n", args...)
	return exitUsage
}

func realMain(args []string, stdout, stderr io.Writer) int {
	var skyfmt, buildifier, corpus, allowPath string
	var update bool
	fset := flag.NewFlagSet("formatdiff", flag.ContinueOnError)
	fset.SetOutput(stderr)
	fset.StringVar(&skyfmt, "skyfmt", "", "path to a built skyfmt binary")
	fset.StringVar(&buildifier, "buildifier", "", "path to the pinned buildifier binary")
	fset.StringVar(&corpus, "corpus", "internal/starlark/formatter/testdata/corpus", "corpus root")
	fset.StringVar(&allowPath, "allowlist", "", "allowlist JSON (default <corpus>/allowlist.json)")
	fset.BoolVar(&update, "update", false, "re-pin output_sha256 of allowlisted differences (inspect the diffs first)")
	fset.DurationVar(&totalTimeout, "timeout", totalTimeout, "deadline for the whole run")
	if err := fset.Parse(args); err != nil {
		return exitUsage
	}
	if skyfmt == "" || buildifier == "" {
		return fail(stderr, "-skyfmt and -buildifier are required")
	}
	if allowPath == "" {
		allowPath = filepath.Join(corpus, "allowlist.json")
	}
	allow, err := loadAllowlist(allowPath)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	files, err := loadCorpus(corpus)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	if len(files) == 0 {
		return fail(stderr, "no corpus files under %s", corpus)
	}
	ctx, cancel := context.WithTimeout(context.Background(), totalTimeout)
	defer cancel()
	results, err := compareAll(ctx, files, skyfmt, buildifier)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	if update {
		n, err := updateHashes(allowPath, allow, results)
		if err != nil {
			return fail(stderr, "updating %s: %v", allowPath, err)
		}
		if _, err := fmt.Fprintf(stderr, "formatdiff: re-pinned %d allowlist hash(es) in %s\n", n, allowPath); err != nil {
			return exitUsage
		}
	}
	problems := evaluate(results, allow)
	if err := report(stdout, files, results, allow, problems); err != nil {
		return fail(stderr, "writing report: %v", err)
	}
	if len(problems) > 0 {
		return exitMismatch
	}
	return 0
}
