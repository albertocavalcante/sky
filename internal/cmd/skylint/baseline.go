package skylint

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/albertocavalcante/sky/internal/atomicfile"
	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

// A baseline is the findings that each rule had in each file. A run with it
// fails a rule in a file only when there are more, so a rule can be turned on
// before the findings that exist are fixed. Each finding is kept as a hash of
// its source lines, which only says what to show when there are more.
const baselineVersion = 1

type baselineKey struct{ file, rule string }

type baselineEntry struct {
	File string   `json:"file"`
	Rule string   `json:"rule"`
	Seen []string `json:"seen"` // one hash for each finding
}

type baseline struct {
	dir   string            // of the baseline file, without symbolic links
	dirs  map[string]string // the directory of a file to it without symbolic links
	names map[string]string
	seen  map[baselineKey][]string
}

// openBaseline reads path. A run that writes it may find none.
func openBaseline(path string, writing bool) (*baseline, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(absolute))
	if err != nil {
		return nil, err
	}
	b := &baseline{
		dir:   dir,
		dirs:  map[string]string{},
		names: map[string]string{},
		seen:  map[baselineKey][]string{},
	}
	data, err := filekind.ReadRegularFile(path)
	if writing && errors.Is(err, fs.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return nil, err
	}
	if err := b.parse(data); err != nil {
		return nil, fmt.Errorf("%s is not a baseline that skylint wrote: %w", path, err)
	}
	return b, nil
}

// parse takes nothing that a bad merge or edit could turn into more allowance.
func (b *baseline) parse(data []byte) error {
	var file struct {
		Version  int             `json:"version"`
		Findings []baselineEntry `json:"findings"`
	}
	if err := oneOfEachKey(data); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&file); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return errors.New("there is text after it")
	}
	if file.Version != baselineVersion {
		return fmt.Errorf("this skylint reads baseline version %d, not %d", baselineVersion, file.Version)
	}
	for _, entry := range file.Findings {
		key := baselineKey{entry.File, entry.Rule}
		if _, twice := b.seen[key]; twice {
			return fmt.Errorf("%s has two entries for %s; keep one", entry.File, entry.Rule)
		}
		if !filepath.IsLocal(entry.File) || entry.Rule == "" || len(entry.Seen) == 0 {
			return fmt.Errorf("the entry of %q for %q is incomplete", entry.File, entry.Rule)
		}
		for _, hash := range entry.Seen {
			if decoded, err := hex.DecodeString(hash); err != nil || len(decoded) != fingerprintBytes {
				return fmt.Errorf("%q is not the hash of a finding", hash)
			}
		}
		b.seen[key] = entry.Seen
	}
	return nil
}

// oneOfEachKey rejects a key that a baseline does not have, and an object with
// a key twice. encoding/json takes the last of two, also when they differ in
// letter case, so a bad merge could replace a list of findings by a longer one
// without a word.
func oneOfEachKey(data []byte) error {
	type open struct {
		keys  map[string]bool // nil for an array
		isKey bool            // whether the next string is a key
	}
	var stack []*open
	decoder := json.NewDecoder(bytes.NewReader(data))
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		var in *open
		if len(stack) > 0 {
			in = stack[len(stack)-1]
		}
		if key, ok := token.(string); ok && in != nil && in.isKey {
			switch key {
			case "version", "findings", "file", "rule", "seen":
			default:
				return fmt.Errorf("unknown key %q", key)
			}
			if in.keys[key] {
				return fmt.Errorf("an object has %q twice", key)
			}
			in.keys[key] = true
			in.isKey = false
			continue
		}
		switch token {
		case json.Delim('{'):
			stack = append(stack, &open{keys: map[string]bool{}, isKey: true})
			continue
		case json.Delim('['):
			stack = append(stack, &open{})
			continue
		case json.Delim('}'), json.Delim(']'):
			stack = stack[:len(stack)-1]
		}
		// A value ended, so an object has a key next.
		if len(stack) > 0 && stack[len(stack)-1].keys != nil {
			stack[len(stack)-1].isKey = true
		}
	}
}

