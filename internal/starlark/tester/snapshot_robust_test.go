package tester

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"go.starlark.net/starlark"
)

// Helpers (legacySnapshotFile, writeBaseline, countFiles) live in
// snapshot_legacy_test.go.

// claimPath claims path as Compare does, without reading or writing it.
func (sm *SnapshotManager) claimPath(path, name string) error {
	if sm.owners == nil {
		sm.owners = NewSnapshotOwners()
	}
	sm.owners.mu.Lock()
	defer sm.owners.mu.Unlock()
	key, err := canonicalSnapshotPath(path)
	if err != nil {
		return fmt.Errorf("resolve snapshot path %q: %w", path, err)
	}
	return sm.claimPathLocked(path, name, key)
}

func TestSnapshotRejectsReferenceCycles(t *testing.T) {
	list := starlark.NewList(nil)
	if err := list.Append(list); err != nil {
		t.Fatal(err)
	}
	dict := starlark.NewDict(1)
	if err := dict.SetKey(starlark.String("self"), dict); err != nil {
		t.Fatal(err)
	}
	inner := starlark.NewList(nil)
	viaTuple := starlark.Tuple{inner}
	if err := inner.Append(viaTuple); err != nil {
		t.Fatal(err)
	}

	for name, v := range map[string]starlark.Value{"list": list, "dict": dict, "tuple": viaTuple} {
		t.Run(name, func(t *testing.T) {
			sm := NewSnapshotManager(true)
			sm.SetContext(filepath.Join(t.TempDir(), "t.star"), "test_cycle")
			err := sm.Compare(v, "x")
			if err == nil || !strings.Contains(err.Error(), "cycle") {
				t.Fatalf("Compare() error = %v, want a cycle error", err)
			}
			if n := countFiles(t, sm.snapshotDir()); n != 0 {
				t.Errorf("a baseline was written for an unserializable value")
			}
		})
	}
}

func TestSnapshotRejectsExcessiveDepth(t *testing.T) {
	var v starlark.Value = starlark.MakeInt(1)
	for i := 0; i < 50000; i++ {
		v = starlark.Tuple{v}
	}
	sm := NewSnapshotManager(true)
	sm.SetContext(filepath.Join(t.TempDir(), "t.star"), "test_deep")
	err := sm.Compare(v, "x")
	if err == nil || !strings.Contains(err.Error(), "nested deeper") {
		t.Fatalf("Compare() error = %v, want a depth error", err)
	}
}

// Compatibility guard (passes on main too): shared, non-cyclic substructure and
// ordinary nesting must serialize exactly as before the cycle check.
func TestSerializationOfAcyclicValuesIsUnchanged(t *testing.T) {
	shared := starlark.NewList([]starlark.Value{starlark.MakeInt(1)})
	d := starlark.NewDict(2)
	_ = d.SetKey(starlark.String("a"), shared)
	_ = d.SetKey(starlark.String("b"), starlark.Tuple{shared, starlark.Tuple{starlark.None}})
	want := "{\n" +
		"  \"a\": [\n    1,\n  ],\n" +
		"  \"b\": (\n    [\n      1,\n    ],\n    (None,),\n  ),\n" +
		"}"
	if got := SerializeStarlarkValue(d); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestCollidingSnapshotNamesAreRejected(t *testing.T) {
	for _, update := range []bool{true, false} {
		dir := t.TempDir()
		sm := NewSnapshotManager(update)
		sm.SetContext(filepath.Join(dir, "t.star"), "test_p")
		if err := sm.Compare(starlark.String("slash"), "a/b"); err != nil {
			t.Fatalf("update=%v first name: %v", update, err)
		}
		path := sm.snapshotPath("a_b")
		before, _ := os.ReadFile(path)
		err := sm.Compare(starlark.String("underscore"), "a_b")
		if err == nil {
			t.Fatalf("update=%v: colliding name accepted", update)
		}
		for _, want := range []string{`"a/b"`, `"a_b"`, filepath.Base(path)} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("update=%v: error %q does not mention %s", update, err, want)
			}
		}
		if after, _ := os.ReadFile(path); string(after) != string(before) {
			t.Errorf("update=%v: file changed by the rejected name: %q -> %q", update, before, after)
		}
	}
}

