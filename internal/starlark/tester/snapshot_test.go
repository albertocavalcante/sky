package tester

import (
	"path/filepath"
	"strings"
	"testing"

	"go.starlark.net/starlark"
)

func TestSnapshotInParametrizedTest(t *testing.T) {
	file := filepath.Join(t.TempDir(), "p.star")
	src := `__test_params__ = {"test_p": [{"name": "c1"}]}

def test_p(case):
    assert.snapshot("hello", "p_snap")
`
	res := runSrc(t, file, src, DefaultOptions())
	if len(res.Tests) != 1 || !res.Tests[0].Passed {
		t.Fatalf("expected pass, got %+v (err %v)", res.Tests, res.Tests[0].Error)
	}
}

func TestSnapshotParametrizedNameCannotEscape(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "a", "b", "c")
	sm := NewSnapshotManager(true)
	sm.SetContext(filepath.Join(dir, "t.star"), "test_p[../../../../outside]")

	p := sm.snapshotPath("snap")
	rel, err := filepath.Rel(sm.snapshotDir(), p)
	if err != nil || strings.HasPrefix(rel, "..") || strings.ContainsAny(rel, `/\`) {
		t.Fatalf("snapshot path %q escapes %q (rel %q)", p, sm.snapshotDir(), rel)
	}

	sm.SetContext(filepath.Join(dir, "t.star"), "test_p[.._.._x]")
	if q := sm.snapshotPath("snap"); q == p {
		t.Errorf("distinct case names collide: %s", q)
	}

	sm.SetContext(filepath.Join(dir, "t.star"), "test_p[../..]")
	p1 := sm.snapshotPath("snap")
	sm.SetContext(filepath.Join(dir, "t.star"), "test_p[__..]")
	if p1 == sm.snapshotPath("snap") {
		t.Errorf("collision")
	}
}

func TestSnapshotPathKeepsLegacyNames(t *testing.T) {
	dir := t.TempDir()
	sm := NewSnapshotManager(false)
	sm.SetContext(filepath.Join(dir, "t.star"), "test_p[hello world]")

	want := filepath.Join(sm.snapshotDir(), "test_p[hello world]__snap.snap")
	if got := sm.snapshotPath("snap"); got != want {
		t.Errorf("existing-style name changed:\n got %s\nwant %s", got, want)
	}
}

func TestSnapshotPathBoundedLength(t *testing.T) {
	dir := t.TempDir()
	sm := NewSnapshotManager(false)
	long := "test_p[" + strings.Repeat("a b ", 100) + "]"
	sm.SetContext(filepath.Join(dir, "t.star"), long)

	p := sm.snapshotPath("snap")
	if n := len(filepath.Base(p)); n > 255 {
		t.Errorf("filename %d bytes > 255", n)
	}

	sm.SetContext(filepath.Join(dir, "t.star"), long+"x")
	if sm.snapshotPath("snap") == p {
		t.Error("distinct long names collide")
	}
}

func TestSnapshotDistinguishesWholeFloatFromInteger(t *testing.T) {
	s := &serializer{active: make(map[starlark.Value]struct{})}
	integer := s.serialize(starlark.MakeInt(2), 0)
	floating := s.serialize(starlark.Float(2), 0)
	if integer != "2" || floating != "2.0" {
		t.Fatalf("integer=%q float=%q", integer, floating)
	}
}
