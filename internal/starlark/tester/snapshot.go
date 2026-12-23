package tester

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/albertocavalcante/sky/internal/atomicfile"
	"github.com/albertocavalcante/sky/internal/diffutil"
	"github.com/albertocavalcante/sky/internal/repobound"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	"go.starlark.net/syntax"
)

// SnapshotManager handles reading, writing, and comparing snapshots.
type SnapshotManager struct {
	// UpdateMode when true, updates snapshots instead of comparing.
	UpdateMode bool

	// testFile is the current test file being executed.
	testFile string

	// testName is the current test function name.
	testName string

	// updates tracks snapshots that were created or updated.
	updates []string

	// mismatches tracks snapshots that didn't match.
	mismatches []SnapshotMismatch

	// owners remembers which test and snapshot name first resolved to each
	// snapshot file in this run, to detect names that share a file. It is
	// shared by every runner of one run (see Options.SnapshotOwners).
	owners *SnapshotOwners
}

// SnapshotOwners records which snapshot name used each snapshot file during one
// run. Runners are created per test file, but files such as test_pair.star and
// test_pair.bzl share a snapshot directory, so the registry must outlive a
// single runner. It is safe for concurrent use.
type SnapshotOwners struct {
	mu sync.Mutex
	m  map[string]snapshotClaim
}

// NewSnapshotOwners returns an empty registry. Create one per run, not per
// process: a watch-mode rerun after renaming a snapshot must start fresh.
func NewSnapshotOwners() *SnapshotOwners {
	return &SnapshotOwners{m: make(map[string]snapshotClaim)}
}

// snapshotClaim caches identity captured after the most recent operation.
// External changes during a run are outside the ownership registry contract.
type snapshotClaim struct {
	owner snapshotOwner
	info  os.FileInfo
}

// snapshotOwner identifies who used a snapshot file first.
type snapshotOwner struct {
	testFile, testName, name string
}

// SnapshotMismatch records a snapshot comparison failure.
type SnapshotMismatch struct {
	Name     string
	Expected string
	Actual   string
}

// NewSnapshotManager creates a new snapshot manager.
func NewSnapshotManager(updateMode bool) *SnapshotManager {
	return &SnapshotManager{
		UpdateMode: updateMode,
	}
}

// SetContext sets the current test context for snapshot operations.
func (sm *SnapshotManager) SetContext(testFile, testName string) {
	sm.testFile = testFile
	sm.testName = testName
}

// snapshotDir returns the directory for storing snapshots for the current test file.
func (sm *SnapshotManager) snapshotDir() string {
	// Get the directory of the test file
	dir := filepath.Dir(sm.testFile)
	// Get just the filename without extension
	base := filepath.Base(sm.testFile)
	ext := filepath.Ext(base)
	name := strings.TrimSuffix(base, ext)
	// Snapshots go in __snapshots__/<testfile>/
	return filepath.Join(dir, "__snapshots__", name)
}

// snapshotNameReplacer maps characters that are invalid in file names on common
// operating systems to underscores. It defines the legacy snapshot file name.
var snapshotNameReplacer = strings.NewReplacer(
	"/", "_", "\\", "_", ":", "_", "*", "_", "?", "_", "\"", "_", "<", "_", ">", "_", "|", "_",
)

// snapshotPath returns the full path for a named snapshot.
//
// New baselines use an encoded, length-bounded name. A baseline written before
// that scheme (the raw test name, unbounded) is still found and used: ignoring
// it would make Compare create a fresh baseline and pass a changed value without
// update mode.
func (sm *SnapshotManager) snapshotPath(name string) string {
	safeName := snapshotNameReplacer.Replace(name)
	current := filepath.Join(sm.snapshotDir(), boundSnapshotFileName(encodeFileComponent(sm.testName)+"__"+safeName+".snap"))
	if legacy := sm.legacySnapshotPath(safeName); legacy != "" && legacy != current {
		if info, err := os.Stat(legacy); err == nil && info.Mode().IsRegular() {
			return legacy
		}
	}
	return current
}

