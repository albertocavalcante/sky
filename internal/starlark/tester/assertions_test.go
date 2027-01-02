package tester

import "testing"

func TestAssertContainsTupleAndBytes(t *testing.T) {
	src := `def test_tuple():
    assert.contains((1, 2), 1)

def test_bytes():
    assert.contains(b"abc", b"bc")
    assert.contains(b"abc", 97)
`
	res := runSrc(t, "c.star", src, DefaultOptions())
	if len(res.Tests) != 2 {
		t.Fatalf("got %d tests, want 2", len(res.Tests))
	}
	for _, tr := range res.Tests {
		if !tr.Passed {
			t.Errorf("%s failed: %v", tr.Name, tr.Error)
		}
	}
}

func TestAssertContainersAcceptRange(t *testing.T) {
	src := `def test_range():
    assert.contains(range(3), 1)
    assert.contains(range(0, 10, 5), 5)
    assert.len(range(3), 3)
    assert.empty(range(0))
    assert.not_empty(range(3))
    assert.fails(lambda: assert.contains(range(3), 3), "expected range(3) to contain 3")
    assert.fails(lambda: assert.contains(range(3), "1"), "expected range(3) to contain")
    assert.fails(lambda: assert.len(range(3), 2), "expected len(range) == 2, got 3")
    assert.fails(lambda: assert.empty(range(3)), "expected range to be empty, got length 3")
    assert.fails(lambda: assert.not_empty(range(0)), "expected range to not be empty")

def test_unsupported():
    for v, name in [(1, "int"), (None, "NoneType"), (struct(a = 1), "struct"), (len, "builtin_function_or_method")]:
        assert.fails(lambda: assert.contains(v, 1), "assert.contains: unsupported container type " + name)
        assert.fails(lambda: assert.len(v, 1), "assert.len: type " + name + " has no len()")
        assert.fails(lambda: assert.empty(v), "assert.empty: type " + name + " has no len()")
        assert.fails(lambda: assert.not_empty(v), "assert.not_empty: type " + name + " has no len()")
`
	res := runSrc(t, "range_test.star", src, DefaultOptions())
	if len(res.Tests) != 2 {
		t.Fatalf("got %d tests, want 2", len(res.Tests))
	}
	for _, r := range res.Tests {
		if !r.Passed {
			t.Errorf("%s: %v", r.Name, r.Error)
		}
	}
}

func TestAssertFailsExplicitNone(t *testing.T) {
	src := `def broken():
    fail("boom")

def test_fails():
    assert.fails(broken, None)
`
	res := runSrc(t, "fails.star", src, DefaultOptions())
	if len(res.Tests) != 1 || !res.Tests[0].Passed {
		t.Fatalf("got %+v", res.Tests)
	}
}
