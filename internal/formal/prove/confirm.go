package prove

import (
	"fmt"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/simrun"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// Confirmation is what a simulation of a witness showed (#96).
type Confirmation struct {
	// OK: the simulation violates the assertion or hits the cover, in
	// step Step of the model or, if the property has no end, at the end.
	OK   bool
	Step int
	// At is the time of that, or of the end of the simulation.
	At trace.Time
	// Why says what happened instead. Excused: the simulation could not
	// be given all of the run, so this is no contradiction.
	Why     string
	Excused bool
	// Early: the simulation has a violation in step Step already. A
	// directive has one that began during the reset there, where it
	// counts from the start, and reports no other after it.
	Early   bool
	Outcome simrun.Outcome
}

// confirm runs the witness of p in the simulator.
func (r *Result) confirm(p *Property, w *Witness, o simrun.Options,
	texts rtl.Texts,
) (*Confirmation, error) {
	sim, err := r.Simulate(p, w, o)
	if err != nil {
		return nil, err
	}
	c := &Confirmation{Outcome: sim}
	c.Excused = len(w.Hidden) > 0
	last := w.Steps - 1
	at, ok := Place(r.Model.Design, p.Srcs, texts)
	if c.Outcome.Trace == nil || !ok {
		c.Why = "the simulation did not run"
		for _, d := range c.Outcome.Diagnostics {
			if d.Severity == diag.Error {
				c.Why += ": " + d.Message
				break
			}
		}
		// What the simulator cannot run is no contradiction.
		c.Excused = c.Excused || slices.ContainsFunc(
			c.Outcome.Diagnostics, func(d diag.Diagnostic) bool {
				return strings.HasPrefix(string(d.Code), "unsupported/")
			})
		return c, nil
	}
	c.At = c.Outcome.Trace.Header.End
	if p.Bus != "" {
		c.bus(w, w.Trace.Header.Testbench+"."+strings.ToLower(p.Bus))
		return c, nil
	}
	var steps []int
	var times []trace.Time
	for _, e := range c.Outcome.Trace.Events {
		hit := e.Kind == trace.CoverHit
		if e.File != at.Path || e.Line != at.Line || hit != p.Cover ||
			!hit && e.Severity < trace.Error {
			continue
		}
		k, ok := c.Outcome.Replay.Step(0, e.Time)
		if !ok {
			continue
		}
		steps, times = append(steps, w.StepOf(k)), append(times, e.Time)
	}
	for i, k := range steps {
		// The settled state after the edge of a step is the one that the
		// next step begins with.
		if k == last || k == last-1 && !p.Edge || p.Loop >= 0 && k >= last {
			c.OK, c.Step, c.At = true, k, times[i]
			return c, nil
		}
	}
	// A directive reports its first violation only, and that may be one
	// during the reset, which the model does not count.
	for i, k := range steps {
		if k <= r.Model.ResetSteps {
			c.OK, c.Step, c.At = true, k, times[i]
			return c, nil
		}
	}
	c.Why = "the simulation of the run passes"
	if len(steps) > 0 {
		c.Why = fmt.Sprintf("the simulation has it in step %d and not %d",
			steps[0], last)
		if p.PSL && len(r.Model.Resets) > 0 && steps[0] < last {
			c.Early, c.Step, c.At = true, steps[0], times[0]
			c.Excused = true
			c.Why += "; it counts from the start, and that one may have " +
				"begun during the reset"
		}
	}
	switch {
	case c.Outcome.Trace.Header.End < w.Trace.Header.End:
		c.Why, c.Excused = "the simulation stopped before the end", true
	case p.Assumed:
		c.Why, c.Excused = "a simulation checks no assumption", true
	case r.Model.Early:
		c.Why, c.Excused = "an input changes together with a clock, and "+
			"only a latch or a register that another one clocks sees it", true
	case len(r.Model.Begin) > 0:
		c.Why, c.Excused = "the declared value of a signal that is no "+
			"register may change "+strings.Join(r.Model.Begin, " or ")+
			" at time 0 there", true
	case len(r.Model.Flickers) > 0:
		c.Why, c.Excused = "signals change one after the other there, "+
			"and the reset of "+strings.Join(r.Model.Flickers, " or ")+
			" may be active for a moment", true
	case p.First && len(r.Model.Resets) > 0:
		c.Why, c.Excused = "it counts from the first clock edge, which "+
			"is during the reset there and after it here", true
	}
	return c, nil
}

// bus looks for the conflict of two drivers: it makes X in the last
// step, or W if both are weak.
func (c *Confirmation) bus(w *Witness, path string) {
	t, last := c.Outcome.Trace, w.Steps-1
	i := slices.IndexFunc(t.Signals,
		func(s trace.Signal) bool { return s.Path == path })
	if i < 0 {
		c.Why, c.Excused = "the simulation does not show "+path, true
		return
	}
	if t.Signals[i].Dir == trace.Inout {
		// The trace gives the resolved value of a port.
		c.Why = "the value of " + path + " is replayed"
		c.Excused = true
		return
	}
	for _, x := range t.Changes {
		if x.Signal != i {
			continue
		}
		k, ok := c.Outcome.Replay.Step(0, x.Time)
		if !ok {
			continue
		}
		unknown := conflict(x.Value)
		switch at := w.StepOf(k); {
		case at < last:
			c.OK = unknown
		case at == last:
			c.OK = c.OK || unknown
		}
		if unknown && w.StepOf(k) <= last {
			c.At = x.Time
		}
	}
	c.Step = last
	if !c.OK {
		c.Why = "the simulation of the run has no conflict"
	}
}

func conflict(v trace.Value) bool {
	if len(v.Elems) > 0 {
		return slices.ContainsFunc(v.Elems, conflict)
	}
	return v.Logic() == 'X' || v.Logic() == 'W'
}