// legacySnapshotPath is where a baseline lived before names were encoded. It
// returns "" when the raw test name would resolve outside the snapshot
// directory: encoding exists to prevent that, so such a path is never used.
func (sm *SnapshotManager) legacySnapshotPath(safeName string) string {
	dir := sm.snapshotDir()
	path := filepath.Join(dir, sm.testName+"__"+safeName+".snap")
	if rel, err := filepath.Rel(dir, path); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return path
}

// Compare compares a value against its snapshot.
// Returns nil if they match, or an error describing the mismatch.
// If UpdateMode is true, updates the snapshot instead of comparing.
func (sm *SnapshotManager) Compare(value starlark.Value, name string) error {
	serialized, err := serializeChecked(value)
	if err != nil {
		return fmt.Errorf("cannot snapshot %q: %w", name, err)
	}
	// Keep the ownership claim and disk operation together. The first writer
	// must finish creating the file before another alias can be checked with SameFile.
	if sm.owners == nil {
		sm.owners = NewSnapshotOwners()
	}
	sm.owners.mu.Lock()
	defer sm.owners.mu.Unlock()
	snapPath := sm.snapshotPath(name)
	key, err := canonicalSnapshotPath(snapPath)
	if err != nil {
		return fmt.Errorf("resolve snapshot path %q: %w", snapPath, err)
	}
	linkErr := sm.checkSnapshotFile(key)
	if linkErr != nil {
		linkErr = fmt.Errorf("snapshot %q: refusing to follow %s: %w", name, snapPath, linkErr)
		if !sm.isLinkedWithTest(snapPath, key) {
			return linkErr
		}
	}
	if err := sm.claimPathLocked(snapPath, name, key); err != nil {
		return err
	}
	defer func() {
		claim := sm.owners.m[key]
		claim.info, _ = os.Stat(snapPath)
		sm.owners.m[key] = claim
	}()

	// Check if snapshot exists
	existing, err := os.ReadFile(snapPath)
	if os.IsNotExist(err) {
		// No existing snapshot - create it
		if err := sm.writeSnapshot(snapPath, serialized); err != nil {
			return fmt.Errorf("failed to create snapshot %q: %w", name, err)
		}
		sm.updates = append(sm.updates, name)
		return nil
	} else if err != nil {
		return fmt.Errorf("failed to read snapshot %q: %w", name, err)
	}

	// Compare with existing
	// Snapshot formatting uses LF; normalize Git-converted CRLF line endings.
	// Carriage returns inside values are escaped by the serializer and remain
	// significant characters in the comparison.
	existingStr := strings.ReplaceAll(string(existing), "\r\n", "\n")
	if existingStr == serialized {
		return nil // Match!
	}

	// Mismatch
	if sm.UpdateMode {
		if linkErr != nil {
			return linkErr // readable, see isLinkedWithTest, but never written
		}
		// Update mode - write new snapshot
		if err := sm.writeSnapshot(snapPath, serialized); err != nil {
			return fmt.Errorf("failed to update snapshot %q: %w", name, err)
		}
		sm.updates = append(sm.updates, name)
		return nil
	}

	// Record mismatch
	sm.mismatches = append(sm.mismatches, SnapshotMismatch{
		Name:     name,
		Expected: existingStr,
		Actual:   serialized,
	})

	return fmt.Errorf("snapshot %q does not match:\n%s", name, formatDiff(existingStr, serialized))
}

