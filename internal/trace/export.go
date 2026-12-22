package trace

import (
	"iter"
	"slices"
)

// Exporter converts a native trace into a viewer format. The same
// trace always gives the same bytes on every platform.
type Exporter interface {
	// Name is the --format value, such as "vcd".
	Name() string
	Export(t *Trace) ([]byte, error)
	// ExportSteps is Export of the settled steps of a trace, given
	// its declarations: a trace that is not all in memory (#73).
	ExportSteps(decls *Trace, steps Steps) ([]byte, error)
}

// Settled is a signal's settled value at one time.
type Settled struct {
	Signal int
	Value  Value
}

// Step holds the settled values that differ from the previous step, in
// signal order.
type Step struct {
	Time    Time
	Changes []Settled
}

// Steps are settled steps in time order, ending after the first error.
type Steps = iter.Seq2[Step, error]

// Settle returns, for each time with changes, the value each signal
// settles on after the last delta of that time, keeping only the
// signals whose settled value differs from their previous one. A value
// that changes and changes back within one time step (a zero-width
// glitch) does not appear. Steps are in time order; a time whose
// settled values all equal the previous ones is omitted.
func Settle(t *Trace) []Step {
	var steps []Step
	for st := range t.steps() {
		steps = append(steps, st)
	}
	return steps
}

func (t *Trace) steps() Steps {
	return settle(len(t.Signals), func(yield func(Change, error) bool) {
		for i := range t.Changes {
			if !yield(t.Changes[i], nil) {
				return
			}
		}
	})
}

// settle is Settle of the changes cs of n signals. It keeps the changes
// of one time step and one value per signal.
func settle(n int, cs iter.Seq2[Change, error]) Steps {
	return func(yield func(Step, error) bool) {
		cur, next := make([]Value, n), make([]Value, n)
		set, touched := make([]bool, n), make([]bool, n)
		var step []int
		var at Time
		flush := func() bool {
			slices.Sort(step)
			st := Step{Time: at}
			for _, s := range step {
				touched[s] = false
				if set[s] && cur[s].Equal(next[s]) {
					continue
				}
				cur[s], set[s] = next[s], true
				st.Changes = append(st.Changes,
					Settled{Signal: s, Value: next[s]})
			}
			step = step[:0]
			return len(st.Changes) == 0 || yield(st, nil)
		}
		for c, err := range cs {
			if err != nil {
				yield(Step{}, err)
				return
			}
			if c.Time != at && !flush() {
				return
			}
			at = c.Time
			if !touched[c.Signal] {
				touched[c.Signal] = true
				step = append(step, c.Signal)
			}
			next[c.Signal] = c.Value
		}
		flush()
	}
}

// Export converts the trace of r with x, reading it chunk by chunk.
func Export(x Exporter, r *Reader) ([]byte, error) {
	return x.ExportSteps(r.t, r.Steps())
}

// ExportTrace converts t with x.
func ExportTrace(x Exporter, t *Trace) ([]byte, error) {
	return x.ExportSteps(t, t.steps())
}

// StepReader reads Steps one at a time. Close it.
type StepReader struct {
	next func() (Step, error, bool)
	stop func()
	step Step
	ok   bool
	err  error
}

// ReadSteps returns a StepReader at the first step of steps.
func ReadSteps(steps Steps) *StepReader {
	next, stop := iter.Pull2(steps)
	r := &StepReader{next: next, stop: stop}
	r.Next()
	return r
}

// Peek returns the current step; false after the last one or an error.
func (r *StepReader) Peek() (Step, bool) { return r.step, r.ok }

// Next moves to the next step.
func (r *StepReader) Next() {
	r.step, r.err, r.ok = r.next()
	if r.err != nil {
		r.ok = false
		r.stop()
	}
}

// Err returns the error that ended the steps.
func (r *StepReader) Err() error { return r.err }

// Close releases r.
func (r *StepReader) Close() { r.stop() }
