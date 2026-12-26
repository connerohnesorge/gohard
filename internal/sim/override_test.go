package sim

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/eval"
)

// overrideModel has a design process that drives s with 4 at once, 5 at
// 10 and 6 at 30, a follower r of s, and s'delayed(3) as d; the modeled
// process tb.o overrides s from 9 to 8 at 20 and gives it back at 25.
func overrideModel(deposit bool) *Model {
	m := &Model{Testbench: "tb"}
	s, r := intSig(m, "s", 0), intSig(m, "r", 0)
	sd := m.AddSignal(Signal{Path: "tb.sd", Type: tInt, Init: iv(0),
		Implicit: ImplicitDelayed, Prefix: s, Delay: 3})
	d := intSig(m, "d", 0)
	copyOf := func(from, to SigID) Code {
		return &fn{f: func(c *Ctx, _ int) (Wait, error) {
			return Wait{On: []SigID{from}},
				assign(c, to, c.Value(from).I, 0)
		}}
	}
	m.Processes = []Process{
		{Path: "tb.drv", Drivers: []Target{Whole(s)},
			Code: &fn{f: func(c *Ctx, n int) (Wait, error) {
				switch n {
				case 0:
					return waitFor(10)
				case 1:
					return Wait{For: 20, HasFor: true}, assign(c, s, 5, 0)
				}
				return forever0(assign(c, s, 6, 0))
			}}},
		{Path: "tb.p", Drivers: []Target{Whole(r)}, Code: copyOf(s, r)},
		{Path: "tb.q", Drivers: []Target{Whole(d)}, Code: copyOf(sd, d)},
		{Path: "tb.o", Modeled: true,
			Overrides: []Override{{Target: Whole(s),
				Init: []eval.Value{iv(9)}, UntilDriven: deposit}},
			Code: &fn{f: func(c *Ctx, _ int) (Wait, error) {
				if deposit {
					return forever()
				}
				return forever0(c.Assign(Whole(s), []WaveElem{
					{Value: iv(8), After: 20}, {Null: true, After: 25},
				}, Mechanism{Transport: true}))
			}}},
	}
	return m
}

// TestOverride: an override hides the design's drivers from time 0 on,
// with the timing of a driver, until a null element releases it.
func TestOverride(t *testing.T) {
	_, r := run(t, overrideModel(false), Options{})
	wantLines(t, r, "0 0 tb.d 0", "0 0 tb.r 0", "0 0 tb.s 9",
		"0 1 tb.d 9", "0 1 tb.r 9",
		"20 0 tb.s 8", "20 1 tb.r 8", "23 1 tb.d 8",
		"25 0 tb.s 5", "25 1 tb.r 5", "28 1 tb.d 5",
		"30 1 tb.s 6", "30 2 tb.r 6", "33 1 tb.d 6")
	for _, c := range r.changes {
		over := r.sigs[c.Signal].Path == "tb.s" && c.Time < 25
		if c.Modeled != over {
			t.Errorf("%d %d %s: modeled %v", c.Time, c.Delta,
				r.sigs[c.Signal].Path, c.Modeled)
		}
	}
}

// TestDeposit: with UntilDriven the value holds until a driver of the
// design is active.
func TestDeposit(t *testing.T) {
	_, r := run(t, overrideModel(true), Options{})
	wantLines(t, r, "0 0 tb.d 0", "0 0 tb.r 0", "0 0 tb.s 9",
		"0 1 tb.d 9", "0 1 tb.r 9",
		"10 1 tb.s 5", "10 2 tb.r 5", "13 1 tb.d 5",
		"30 1 tb.s 6", "30 2 tb.r 6", "33 1 tb.d 6")
}

// TestOverrideForce: a force wins over an override, and its release
// brings the override back.
func TestOverrideForce(t *testing.T) {
	m := overrideModel(false)
	m.Processes = append(m.Processes, Process{Path: "tb.f",
		Code: &fn{f: func(c *Ctx, n int) (Wait, error) {
			switch n {
			case 0:
				return waitFor(12)
			case 1:
				return Wait{For: 2, HasFor: true}, c.Force(Whole(0), iv(1))
			case 2:
				return forever0(c.Release(Whole(0)))
			}
			return forever()
		}}})
	_, r := run(t, m, Options{})
	got := strings.Join(r.lines(), "\n")
	for _, w := range []string{"12 1 tb.s 1", "14 1 tb.s 9",
		"20 0 tb.s 8"} {
		if !strings.Contains(got, w+"\n") {
			t.Errorf("no %q in\n%s", w, got)
		}
	}
}

// TestOverrideClone: a clone of a kernel continues with the override of
// its own, whichever of the two runs first.
func TestOverrideClone(t *testing.T) {
	for _, deposit := range []bool{false, true} {
		_, want := run(t, overrideModel(deposit), Options{})
		for steps := 1; steps < 8; steps++ {
			k := mustKernel(t, overrideModel(deposit),
				Options{Writer: &rec{}})
			k.Run(steps)
			r := &rec{}
			c := k.Clone()
			r.sigs = want.sigs
			c.SetWriter(r)
			k.RunAll(3, nil)
			c.RunAll(3, nil)
			all := want.lines()
			got := r.lines()
			if len(got) > len(all) || strings.Join(got, "\n") !=
				strings.Join(all[len(all)-len(got):], "\n") {
				t.Errorf("deposit %v, cloned after %d: %v", deposit,
					steps, got)
			}
		}
	}
}

// TestOverrideConverted: the conversion of a signal in a port map sees
// its override from the start, also if that never changes.
func TestOverrideConverted(t *testing.T) {
	m := &Model{Testbench: "tb"}
	s, p := intSig(m, "s", 0), intSig(m, "p", 0)
	m.Processes = []Process{
		{Path: "tb.p.actual", Drivers: []Target{Whole(p)},
			Converts: []SigID{s},
			Code: &fn{f: func(c *Ctx, _ int) (Wait, error) {
				return Wait{On: []SigID{s}},
					assign(c, p, c.Value(s).I+1, 0)
			}}},
		{Path: "tb.o", Modeled: true,
			Overrides: []Override{{Target: Whole(s),
				Init: []eval.Value{iv(9)}}},
			Code: &fn{f: func(*Ctx, int) (Wait, error) {
				return forever()
			}}},
	}
	_, r := run(t, m, Options{})
	wantLines(t, r, "0 0 tb.p 10", "0 0 tb.s 9")
}

// TestOverrideErrors: New rejects an element with two overrides, a
// wrong number of values and a target that is not there.
func TestOverrideErrors(t *testing.T) {
	one := Override{Target: Whole(0), Init: []eval.Value{iv(1)}}
	for name, c := range map[string]struct {
		os   []Override
		want string
	}{
		"twice":  {[]Override{one, one}, "two overrides of tb.s"},
		"length": {[]Override{{Target: Whole(0)}}, "length"},
		"range": {[]Override{{Target: Target{Sig: 0, First: 2, N: 1},
			Init: one.Init}}, ""},
	} {
		m := &Model{Testbench: "tb"}
		intSig(m, "s", 0)
		m.Processes = []Process{{Path: "tb.o", Overrides: c.os,
			Code: &fn{f: func(*Ctx, int) (Wait, error) {
				return forever()
			}}}}
		_, err := New(m, Options{})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