// name is how the baseline names the file at path: relative to its directory.
func (b *baseline) name(path string) (string, error) {
	if name, ok := b.names[path]; ok {
		return name, nil
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	// Resolving links costs more than linting a small file, so once for each
	// directory.
	dir, ok := b.dirs[filepath.Dir(absolute)]
	if !ok {
		if dir, err = filepath.EvalSymlinks(filepath.Dir(absolute)); err != nil {
			return "", err
		}
		b.dirs[filepath.Dir(absolute)] = dir
	}
	name, err := filepath.Rel(b.dir, filepath.Join(dir, filepath.Base(absolute)))
	if err != nil || !filepath.IsLocal(name) {
		return "", fmt.Errorf("%s is outside the directory of the baseline, %s", path, b.dir)
	}
	b.names[path] = filepath.ToSlash(name)
	return b.names[path], nil
}

// run is what a run found, and what it can speak about.
type run struct {
	found      map[baselineKey][]string // hashes, in the order of the findings
	paths      map[string][]string      // baseline name to spellings in sorted order
	incomplete map[string]bool          // any spelling failed, so do not tighten
	failed     map[string]bool          // by spelling
	rules      map[string]*linter.Rule
	class      map[string]classifier.Classification
}

// pathFor picks an applicable spelling for each rule. A directory alias can
// match a different path pattern or even select a different dialect.
func (r run) pathFor(key baselineKey) string {
	rule := r.rules[key.rule]
	if rule == nil {
		return ""
	}
	var fallback string
	for _, path := range r.paths[key.file] {
		if !linter.Applies(rule, r.class[path], path) {
			continue
		}
		if !r.failed[path] {
			return path
		}
		if fallback == "" {
			fallback = path
		}
	}
	return fallback
}

func (r run) looked(key baselineKey) bool {
	return !r.incomplete[key.file] && r.pathFor(key) != ""
}

// read collects the run, counting each file once per rule even when the
// command included a link to its directory as well as the directory itself.
func (b *baseline) read(result *linter.Result, rules []*linter.Rule) (run, error) {
	r := run{
		found:      map[baselineKey][]string{},
		paths:      map[string][]string{},
		incomplete: map[string]bool{},
		failed:     map[string]bool{},
		rules:      map[string]*linter.Rule{},
		class:      result.Dialects,
	}
	for _, rule := range rules {
		r.rules[rule.Name] = rule
	}
	fatal := map[string]bool{}
	for _, failure := range result.Errors {
		r.failed[failure.Path] = true
		if !linter.IsCheckFailure(failure.Err) {
			fatal[failure.Path] = true
		}
	}
	for _, path := range slices.Sorted(maps.Keys(result.Dialects)) {
		if fatal[path] {
			continue
		}
		name, err := b.name(path)
		if err != nil {
			return r, err
		}
		r.paths[name] = append(r.paths[name], path)
		if r.failed[path] {
			r.incomplete[name] = true
		}
	}
	selected := map[baselineKey]string{}
	lines := map[string][]string{} // of each file, split once
	kept := result.Findings[:0]
	for _, f := range result.Findings {
		name, err := b.name(f.FilePath)
		if err != nil {
			return r, err
		}
		key := baselineKey{name, f.Rule}
		if len(r.paths[name]) > 1 {
			path, ok := selected[key]
			if !ok {
				path = r.pathFor(key)
				selected[key] = path
			}
			if path != "" && path != f.FilePath {
				continue
			}
		}
		if _, ok := lines[f.FilePath]; !ok {
			lines[f.FilePath] = strings.Split(string(result.Sources[f.FilePath]), "\n")
		}
		r.found[key] = append(r.found[key], fingerprint(lines[f.FilePath], f))
		kept = append(kept, f)
	}
	result.Findings = kept
	return r, nil
}

const fingerprintBytes = 6

// fingerprint is a hash of the lines of a finding, without their indentation.
func fingerprint(lines []string, f linter.Finding) string {
	first := min(max(f.Line, 1), len(lines))
	last := min(max(f.EndLine, first), len(lines))
	hash := sha256.New()
	for _, line := range lines[first-1 : last] {
		hash.Write([]byte(strings.TrimSpace(line) + "\n"))
	}
	return hex.EncodeToString(hash.Sum(nil)[:fingerprintBytes])
}

// unseen marks the findings that the baseline does not have: at least as many
// as there are more findings than it has. Of findings on equal lines, the first
// are taken as the old ones.
func unseen(found, seen []string) []bool {
	left := map[string]int{}
	for _, hash := range seen {
		left[hash]++
	}
	marked := make([]bool, len(found))
	for i, hash := range found {
		if left[hash] > 0 {
			left[hash]--
		} else {
			marked[i] = true
		}
	}
	return marked
}

// apply takes the findings that the baseline allows out of the result.
func (b *baseline) apply(stderr io.Writer, result *linter.Result, rules []*linter.Rule) error {
	r, err := b.read(result, rules)
	if err != nil {
		return err
	}

	show := map[baselineKey][]bool{}
	for key, hashes := range r.found {
		if len(hashes) > len(b.seen[key]) {
			show[key] = unseen(hashes, b.seen[key])
		}
	}

	hidden, shrunk := 0, 0
	next := map[baselineKey]int{}
	grown := map[baselineKey]string{} // to the path as linted
	kept := result.Findings[:0]
	for _, f := range result.Findings {
		name, err := b.name(f.FilePath)
		if err != nil {
			return err
		}
		key := baselineKey{name, f.Rule}
		i := next[key]
		next[key]++
		if marked := show[key]; marked == nil || !marked[i] {
			hidden++
			continue
		}
		if len(b.seen[key]) > 0 {
			grown[key] = f.FilePath
		}
		kept = append(kept, f)
	}
	result.Findings = kept

	for key, seen := range b.seen {
		if r.looked(key) && len(r.found[key]) < len(seen) {
			shrunk += len(seen) - len(r.found[key])
		}
	}

	for _, key := range sortedKeys(grown) {
		cli.Writef(stderr, "skylint: note: %s: %s: %d finding(s), %d in the baseline; those shown are new or changed\n", grown[key], key.rule, len(r.found[key]), len(b.seen[key]))
	}
	if hidden > 0 {
		cli.Writef(stderr, "skylint: note: %d finding(s) are in the baseline and not shown\n", hidden)
	}
	if shrunk > 0 {
		cli.Writef(stderr, "skylint: note: the baseline can be tightened by %d finding(s); write it again with --write-baseline\n", shrunk)
	}
	return nil
}

// write records the findings of the run in path. What the run did not look at
// stays as it was, unless its file is gone.
func (b *baseline) write(path string, stderr io.Writer, result *linter.Result, rules []*linter.Rule) error {
	r, err := b.read(result, rules)
	if err != nil {
		return err
	}
	next := map[baselineKey][]string{}
	for key, seen := range b.seen {
		if r.looked(key) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(b.dir, filepath.FromSlash(key.file))); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		next[key] = seen
	}
	for key, hashes := range r.found {
		next[key] = hashes
	}
	added, removed, total := 0, 0, 0
	for key, hashes := range next {
		slices.Sort(hashes)
		added += max(0, len(hashes)-len(b.seen[key]))
		total += len(hashes)
	}
	for key, seen := range b.seen {
		removed += max(0, len(seen)-len(next[key]))
	}
	// One entry on each line, so that two changes to it merge.
	var out strings.Builder
	out.WriteString("{\n  \"version\": " + strconv.Itoa(baselineVersion) + ",\n  \"findings\": [")
	for i, key := range sortedKeys(next) {
		line, err := json.Marshal(baselineEntry{key.file, key.rule, next[key]})
		if err != nil {
			return err
		}
		if i > 0 {
			out.WriteByte(',')
		}
		out.WriteString("\n    " + string(line))
	}
	out.WriteString("\n  ]\n}\n")
	if err := atomicfile.Replace(path, []byte(out.String()), 0o644); err != nil {
		return err
	}
	cli.Writef(stderr, "skylint: %s has %d finding(s): %d added, %d removed\n", path, total, added, removed)
	return nil
}

func sortedKeys[V any](m map[baselineKey]V) []baselineKey {
	keys := make([]baselineKey, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b baselineKey) int {
		return cmp.Or(strings.Compare(a.file, b.file), strings.Compare(a.rule, b.rule))
	})
	return keys
}

// ranRules are the rules that looked at files: a check whose code did not run
// is registered, but says nothing.
func ranRules(registry *linter.Registry, config *linter.Config, plugins bool) ([]*linter.Rule, error) {
	enabled, err := registry.EnabledRules()
	if err != nil {
		return nil, err
	}
	var ran []*linter.Rule
	for _, rule := range enabled {
		unrun := !plugins && slices.ContainsFunc(config.Checks, func(c linter.Check) bool { return c.ID == rule.Name })
		if !unrun {
			ran = append(ran, rule)
		}
	}
	return ran, nil
}