// claimPathLocked records that name resolves to path and fails if a different
// snapshot name (or test) already used the same file in this run. Distinct
// names such as "a/b" and "a_b" map to one file; without this check they
// overwrite each other and the next plain run fails. The same name twice is
// fine. Nothing is read or written for a rejected name.
//
// Detection only: a file already shared by two names is not repaired.
//
// It expects the owner registry lock; Compare keeps it through IO.
func (sm *SnapshotManager) claimPathLocked(path, name, key string) error {
	me := snapshotOwner{sm.testFile, sm.testName, name}
	claim, ok := sm.owners.m[key]
	if !ok {
		if info, err := os.Stat(key); err == nil {
			for _, other := range sm.owners.m {
				if other.info != nil && os.SameFile(info, other.info) {
					claim, ok = other, true
					break
				}
			}
		}
	}
	if !ok {
		sm.owners.m[key] = snapshotClaim{owner: me}
		return nil
	}
	prev := claim.owner
	if prev == me {
		sm.owners.m[key] = claim
		return nil
	}
	if prev.testFile == me.testFile && prev.testName == me.testName {
		return fmt.Errorf("snapshot names %q and %q map to the same file %s; rename one", prev.name, name, path)
	}
	return fmt.Errorf("snapshot %q of test %q in %s and snapshot %q of test %q in %s map to the same file %s; rename one", prev.name, prev.testName, prev.testFile, name, me.testName, me.testFile, path)
}

// checkSnapshotFile refuses a resolved snapshot path that a symbolic link led out
// of the repository of the test, into .git, or to a file that is no snapshot.
// Links come with a repository, and a snapshot is shown in a diff and replaced
// in update mode.
func (sm *SnapshotManager) checkSnapshotFile(real string) error {
	testDir, err := canonicalSnapshotPath(filepath.Dir(sm.testFile))
	if err != nil {
		return err
	}
	if err := repobound.Around(testDir).Check(real); err != nil {
		return err
	}
	if filepath.Ext(real) != ".snap" {
		return fmt.Errorf("%s is not a .snap file", real)
	}
	return nil
}

// isLinkedWithTest reports whether the test file is itself a link, and real is
// the snapshot next to the file it leads to. Bazel lays out a test like this: it
// links each file to the source tree, in directories outside any repository.
func (sm *SnapshotManager) isLinkedWithTest(snapPath, real string) bool {
	test, err := filepath.EvalSymlinks(sm.testFile)
	if err != nil {
		return false
	}
	if test, err = filepath.Abs(test); err != nil {
		return false
	}
	source := SnapshotManager{testFile: test}
	return filepath.Join(source.snapshotDir(), filepath.Base(snapPath)) == real
}

// canonicalSnapshotPath resolves the longest existing prefix, including parent
// symlinks when a snapshot directory has not been created yet. A dangling
// symlink is an error: the prefix above it says nothing about where it leads.
func canonicalSnapshotPath(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	current := absolute
	var suffix []string
	for {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return resolved, nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		if _, lerr := os.Lstat(current); lerr == nil {
			return "", fmt.Errorf("%s is a dangling symlink: %w", current, err)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", err
		}
		suffix = append(suffix, filepath.Base(current))
		current = parent
	}
}

// writeSnapshot writes a snapshot to disk, creating directories as needed.
func (sm *SnapshotManager) writeSnapshot(path, content string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	return atomicfile.Replace(path, []byte(content), 0o644)
}

// Updates returns the list of snapshots that were created or updated.
func (sm *SnapshotManager) Updates() []string {
	return sm.updates
}

// Mismatches returns the list of snapshot mismatches.
func (sm *SnapshotManager) Mismatches() []SnapshotMismatch {
	return sm.mismatches
}

// SerializeStarlarkValue converts a Starlark value to a deterministic string representation.
// This is used for snapshot comparison.
//
// A value that cannot be serialized (a reference cycle, or nesting deeper than
// maxSnapshotDepth) yields a placeholder describing the problem; Compare reports
// it as an error instead.
func SerializeStarlarkValue(v starlark.Value) string {
	out, err := serializeChecked(v)
	if err != nil {
		return "<unserializable: " + err.Error() + ">"
	}
	return out
}

