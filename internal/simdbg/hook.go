package simdbg

import (
	"github.com/connerohnesorge/gohard/v2/internal/elab"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/sim"
)

// event is one statement a run starts.
type event struct {
	n     int64 // its statement count
	proc  int
	depth int
	first bool // the first its process starts in this cycle
	bp    bool // on a breakpoint line
	src   sim.SrcRef
}

// pred reports whether a move stops at a statement, and why.
type pred func(event) (string, bool)

// hook is the session's elab.DebugHook: it counts the statements of
// the cycle being run and looks for the one a move stops at. While the
// run itself advances it only looks; it halts replays, which are
// thrown away.
type hook struct {
	s *Session
	// cyc is the cycle being run, count the statements started so far,
	// the last by process proc in cycle ran.
	cyc, count, ran int64
	proc            int

	// from and to bound the counts accept is asked about (both
	// excluded); nil accepts nothing.
	from, to int64
	accept   pred
	last     bool // find the last one, not the first
	halt     bool // halt at the first one, or at to
	keep     bool // keep the state of the statement found first
	halted   bool

	found  int64 // 0: none
	reason string
	stop   *Stop
}

var _ elab.DebugHook = (*hook)(nil)

// begin prepares the hook for cycle cyc, before which count statements
// have started: it only counts until find is called.
func (h *hook) begin(cyc, count int64) {
	*h = hook{s: h.s, cyc: cyc, count: count, proc: -1}
}

// find makes the hook look for the first statement after from that p
// accepts.
func (h *hook) find(from int64, p pred, halt bool) {
	h.from, h.to, h.accept, h.halt = from, boundary, p, halt
}

// Stmt implements sema.StmtHook: the statements of the pure functions
// the evaluator runs are not stops.
func (h *hook) Stmt(*sema.SeqStmt) {}

// Branch implements sema.StmtHook.
func (h *hook) Branch(*sema.SeqStmt, int) {}

// ProcStmt implements elab.DebugHook.
func (h *hook) ProcStmt(st *sema.SeqStmt, at *elab.At) bool {
	if h.halted {
		// A halted process does not run on; if anything did, it halts
		// again at once.
		return true
	}
	h.count++
	at.SetSite(h.count)
	p := at.Process()
	first := h.ran != h.cyc || h.proc != p
	h.ran, h.proc = h.cyc, p
	if h.accept == nil || h.count <= h.from ||
		h.found > 0 && !h.last {
		return false
	}
	if h.count >= h.to {
		h.halted = h.halt
		return h.halted
	}
	src := at.Src()
	reason, ok := h.accept(event{n: h.count, proc: p,
		depth: at.Depth(), first: first, bp: h.s.isBP(st, src),
		src: src})
	if !ok {
		return false
	}
	h.found, h.reason = h.count, reason
	if h.last {
		return false
	}
	if h.keep {
		h.stop = h.s.capture(at)
		h.stop.Event, h.stop.Cycle = h.count, h.cyc
	}
	h.halted = h.halt
	return h.halted
}

// capture is the state at the statement at, or between two cycles
// (elab.Inspect).
func (s *Session) capture(at *elab.At) *Stop {
	st := &Stop{Time: at.Now(), Delta: at.Delta(),
		Process: at.Process(), Src: at.Src(), Depth: at.Depth(),
		Signals: at.Signals()}
	for i, p := range s.model.Processes {
		if fr, ok := at.Frames(i); ok {
			st.Threads = append(st.Threads, Thread{Process: i,
				Path: p.Path, Frames: fr})
		}
	}
	if s.encode {
		st.state = s.running.AppendState(nil)
	}
	return st
}

// srcLine is a line of a project file.
type srcLine struct {
	path string
	line int
}

// isBP reports whether the statement st at src is on a breakpoint
// line.
func (s *Session) isBP(st *sema.SeqStmt, src sim.SrcRef) bool {
	if len(s.bps) == 0 {
		return false
	}
	bp, ok := s.bpOf[st]
	if !ok {
		bp = s.bps[srcLine{src.Path, src.Line}]
		s.bpOf[st] = bp
	}
	return bp
}
