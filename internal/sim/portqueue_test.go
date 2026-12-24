package sim

import (
	"slices"
	"testing"
)

// TestPortQueue: in every order of eight pushes of three nets and pops,
// a pop gives the highest net.
func TestPortQueue(t *testing.T) {
	const steps = 8
	for run := range 1 << (2 * steps) {
		var q portQueue
		var want []int32 // ascending
		for i := range steps {
			if ni := int32(run >> (2 * i) & 3); ni > 0 {
				at, _ := slices.BinarySearch(want, ni)
				want = slices.Insert(want, at, ni)
				q.push(ni)
			} else if n := len(want) - 1; n >= 0 {
				if got := q.pop(); got != want[n] {
					t.Fatalf("run %#x: pop gives %d, want %d", run, got,
						want[n])
				}
				want = want[:n]
			}
			if len(q) != len(want) {
				t.Fatalf("run %#x: %d nets, want %d", run, len(q),
					len(want))
			}
		}
	}
}