// maxSnapshotDepth bounds container nesting so that a pathologically deep (not
// cyclic) value cannot exhaust the Go stack, which no Starlark timeout can
// interrupt.
const maxSnapshotDepth = 1000

// serializeChecked serializes v, failing on reference cycles and excessive depth.
func serializeChecked(v starlark.Value) (string, error) {
	s := &serializer{active: make(map[starlark.Value]struct{})}
	out := s.serialize(v, 0)
	if s.err != nil {
		return "", s.err
	}
	return out, nil
}

// serializer tracks the containers on the current path to detect cycles.
type serializer struct {
	active map[starlark.Value]struct{}
	depth  int
	err    error
}

func (s *serializer) serialize(v starlark.Value, indent int) string {
	if s.err != nil {
		return ""
	}
	// depth, not indent: a one-element tuple nests without indenting.
	if s.depth >= maxSnapshotDepth {
		s.err = fmt.Errorf("value is nested deeper than %d levels", maxSnapshotDepth)
		return ""
	}
	s.depth++
	defer func() { s.depth-- }()
	switch v.(type) {
	case *starlark.List, *starlark.Dict, *starlark.Set, *starlarkstruct.Struct:
		if _, ok := s.active[v]; ok {
			s.err = fmt.Errorf("value contains a reference cycle (%s)", v.Type())
			return ""
		}
		s.active[v] = struct{}{}
		defer delete(s.active, v)
	}
	return s.serializeValue(v, indent)
}

func (s *serializer) serializeValue(v starlark.Value, indent int) string {
	ind := strings.Repeat("  ", indent)

	switch val := v.(type) {
	case starlark.NoneType:
		return "None"

	case starlark.Bool:
		if val {
			return "True"
		}
		return "False"

	case starlark.Int:
		return val.String()

	case starlark.Float:
		f := float64(val)
		text := strconv.FormatFloat(f, 'g', -1, 64)
		if !math.IsInf(f, 0) && !math.IsNaN(f) && !strings.ContainsAny(text, ".eE") {
			text += ".0"
		}
		return text

	case starlark.String:
		// Use Go's quoted string format for consistency
		return fmt.Sprintf("%q", string(val))

	case starlark.Bytes:
		return fmt.Sprintf("b%q", string(val))

	case *starlark.List:
		if val.Len() == 0 {
			return "[]"
		}
		var sb strings.Builder
		sb.WriteString("[\n")
		for i := 0; i < val.Len(); i++ {
			sb.WriteString(ind)
			sb.WriteString("  ")
			sb.WriteString(s.serialize(val.Index(i), indent+1))
			sb.WriteString(",\n")
		}
		sb.WriteString(ind)
		sb.WriteString("]")
		return sb.String()

	case starlark.Tuple:
		if val.Len() == 0 {
			return "()"
		}
		if val.Len() == 1 {
			return "(" + s.serialize(val.Index(0), indent) + ",)"
		}
		var sb strings.Builder
		sb.WriteString("(\n")
		for i := 0; i < val.Len(); i++ {
			sb.WriteString(ind)
			sb.WriteString("  ")
			sb.WriteString(s.serialize(val.Index(i), indent+1))
			sb.WriteString(",\n")
		}
		sb.WriteString(ind)
		sb.WriteString(")")
		return sb.String()

	case *starlark.Dict:
		if val.Len() == 0 {
			return "{}"
		}
		// Sort keys for determinism
		keys := val.Keys()
		sortStarlarkValues(keys)

		var sb strings.Builder
		sb.WriteString("{\n")
		for _, k := range keys {
			v, _, _ := val.Get(k)
			sb.WriteString(ind)
			sb.WriteString("  ")
			sb.WriteString(s.serialize(k, indent+1))
			sb.WriteString(": ")
			sb.WriteString(s.serialize(v, indent+1))
			sb.WriteString(",\n")
		}
		sb.WriteString(ind)
		sb.WriteString("}")
		return sb.String()

	case *starlark.Set:
		if val.Len() == 0 {
			return "set()"
		}
		// Convert to sorted list for determinism
		var items []starlark.Value
		iter := val.Iterate()
		defer iter.Done()
		var item starlark.Value
		for iter.Next(&item) {
			items = append(items, item)
		}
		sortStarlarkValues(items)

		var sb strings.Builder
		sb.WriteString("set([\n")
		for _, item := range items {
			sb.WriteString(ind)
			sb.WriteString("  ")
			sb.WriteString(s.serialize(item, indent+1))
			sb.WriteString(",\n")
		}
		sb.WriteString(ind)
		sb.WriteString("])")
		return sb.String()

	case *starlarkstruct.Struct:
		var sb strings.Builder
		sb.WriteString("struct(\n")

		// Get all attribute names
		if an, ok := v.(starlark.HasAttrs); ok {
			fields := an.AttrNames()
			sort.Strings(fields)
			for _, name := range fields {
				attrVal, err := an.Attr(name)
				if err != nil {
					continue
				}
				sb.WriteString(ind)
				sb.WriteString("  ")
				sb.WriteString(name)
				sb.WriteString(" = ")
				sb.WriteString(s.serialize(attrVal, indent+1))
				sb.WriteString(",\n")
			}
		}
		sb.WriteString(ind)
		sb.WriteString(")")
		return sb.String()

	default:
		// For other types, use their string representation
		return fmt.Sprintf("<%s: %s>", v.Type(), v.String())
	}
}

