package simdbg

import (
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/elab"
	"github.com/connerohnesorge/gohard/v3/internal/sim"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// Cause is what gave a signal the value it has at a stop.
type Cause struct {
	Signal string
	// Value is the signal's value, Before the one it had before ("" for
	// the initial value).
	Value, Before string
	// Time, Delta and Cycle are when it took the value.
	Time  sim.Time
	Delta uint32
	Cycle int64
	// Initial reports that the signal never changed: it has its
	// initial value.
	Initial bool
	// Process is the index of the process that assigned or forced the
	// value and Path its path; -1 and "" when none is known (an initial
	// value, or a force in a finished trace).
	Process int
	Path    string
	// Modeled reports a value a simulation.models stand-in drives.
	Modeled bool
	// Statement is the count of the statement that assigned the value,
	// a target of Goto; 0 when it is not known.
	Statement int64
	// Src is the assignment, or the process when Statement is 0, or
	// the signal's declaration for an initial value.
	Src sim.SrcRef
	// Reads are the causes of the signals the process reads, as they
	// were when the statement ran (Cone).
	Reads []Cause
}

// Why returns what gave the signal the value it has at the current
// stop: who drove it, and when it last changed. ok is false before the
// signal has a value, or when cancelled.
func (s *Session) Why(r SignalRef) (Cause, bool) {
	s.begin()
	return s.why(r.sig, r.elem, min(s.here().cyc, s.hist.length()))
}

func (s *Session) why(sig, elem int, c int64) (Cause, bool) {
	out, ok := s.hist.why(sig, elem, c)
	if !ok {
		return out, false
	}
	switch {
	case out.Initial:
		if m := s.modelSignal(out.Signal); m >= 0 {
			out.Src = s.model.Signals[m].Src
		}
		return out, true
	case out.Process < 0:
		return out, true
	}
	p := &s.model.Processes[out.Process]
	out.Path, out.Src, out.Modeled = p.Path, p.Src, out.Modeled ||
		p.Modeled
	if n := out.Statement; n > 0 {
		src, ok := s.statementAt(n)
		if !ok {
			return out, false
		}
		out.Src = src
	}
	return out, true
}

// why finds the last change of sig, or of its element elem, up to the
// end of cycle c.
func (h *history) why(sig, elem int, c int64) (Cause, bool) {
	x := h.at(sig, c)
	if x == nil {
		return Cause{}, false
	}
	for elem >= 0 && x.prev >= 0 && !changed(h, sig, elem, x.cyc) {
		x = &h.changes[x.prev]
	}
	ty, et := h.typeOf(sig)
	name := h.design.Signals[sig].Path
	part := func(v trace.Value) string { return image(ty, et, v) }
	if elem >= 0 {
		name += "(" + strconv.Itoa(int(h.design.Signals[sig].Index(elem))) + ")"
		part = func(v trace.Value) string {
			if elem >= len(v.Elems) {
				return ""
			}
			return image(et, nil, v.Elems[elem])
		}
	}
	at, delta := h.timeOf(x.cyc)
	out := Cause{Signal: name, Value: part(x.v), Time: at, Delta: delta,
		Cycle: x.cyc, Initial: x.prev < 0, Process: int(x.proc),
		Modeled: x.mod, Statement: x.site}
	if x.prev >= 0 {
		out.Before = part(h.changes[x.prev].v)
	}
	return out, true
}

// statementAt is the place of statement n, which the run has started.
// false: cancelled.
func (s *Session) statementAt(n int64) (sim.SrcRef, bool) {
	if src, ok := s.srcs[n]; ok {
		return src, true
	}
	c := s.hist.cycleOf(n)
	b := s.best(c - 1)
	r := s.resume(b)
	var src sim.SrcRef
	for at := b.cyc + 1; at <= c; at++ {
		if !s.replay(r, at, func() {
			if at == c {
				s.h.find(n-1, func(e event) (string, bool) {
					src = e.src
					return "", true
				}, true)
			}
		}) {
			return src, false
		}
	}
	if s.srcs == nil {
		s.srcs = map[int64]sim.SrcRef{}
	}
	s.srcs[n] = src
	return src, true
}

// modelSignal is the model's signal at the path of a trace signal,
// which may be a field of a record; -1 when there is none.
func (s *Session) modelSignal(path string) int {
	if s.sigs == nil {
		s.sigs = map[string]int{}
		for i := range s.model.Signals {
			if s.model.Signals[i].Implicit == sim.ImplicitNone {
				s.sigs[s.model.Signals[i].Path] = i
			}
		}
	}
	for {
		if i, ok := s.sigs[path]; ok {
			return i
		}
		// Go up from a field, or from an element of an array of
		// records.
		sep := "."
		if strings.HasSuffix(path, ")") {
			sep = "("
		}
		k := strings.LastIndex(path, sep)
		if k < 0 {
			return -1
		}
		path = path[:k]
	}
}

// The bounds of a Cone (P7).
const (
	MaxConeDepth = 16
	MaxConeNodes = 1024
)

// Cone is Why with, down to depth levels, the causes of the signals
// the process that set the value reads (elab.Reads): the path back to
// a root cause. A change already in the cone is not expanded again. At
// most MaxConeNodes causes are returned.
func (s *Session) Cone(r SignalRef, depth int) (Cause, bool) {
	s.begin()
	nodes := 1
	seen := map[[2]int64]bool{}
	var expand func(c *Cause, depth int) bool
	expand = func(c *Cause, depth int) bool {
		if depth <= 0 || c.Process < 0 {
			return true
		}
		// The process read its signals when the statement ran, or, when
		// that is not known, in the cycle before.
		// A postponed process runs at the start of the cycle its
		// assignments may take effect in.
		at := c.Cycle - 1
		if c.Statement > 0 {
			at = min(at, s.hist.cycleOf(c.Statement))
		}
		for _, sig := range elab.Reads(s.design, s.head.Kernel(),
			c.Process) {
			for _, i := range s.traced(int(sig)) {
				x := s.hist.at(i, at)
				if x == nil || nodes >= MaxConeNodes {
					continue
				}
				nodes++
				y, ok := s.why(i, -1, at)
				if !ok {
					return false
				}
				if k := [2]int64{int64(i), x.cyc}; !seen[k] {
					seen[k] = true
					if !expand(&y, depth-1) {
						return false
					}
				}
				c.Reads = append(c.Reads, y)
			}
		}
		return true
	}
	c, ok := s.why(r.sig, r.elem, min(s.here().cyc, s.hist.length()))
	if !ok {
		return c, false
	}
	ok = expand(&c, min(depth, MaxConeDepth))
	return c, ok
}

// traced returns the trace signals of model signal m: itself, or the
// fields of a record.
func (s *Session) traced(m int) []int {
	if s.parts == nil {
		s.parts = make([][]int, len(s.model.Signals))
		for i := range s.hist.design.Signals {
			k := s.modelSignal(s.hist.design.Signals[i].Path)
			if k >= 0 {
				s.parts[k] = append(s.parts[k], i)
			}
		}
	}
	return s.parts[m]
}
