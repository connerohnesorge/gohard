package sim

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/eval"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// converted adds a signal name with a process that converts the value of
// from to one more.
func converted(m *Model, name string, from SigID) SigID {
	to := intSig(m, name, 0)
	m.Processes = append(m.Processes, Process{Path: "tb." + name +
		".actual", Drivers: []Target{Whole(to)}, Converts: []SigID{from},
		Code: &fn{f: func(c *Ctx, _ int) (Wait, error) {
			return Wait{On: []SigID{from}},
				assign(c, to, c.Value(from).I+1, 0)
		}}})
	return to
}

// splitModel has a signal s, the largest of its ports a and b, which are
// driven to 5 and 3 at 10, and the conversions sc and ac of s and a.
func splitModel(over ...Process) *Model {
	m := &Model{Testbench: "tb"}
	s := m.AddSignal(Signal{Path: "tb.s", Type: tInt, Init: iv(0),
		Resolve: largest{}})
	port := func(name string) SigID {
		return m.AddSignal(Signal{Path: name, Type: tInt, Init: iv(0),
			Resolve: largest{}, Collapsed: true, Of: s, Dir: trace.Out})
	}
	a, b := port("tb.a"), port("tb.b")
	converted(m, "sc", s)
	converted(m, "ac", a)
	m.Processes = append(m.Processes, Process{Path: "tb.p",
		Drivers: []Target{Whole(a), Whole(b)},
		Code: &fn{f: func(c *Ctx, n int) (Wait, error) {
			if n == 0 {
				return waitFor(10)
			}
			if err := assign(c, a, 5, 0); err != nil {
				return Wait{}, err
			}
			return forever0(assign(c, b, 3, 0))
		}}})
	m.Processes = append(m.Processes, over...)
	return m
}

// overriding is a process that overrides sig, up to at if at is not
// negative.
func overriding(sig SigID, v, at int64, untilDriven bool) Process {
	return Process{Path: "tb.o", Modeled: true,
		Overrides: []Override{{Target: Whole(sig),
			Init: []eval.Value{iv(v)}, UntilDriven: untilDriven}},
		Code: &fn{f: func(c *Ctx, _ int) (Wait, error) {
			if at < 0 {
				return forever()
			}
			return forever0(c.Assign(Whole(sig),
				[]WaveElem{{Null: true, After: at}},
				Mechanism{Transport: true}))
		}}}
}

// splitOverrides are overrides of the signals of splitModel, and what a
// run has with them.
var splitOverrides = map[string]struct {
	over Process
	want string
}{
	"signal": {overriding(0, 9, -1, false), `0 0 tb.a 0
0 0 tb.ac 1
0 0 tb.b 0
0 0 tb.s 9
0 0 tb.sc 10
10 1 tb.a 5
10 1 tb.b 3
10 2 tb.ac 6`},
	"port": {overriding(1, 9, -1, false), `0 0 tb.a 9
0 0 tb.ac 10
0 0 tb.b 0
0 0 tb.s 9
0 0 tb.sc 10
10 1 tb.b 3`},
	"null at once": {overriding(0, 9, 0, false), `0 0 tb.a 0
0 0 tb.ac 1
0 0 tb.b 0
0 0 tb.s 9
0 0 tb.sc 10
0 1 tb.s 0
0 2 tb.sc 1
10 1 tb.a 5
10 1 tb.b 3
10 1 tb.s 5
10 2 tb.ac 6
10 2 tb.sc 6`},
	"null of a port": {overriding(1, 9, 20, false), `0 0 tb.a 9
0 0 tb.ac 10
0 0 tb.b 0
0 0 tb.s 9
0 0 tb.sc 10
10 1 tb.b 3
20 0 tb.a 5
20 0 tb.s 5
20 1 tb.ac 6
20 1 tb.sc 6`},
	"signal until driven": {overriding(0, 9, -1, true), `0 0 tb.a 0
0 0 tb.ac 1
0 0 tb.b 0
0 0 tb.s 9
0 0 tb.sc 10
10 1 tb.a 5
10 1 tb.b 3
10 1 tb.s 5
10 2 tb.ac 6
10 2 tb.sc 6`},
	"port until driven": {overriding(1, 9, -1, true), `0 0 tb.a 9
0 0 tb.ac 10
0 0 tb.b 0
0 0 tb.s 9
0 0 tb.sc 10
10 1 tb.a 5
10 1 tb.b 3
10 1 tb.s 5
10 2 tb.ac 6
10 2 tb.sc 6`},
}

