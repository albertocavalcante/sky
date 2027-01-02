package skytest

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRun_SnapshotBasic(t *testing.T) {
	dir := t.TempDir()
	file := writeStarFile(t, dir, "test_snapshot.star", `def test_snapshot_string():
    """Test basic string snapshot."""
    assert.snapshot("hello world", "greeting")

def test_snapshot_dict():
    """Test dict snapshot."""
    data = {"name": "Alice", "age": 30}
    assert.snapshot(data, "user_data")

def test_snapshot_list():
    """Test list snapshot."""
    items = [1, 2, 3, "four", {"nested": True}]
    assert.snapshot(items, "mixed_list")
`)

	// First run creates snapshots.
	mustPassSkytest(t, "-v", file)

	snapDir := filepath.Join(dir, "__snapshots__", "test_snapshot")
	if _, err := os.Stat(snapDir); os.IsNotExist(err) {
		t.Errorf("Snapshot directory not created: %s", snapDir)
	}

	// Second run compares against existing snapshots.
	mustPassSkytest(t, "-v", file)
}

func TestRun_SnapshotMismatch(t *testing.T) {
	dir := t.TempDir()
	file := writeStarFile(t, dir, "test_snapshot_mismatch.star", `def test_value():
    assert.snapshot("original", "value")
`)

	mustPassSkytest(t, file)

	writeStarFile(t, dir, "test_snapshot_mismatch.star", `def test_value():
    assert.snapshot("changed", "value")
`)

	_, stdout, _ := mustFailSkytest(t, file)

	requireOutputContains(t, "stdout", stdout, "does not match")
}

func TestRun_SnapshotUpdate(t *testing.T) {
	dir := t.TempDir()
	file := writeStarFile(t, dir, "test_snapshot_update.star", `def test_value():
    assert.snapshot("original", "value")
`)

	mustPassSkytest(t, file)

	writeStarFile(t, dir, "test_snapshot_update.star", `def test_value():
    assert.snapshot("updated", "value")
`)

	mustPassSkytest(t, "--update-snapshots", file)
	mustPassSkytest(t, file)
}

func TestRun_SnapshotStruct(t *testing.T) {
	file := writeTempStarFile(t, "test_snapshot_struct.star", `def test_struct_snapshot():
    """Test struct snapshot."""
    s = struct(name="test", value=42, nested=struct(a=1, b=2))
    assert.snapshot(s, "my_struct")
`)

	// First run creates snapshot, second run compares against it.
	mustPassSkytest(t, "-v", file)
	mustPassSkytest(t, "-v", file)
}

// test_pair.star and test_pair.bzl share one snapshot directory and are run by
// separate per-file runners; "a/b" and "a_b" resolve to the same snapshot file.
// The run must report that instead of letting the second file reuse the first
// file's baseline.
func TestRun_SnapshotCollisionAcrossFiles(t *testing.T) {
	dir := t.TempDir()
	first := writeStarFile(t, dir, "test_pair.star", `def test_value():
    assert.snapshot("v1", "a/b")
`)
	second := writeStarFile(t, dir, "test_pair.bzl", `def test_value():
    assert.snapshot("v2", "a_b")
`)

	stdout, _ := mustExitSkytest(t, exitFailed, first, second)

	requireOutputContains(t, "stdout", stdout, "map to the same file")
}
