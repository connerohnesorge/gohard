package diff

import (
	"iter"

	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// side reads one of the traces.
type side struct {
	r    *trace.Reader
	t    *trace.Trace // declarations
	pull func() (trace.Entry, error, bool)
	stop func()
	head trace.Entry
	ok   bool
	err  error
	cur  []current
}

// current is the last change of a signal.
type current struct {
	set bool
	trace.Change
}

func newSide(r *trace.Reader) *side {
	s := &side{r: r, t: r.Decls(),
		cur: make([]current, len(r.Decls().Signals))}
	s.pull, s.stop = iter.Pull2(r.Entries())
	s.advance()
	return s
}

func (s *side) advance() {
	s.head, s.err, s.ok = s.pull()
	if s.err != nil {
		s.ok = false
	}
}

func (s *side) peek() (*trace.Entry, bool) { return &s.head, s.ok }

// step gives f the changes of the time step at, in order.
func (s *side) step(at trace.Time, f func(*trace.Change)) error {
	for s.ok {
		if t, _ := s.head.Pos(); t != at {
			break
		}
		if !s.head.IsEvent {
			f(&s.head.Change)
		}
		s.advance()
	}
	return s.err
}

func (s *side) apply(c *trace.Change) {
	s.cur[c.Signal] = current{true, *c}
}

func (s *side) process(p int) (path, src string) {
	if p <= 0 {
		return "", ""
	}
	x := &s.t.Processes[p-1]
	return x.Path, x.Src
}

// side describes the change c of signal sig, shown with value v.
func (s *side) side(sig int, c *trace.Change, v trace.Value) Side {
	x := Side{Signal: s.t.Signals[sig].Path, Time: c.Time, Delta: c.Delta,
		Modeled: c.Modeled,
		Value:   s.t.FormatValue(s.t.SignalType(sig), v)}
	x.Process, x.Src = s.process(c.Process)
	return x
}
