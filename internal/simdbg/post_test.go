package simdbg_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/elab"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/simdbg"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

func open(t *testing.T, tr *trace.Trace,
	live func() (*simdbg.Session, error),
) *simdbg.Post {
	t.Helper()
	r, err := trace.TraceReader(tr)
	if err != nil {
		t.Fatal(err)
	}
	p, err := simdbg.Open(r, live)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestPostMortem: on every corpus design, the finished trace alone
// gives, at random points, the signal values and causes the live
// session has there; a step into code goes on in the live session at
// that point.
func TestPostMortem(t *testing.T) {
	for i, d := range designs(t) {
		t.Run(d.Name, func(t *testing.T) {
			t.Parallel()
			rng := &env.SplitMix64{State: uint64(i) + 5}
			o, ok := options(t, d, 0)
			if !ok {
				t.Skip("does not simulate")
			}
			tr := simrun.Run(o).Trace
			if tr == nil || len(tr.Changes) == 0 {
				t.Skip("no trace")
			}
			started := 0
			p := open(t, tr, func() (*simdbg.Session, error) {
				started++
				return simdbg.Start(o), nil
			})
			s := simdbg.Start(o)
			for range 8 {
				c := tr.Changes[env.Intn(rng, len(tr.Changes))]
				a := p.GotoTime(c.Time, c.Delta).Stop
				b := s.GotoTime(c.Time, c.Delta).Stop
				if a == nil || b == nil || a.Time != b.Time ||
					a.Delta != b.Delta {
					t.Fatalf("at %d+%d: %s and %s", c.Time, c.Delta,
						where(a), where(b))
				}
				for _, v := range a.Signals {
					k := slices.IndexFunc(b.Signals, func(w elab.Value,
					) bool {
						return w.Name == v.Name
					})
					if k >= 0 && b.Signals[k].Value != v.Value {
						t.Fatalf("%s at %s: %s, live %s", v.Name,
							where(a), v.Value, b.Signals[k].Value)
					}
				}
				path := tr.Signals[c.Signal].Path
				ra, err := p.Signal(path, nil)
				if err != nil {
					t.Fatal(err)
				}
				rb, err := s.Signal(path, nil)
				if err != nil {
					t.Fatal(err)
				}
				x, ok1 := p.Why(ra)
				y, ok2 := s.Why(rb)
				if !ok1 || !ok2 || x.Value != y.Value ||
					x.Before != y.Before || x.Time != y.Time ||
					x.Delta != y.Delta || x.Modeled != y.Modeled ||
					x.Process >= 0 && x.Path != y.Path {
					t.Fatalf("cause of %s: %+v, live %+v", path, x, y)
				}
				if !x.Initial && x.Process >= 0 && x.Src.Line == 0 {
					t.Fatalf("cause of %s has no source: %+v", path, x)
				}
			}
			if started != 0 {
				t.Fatal("moving through time started a simulation")
			}
			at := p.Stop()
			s.GotoTime(at.Time, at.Delta)
			x := p.Step(simdbg.StepBack, simdbg.ByStatement)
			y := s.Step(simdbg.StepBack, simdbg.ByStatement)
			if x.Stop == nil || started != 1 || p.LiveErr() != nil ||
				where(x.Stop) != where(y.Stop) {
				t.Fatalf("into code: %s (%v), want %s", where(x.Stop),
					p.LiveErr(), where(y.Stop))
			}
		})
	}
}

// TestPostMortemWatch: watches and assertion alarms stop a trace where
// they stop the run, in both directions and after the step into code,
// which also sets the line breakpoints.
func TestPostMortemWatch(t *testing.T) {
	o := inline(t, condTB, "tb")
	p := open(t, simrun.Run(o).Trace, func() (*simdbg.Session, error) {
		return simdbg.Start(o), nil
	})
	w, err := p.NewWatch(3, "q", "= 9", nil)
	if err != nil {
		t.Fatal(err)
	}
	p.SetWatches([]*simdbg.Watch{w})
	p.SetAlarms(simdbg.Alarms{Severity: trace.Warning})
	want := func(r simdbg.Result, reason string, ns uint64) {
		t.Helper()
		if r.Stop == nil || r.Reason != reason ||
			uint64(r.Stop.Time) != ns*1e6 {
			t.Fatalf("%+v at %s, want %s at %d ns", r, where(r.Stop),
				reason, ns)
		}
	}
	want(p.Move(simdbg.Continue), simdbg.ReasonData, 3)
	want(p.Move(simdbg.Continue), simdbg.ReasonException, 5)
	r := p.Move(simdbg.Continue)
	want(r, simdbg.ReasonGoto, 10)
	if r.Text != "end of the trace" {
		t.Errorf("text %q", r.Text)
	}
	want(p.Move(simdbg.ReverseContinue), simdbg.ReasonException, 5)
	want(p.Step(simdbg.StepBack, simdbg.ByTime), simdbg.ReasonStep, 4)
	if ok := p.SetBreakpoints("tb.vhd", []int{25}); ok[0] {
		t.Error("a trace verified a line breakpoint")
	}
	want(p.Move(simdbg.StepBack), simdbg.ReasonStep, 4)
	if p.Live() == nil {
		t.Fatal("no live session")
	}
	want(p.Move(simdbg.ReverseContinue), simdbg.ReasonData, 3)
	want(p.Move(simdbg.ReverseContinue), simdbg.ReasonBreakpoint, 2)
	p.SetWatches(nil)
	want(p.Move(simdbg.Continue), simdbg.ReasonException, 5)
	r = p.Move(simdbg.Continue)
	if r.Ended || r.Stop == nil {
		t.Fatalf("the post-mortem session ended: %+v", r)
	}
}

// TestPostMortemNoCode: a hardware trace has no code to step into, and
// a trace of other sources is not mixed with a run of these.
func TestPostMortemNoCode(t *testing.T) {
	o := inline(t, condTB, "tb")
	tr := simrun.Run(o).Trace
	live := func() (*simdbg.Session, error) {
		return simdbg.Start(o), nil
	}
	hw := *tr
	hw.Header.Source = trace.Hardware
	p := open(t, &hw, live)
	p.Entry()
	if r := p.Move(simdbg.StepIn); r.Reason != "" ||
		!errors.Is(p.LiveErr(), simdbg.ErrNoCode) || p.Live() != nil {
		t.Fatalf("hardware: %+v, %v", r, p.LiveErr())
	}
	if r := p.Step(simdbg.Next, simdbg.ByDelta); r.Stop.Cycle != 2 {
		t.Fatalf("by delta: %s", where(r.Stop))
	}
	other := inline(t, strings.Replace(condTB, `"0101"`, `"0111"`, 1),
		"tb")
	p = open(t, tr, func() (*simdbg.Session, error) {
		return simdbg.Start(other), nil
	})
	p.Last()
	if p.Move(simdbg.StepIn); p.Live() != nil || p.LiveErr() == nil ||
		!strings.Contains(p.LiveErr().Error(), "tb.q") {
		t.Fatalf("other sources: %v", p.LiveErr())
	}
	p = open(t, tr, func() (*simdbg.Session, error) {
		return nil, errors.New("no such file")
	})
	p.Entry()
	if p.Move(simdbg.Next); !strings.Contains(p.LiveErr().Error(),
		"no such file") {
		t.Fatalf("no sources: %v", p.LiveErr())
	}
}