func TestSameSnapshotNameTwiceIsFine(t *testing.T) {
	sm := NewSnapshotManager(true)
	sm.SetContext(filepath.Join(t.TempDir(), "t.star"), "test_p")
	for i := 0; i < 2; i++ {
		if err := sm.Compare(starlark.String("v"), "a/b"); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	// Re-running the same test in the same run is fine too.
	sm.SetContext(sm.testFile, "test_p")
	if err := sm.Compare(starlark.String("w"), "a/b"); err != nil {
		t.Fatal(err)
	}
}

func TestNonCollidingNamesAreFine(t *testing.T) {
	sm := NewSnapshotManager(true)
	sm.SetContext(filepath.Join(t.TempDir(), "t.star"), "test_p")
	for _, name := range []string{"a/b", "a/c", "x"} {
		if err := sm.Compare(starlark.String(name), name); err != nil {
			t.Fatalf("%q: %v", name, err)
		}
	}
	if n := countFiles(t, sm.snapshotDir()); n != 3 {
		t.Errorf("found %d files, want 3", n)
	}
}

// The same snapshot name in different tests uses different files and is fine.
func TestSameNameInDifferentTestsIsFine(t *testing.T) {
	sm := NewSnapshotManager(true)
	file := filepath.Join(t.TempDir(), "t.star")
	for _, test := range []string{"test_one", "test_two"} {
		sm.SetContext(file, test)
		if err := sm.Compare(starlark.String(test), "a/b"); err != nil {
			t.Fatalf("%s: %v", test, err)
		}
	}
	if n := countFiles(t, sm.snapshotDir()); n != 2 {
		t.Errorf("found %d files, want 2", n)
	}
}

// Runners are created per test file, but test_pair.star and test_pair.bzl share
// one snapshot directory: "a/b" in one and "a_b" in the other must be detected
// when the runners share a registry.
func TestCollisionAcrossRunnersSharingARegistry(t *testing.T) {
	dir := t.TempDir()
	run := func(owners *SnapshotOwners, file, snapName string) error {
		sm := NewSnapshotManager(false)
		sm.owners = owners
		sm.SetContext(filepath.Join(dir, file), "test_value")
		return sm.Compare(starlark.String("v"), snapName)
	}

	// Registries that are not shared cannot see each other: this is the
	// per-runner behavior that let the second file reuse the first baseline.
	if err := run(nil, "test_pair.star", "a/b"); err != nil {
		t.Fatal(err)
	}
	if err := run(nil, "test_pair.bzl", "a_b"); err != nil {
		t.Fatalf("unshared registries should not see each other: %v", err)
	}

	dir = t.TempDir()
	owners := NewSnapshotOwners()
	if err := run(owners, "test_pair.star", "a/b"); err != nil {
		t.Fatal(err)
	}
	err := run(owners, "test_pair.bzl", "a_b")
	if err == nil {
		t.Fatal("collision across files was not detected")
	}
	for _, want := range []string{"test_pair.star", "test_pair.bzl", `"a/b"`, `"a_b"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %s", err, want)
		}
	}
}

func TestSnapshotOwnersConcurrentUse(t *testing.T) {
	owners := NewSnapshotOwners()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sm := NewSnapshotManager(true)
			sm.owners = owners
			sm.SetContext("t.star", "test_p")
			_ = sm.claimPath("shared", "n")
		}()
	}
	wg.Wait()
}

func TestSnapshotOwnersRejectSymlinkDirectoryAliasConcurrently(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	alias := filepath.Join(root, "alias")
	if err := os.Mkdir(real, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	owners := NewSnapshotOwners()
	results := make(chan error, 2)
	for _, dir := range []string{real, alias} {
		go func(dir string) {
			sm := NewSnapshotManager(true)
			sm.owners = owners
			sm.SetContext(filepath.Join(dir, "suite.star"), "test_a")
			results <- sm.Compare(starlark.String(dir), "name")
		}(dir)
	}
	first, second := <-results, <-results
	if (first == nil) == (second == nil) {
		t.Fatalf("want exactly one owner, got %v and %v", first, second)
	}
}

func TestSnapshotOwnersDetectCaseAliasWhenFilesystemDoes(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(root, "ProbeCase")
	if err := os.WriteFile(marker, nil, 0644); err != nil {
		t.Fatal(err)
	}
	a, errA := os.Stat(marker)
	b, errB := os.Stat(filepath.Join(root, "probecase"))
	if errA != nil || errB != nil || !os.SameFile(a, b) {
		t.Skip("case-sensitive filesystem")
	}
	owners := NewSnapshotOwners()
	sm1 := NewSnapshotManager(true)
	sm1.owners = owners
	sm1.SetContext(filepath.Join(root, "suite.star"), "test_A")
	sm2 := NewSnapshotManager(true)
	sm2.owners = owners
	sm2.SetContext(filepath.Join(root, "suite.star"), "test_a")
	if err := sm1.Compare(starlark.String("first"), "name"); err != nil {
		t.Fatal(err)
	}
	if err := sm2.Compare(starlark.String("second"), "name"); err == nil {
		t.Fatal("case alias accepted")
	}
}

func TestSnapshotOwnersAllowDistinctCaseOnSensitiveFilesystem(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(root, "ProbeCase")
	if err := os.WriteFile(marker, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "probecase")); err == nil {
		t.Skip("case-insensitive filesystem")
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
	owners := NewSnapshotOwners()
	for _, testName := range []string{"test_A", "test_a"} {
		sm := NewSnapshotManager(true)
		sm.owners = owners
		sm.SetContext(filepath.Join(root, "suite.star"), testName)
		if err := sm.Compare(starlark.String(testName), "name"); err != nil {
			t.Fatalf("%s: %v", testName, err)
		}
	}
}

func TestSnapshotOwnerIdentityRefreshesAfterUpdate(t *testing.T) {
	root := t.TempDir()
	owners := NewSnapshotOwners()
	sm := NewSnapshotManager(true)
	sm.owners = owners
	sm.SetContext(filepath.Join(root, "suite.star"), "test_a")
	if err := sm.Compare(starlark.String("first"), "name"); err != nil {
		t.Fatal(err)
	}
	if err := sm.Compare(starlark.String("second"), "name"); err != nil {
		t.Fatal(err)
	}
	path := sm.snapshotPath("name")
	key, err := canonicalSnapshotPath(path)
	if err != nil {
		t.Fatal(err)
	}
	current, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if claim := owners.m[key]; claim.info == nil || !os.SameFile(claim.info, current) {
		t.Fatal("owner identity not refreshed after atomic replacement")
	}
}

func TestSnapshotCRLFBaselineAndEscapedCarriageReturn(t *testing.T) {
	file := filepath.Join(t.TempDir(), "test.star")
	create := NewSnapshotManager(true)
	create.SetContext(file, "test_snapshot")
	value := starlark.NewList([]starlark.Value{starlark.String("a\rb")})
	if err := create.Compare(value, "value"); err != nil {
		t.Fatal(err)
	}
	path := create.snapshotPath("value")
	baseline, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	crlf := strings.ReplaceAll(string(baseline), "\n", "\r\n")
	if err := os.WriteFile(path, []byte(crlf), 0644); err != nil {
		t.Fatal(err)
	}
	check := NewSnapshotManager(false)
	check.SetContext(file, "test_snapshot")
	if err := check.Compare(value, "value"); err != nil {
		t.Fatalf("CRLF baseline mismatch: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != crlf {
		t.Fatalf("baseline was rewritten: %q err=%v", got, err)
	}
	different := starlark.NewList([]starlark.Value{starlark.String("ab")})
	if err := check.Compare(different, "value"); err == nil {
		t.Fatal("escaped carriage return should remain significant")
	}
}