// sortStarlarkValues sorts a slice of Starlark values for deterministic output.
// It uses a stable sorting strategy: first by type, then by canonical comparison
// for comparable types, falling back to string representation.
func sortStarlarkValues(values []starlark.Value) {
	sort.Slice(values, func(i, j int) bool {
		v1, v2 := values[i], values[j]
		t1, t2 := v1.Type(), v2.Type()

		// 1. Different types: sort by type name for determinism
		if t1 != t2 {
			return t1 < t2
		}

		// 2. Same type: try canonical comparison using starlark.Compare
		cmp, err := starlark.Compare(syntax.LT, v1, v2)
		if err == nil {
			return cmp
		}

		// 3. Fallback to string representation for uncomparable types
		return v1.String() < v2.String()
	})
}

// formatDiff creates a unified diff between expected and actual strings.
func formatDiff(expected, actual string) string {
	return diffutil.Unified("Expected", "Actual", []byte(expected), []byte(actual))
}

// maxSnapshotFileName bounds the snapshot file name length in bytes.
const maxSnapshotFileName = 200

// encodeFileComponent percent-encodes only bytes that are unsafe in a file
// name: path separators, '%' itself, control characters and the Windows-invalid
// set. Everything else (spaces, brackets, unicode, ...) is kept as-is so
// existing baselines keep their names. A ".." component cannot escape because
// separators are encoded, but a name that is only dots is encoded too.
func encodeFileComponent(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c == 0x7f || c == '%' || c == '/' || c == '\\' ||
			c == ':' || c == '*' || c == '?' || c == '"' || c == '<' || c == '>' || c == '|' {
			fmt.Fprintf(&b, "%%%02X", c)
			continue
		}
		b.WriteByte(c)
	}
	out := b.String()
	if strings.Trim(out, ".") == "" {
		return strings.ReplaceAll(out, ".", "%2E")
	}
	return out
}

// boundSnapshotFileName keeps name within maxSnapshotFileName bytes by
// truncating to a readable prefix and appending a digest of the full name.
func boundSnapshotFileName(name string) string {
	if len(name) <= maxSnapshotFileName {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	suffix := "-" + hex.EncodeToString(sum[:8]) + ".snap"
	cut := maxSnapshotFileName - len(suffix)
	for cut > 0 && !utf8.RuneStart(name[cut]) {
		cut--
	}
	return name[:cut] + suffix
}
