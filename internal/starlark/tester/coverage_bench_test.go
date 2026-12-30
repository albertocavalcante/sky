package tester

import "testing"

// A test that spends its time in simple statements, where counting them costs
// the most.
const statementHeavy = `def spin(n):
    total = 0
    for i in range(n):
        x = i
        y = x + 1
        if y > x:
            total += 1
        total += y
        total -= x
    return total

def test_spin():
    for _ in range(10):
        assert.eq(spin(2000), 4000)
`

func BenchmarkCoverage(b *testing.B) {
	for _, bm := range []struct {
		name     string
		coverage bool
	}{{"off", false}, {"on", true}} {
		b.Run(bm.name, func(b *testing.B) {
			opts := DefaultOptions()
			opts.Coverage = bm.coverage
			src := []byte(statementHeavy)
			for b.Loop() {
				res, err := New(opts).RunFile("bench_test.star", src)
				if err != nil {
					b.Fatal(err)
				}
				if res.HasFailures() {
					b.Fatal(res.Tests[0].Error)
				}
			}
		})
	}
}
