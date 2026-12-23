package sim

import (
	"slices"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// largest is a resolution function that is not known to be associative,
// so that every port on a signal has a net of its own.
type largest struct{}

func (largest) Resolve(_ *eval.Budget, ds []eval.Value) (eval.Value,
	error,
) {
	return slices.MaxFunc(ds, func(a, b eval.Value) int {
		return int(a.I - b.I)
	}), nil
}

// portNets is a model of n signals with two ports each, one of them
// inside another port. A process drives all of the inner ones, with a
// new value every nanosecond.
func portNets(n int) *Model {
	m := &Model{}
	sig := func(name string, of SigID, port bool) SigID {
		s := Signal{Path: name, Type: tInt, Init: iv(0), Resolve: largest{}}
		if port {
			s.Collapsed, s.Of, s.Dir = true, of, trace.Out
		}
		return m.AddSignal(s)
	}
	var inner []SigID
	for i := range n {
		at := itoa(int64(i))
		s := sig("s"+at, 0, false)
		a := sig("a"+at, s, true)
		inner = append(inner, sig("b"+at, a, true), sig("c"+at, s, true))
	}
	drivers := make([]Target, len(inner))
	for i, s := range inner {
		drivers[i] = Target{Sig: s, N: 1}
	}
	v := int64(0)
	m.Processes = []Process{{Path: "p", Drivers: drivers,
		Code: &fn{f: func(c *Ctx, _ int) (Wait, error) {
			v++
			for i, s := range inner {
				if err := assign(c, s, v+int64(i), 0); err != nil {
					return Wait{}, err
				}
			}
			return waitFor(1_000_000)
		}}}}
	return m
}

// TestPortNets: a signal has the value of its ports, and these that of
// the ports inside them, in the cycle in which all of them change.
func TestPortNets(t *testing.T) {
	const n = 50
	m := portNets(n)
	k, err := New(m, Options{TimeBudget: 10_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if want := 3 * n; len(k.up) != want {
		t.Fatalf("%d ports have nets of their own, not %d", len(k.up), want)
	}
	for v := int64(1); k.Status() == Running && v < 10; v++ {
		for now := Time(v-1) * 1_000_000; k.Status() == Running &&
			(k.Now() < now || k.Delta() < 1); {
			k.Run(1)
		}
		for i := range int64(n) {
			for j, want := range []int64{v + 2*i + 1, v + 2*i, v + 2*i,
				v + 2*i + 1} { // s, a, b, c
				got := k.value(SigID(4*i + int64(j)))
				if !got.Equal(iv(want)) {
					t.Fatalf("%s is %v, not %d, at %d ns",
						m.Signals[4*i+int64(j)].Path, got, want, v-1)
				}
			}
		}
		k.Run(1)
	}
}

// BenchmarkPortNets is the time of a change of 60000 ports with nets of
// their own.
func BenchmarkPortNets(b *testing.B) {
	k, err := New(portNets(20_000), Options{TimeBudget: 1 << 62,
		StepBudget: 1 << 62})
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if k.Run(2); k.Status() != Running {
			b.Fatal(k.Status())
		}
	}
}
