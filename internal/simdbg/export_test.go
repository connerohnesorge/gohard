package simdbg

// CheckpointCycles returns the cycles of the session's checkpoints, in
// order, and the bytes they take.
func (s *Session) CheckpointCycles() ([]int64, int64) {
	out := make([]int64, len(s.cps.cps))
	n := int64(0)
	for i, c := range s.cps.cps {
		out[i] = c.cyc
		n += c.size
	}
	return out, n
}

// Encode makes every stop keep the canonical state of the run.
func (s *Session) Encode() { s.encode = true }

// State is the canonical state at the stop (Session.Encode).
func (s *Stop) State() []byte { return s.state }

// Cycles is the number of kernel cycles the run has executed.
func (s *Session) Cycles() int64 { return s.hist.length() }

// GotoStop moves to the point of st, a stop of another session of the
// same run.
func (s *Session) GotoStop(st *Stop) Result {
	if !st.Boundary {
		return s.Goto(st.Event)
	}
	s.begin()
	s.advance(func() bool { return s.hist.length() >= st.Cycle })
	return s.land(st.point(), hit{reason: ReasonGoto})
}

// Change is one change of the history, for the tests.
type Change struct {
	Path      string
	Time      uint64
	Delta     uint32
	Cycle     int64
	Initial   bool
	Process   int
	Statement int64
}

// History runs to the end and returns every change.
func (s *Session) History() []Change {
	s.begin()
	s.advance(func() bool { return false })
	h := s.hist
	out := make([]Change, len(h.changes))
	for i, c := range h.changes {
		at, delta := h.timeOf(c.cyc)
		out[i] = Change{Path: h.design.Signals[c.sig].Path,
			Time: uint64(at), Delta: delta, Cycle: c.cyc,
			Initial: c.prev < 0, Process: int(c.proc),
			Statement: c.site}
	}
	return out
}

// WhyAt is Why at the end of cycle c.
func (s *Session) WhyAt(path string, c int64) (Cause, bool) {
	s.begin()
	return s.why(s.hist.byPath[path], -1, c)
}

// GotoCycle moves to the end of cycle c, which the run has executed.
func (s *Session) GotoCycle(c int64) *Stop {
	s.begin()
	return s.land(point{c, boundary}, hit{reason: ReasonGoto}).Stop
}