// TestOverrideSplit: overrides of a signal, and of a port of it that has
// a net of its own, from the start to their end.
func TestOverrideSplit(t *testing.T) {
	for name, c := range splitOverrides {
		_, r := run(t, splitModel(c.over), Options{})
		if got := strings.Join(r.lines(), "\n"); got != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", name, got, c.want)
		}
	}
}

// TestCloneInitial: a clone made before or just after the start has the
// same initial values as the original, whichever runs first.
func TestCloneInitial(t *testing.T) {
	for name, c := range splitOverrides {
		for steps := range 3 {
			for _, first := range []bool{false, true} {
				r := &rec{}
				k := mustKernel(t, splitModel(c.over), Options{Writer: r})
				if steps > 0 {
					k.Run(steps)
				}
				x := k.Clone()
				if first {
					x.RunAll(1, nil)
				}
				k.RunAll(1, nil)
				x.RunAll(1, nil)
				if got := strings.Join(r.lines(), "\n"); got != c.want {
					t.Errorf("%s, cloned after %d:\n%s", name, steps, got)
				}
				for i := range k.m.Signals {
					if a, b := k.value(SigID(i)), x.value(
						SigID(i)); !a.Equal(b) {
						t.Errorf("%s, cloned after %d: %s is %v and %v",
							name, steps, k.m.Signals[i].Path, a, b)
					}
				}
			}
		}
	}
}

// TestOverrideForcedPort: a force of mode in of a port does not change
// what it drives, which is its override.
func TestOverrideForcedPort(t *testing.T) {
	_, r := run(t, splitModel(overriding(1, 9, -1, false),
		Process{Path: "tb.f", Code: &fn{f: func(c *Ctx, _ int) (Wait,
			error,
		) {
			return forever0(c.ForceMode(Whole(1), iv(1), ForceIn))
		}}}), Options{})
	wantLines(t, r, "0 0 tb.a 9", "0 0 tb.ac 10", "0 0 tb.b 0",
		"0 0 tb.s 9", "0 0 tb.sc 10", "0 1 tb.a 1", "0 2 tb.ac 2",
		"10 1 tb.b 3")
}

// TestDelayedInitial: S'DELAYED starts with the initial value of S, a
// conversion's result here, and what converts it sees that; an override
// of it stays.
func TestDelayedInitial(t *testing.T) {
	model := func() (m *Model, sd SigID) {
		m = &Model{Testbench: "tb"}
		s := intSig(m, "s", 4)
		p := converted(m, "p", s)
		sd = m.AddSignal(Signal{Path: "tb.sd", Type: tInt, Init: iv(0),
			Implicit: ImplicitDelayed, Prefix: p, Delay: 3})
		converted(m, "q", sd)
		return m, sd
	}
	m, _ := model()
	_, r := run(t, m, Options{})
	wantLines(t, r, "0 0 tb.p 5", "0 0 tb.q 6", "0 0 tb.s 4")
	m, sd := model()
	m.Processes = append(m.Processes, overriding(sd, 8, -1, false))
	k, r := run(t, m, Options{})
	wantLines(t, r, "0 0 tb.p 5", "0 0 tb.q 9", "0 0 tb.s 4")
	if got := k.value(sd); !got.Equal(iv(8)) {
		t.Errorf("s'delayed is %v", got)
	}
}
