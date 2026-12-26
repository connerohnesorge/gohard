// Package simdbg is the time-travel simulation debugger (#68, #74):
// breakpoints on statements and on signals, stepping forward and back
// through the statements, processes, delta cycles and time steps of
// one testbench run, what set a value, and the state at each stop
// (time, the call stack and variables of every process, the signals).
// `gohard dap` serves it over the Debug Adapter Protocol
// (internal/dap).
//
// A run is a pure function of its options and seed (P1), so a point of
// it, a number of kernel cycles and a statement count, names one
// state. The session runs the testbench once, one whole cycle at a
// time, only as far as a move needs, and never stops it inside a
// cycle: the head. The head records the trace, exactly the one a run
// without the debugger records, and the history: every change with the
// statement that assigned it. Every Interval cycles it leaves a
// checkpoint (simrun.Checkpoint, checkpoint.go).
//
// A move first finds its target. Data breakpoints, reports and the
// steps by delta cycle or time are found in the history without
// running anything; a statement is found by the hook (hook.go) as the
// head advances, or by replaying cycles the head has passed. Then the
// session lands on it, whether the target is ahead or behind: it
// resumes the latest checkpoint before the target, replays to it and
// halts there (elab.ErrHalted), keeps the state and throws the replay
// away. So the state a move back lands on is the state a move forward
// lands on. Moves and replays run under the run's own budgets, so
// every one ends (P7).
//
// Statements of pure functions, which the evaluator runs, are not
// stops: a breakpoint there is not verified and stepping steps over
// their calls.
package simdbg

import (
	"maps"
	"slices"

	"github.com/connerohnesorge/gohard/v3/internal/coverage"
	"github.com/connerohnesorge/gohard/v3/internal/cst"
	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/elab"
	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
	"github.com/connerohnesorge/gohard/v3/internal/sim"
	"github.com/connerohnesorge/gohard/v3/internal/simrun"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// Move is a debugger command that moves the run to another stop.
type Move uint8

// The moves. Every move also stops at a statement on a breakpoint
// line, and at a watch or alarm, it meets first.
const (
	// Continue runs to the next breakpoint, watch or alarm.
	Continue Move = iota + 1
	// Next runs to the next statement of the stopped process at the
	// same or an outer call depth (step over).
	Next
	// StepIn runs to the next statement of the stopped process.
	StepIn
	// StepOut runs to the next statement of the stopped process in
	// a caller; in the process's own statements it is Next.
	StepOut
	// StepBack goes back to the last earlier statement of the
	// stopped process at the same or an outer call depth (Next
	// backwards), or to the first statement of the run.
	StepBack
	// ReverseContinue goes back to the last earlier breakpoint, watch
	// or alarm, or to the first statement of the run.
	ReverseContinue
)

// Granularity is what a Next, StepIn, StepOut or StepBack steps by.
type Granularity uint8

// The granularities. A step by any but ByStatement is not bound to the
// stopped process: Next, StepIn and StepOut are the same.
const (
	// ByStatement steps by the statements of the stopped process, or,
	// between two cycles, where no process runs, of any process.
	ByStatement Granularity = iota
	// ByProcess steps to where a process resumes: the first statement
	// it executes there.
	ByProcess
	// ByDelta steps to the end of a delta cycle, after its processes
	// have run: of this one, or of the next when already there.
	ByDelta
	// ByTime steps to the end of a time step: its last delta cycle.
	ByTime
)

var granularities = [...]string{"statement", "process", "delta", "time"}

func (g Granularity) String() string {
	if int(g) < len(granularities) {
		return granularities[g]
	}
	return "granularity"
}

// ParseGranularity returns the granularity called s.
func ParseGranularity(s string) (Granularity, bool) {
	i := slices.Index(granularities[:], s)
	return Granularity(max(i, 0)), i >= 0
}

// The reasons a move stops, as the Debug Adapter Protocol names them.
const (
	ReasonEntry      = "entry"
	ReasonStep       = "step"
	ReasonBreakpoint = "breakpoint"
	ReasonGoto       = "goto"
	ReasonData       = "data breakpoint"
	ReasonException  = "exception"
)

// Stop is the state of the run at one statement, before it executes,
// or at the end of a cycle, when no process runs.
type Stop struct {
	// Event is the statement count: the statement is the Event-th
	// the run started (1 is the first). At the end of a cycle it is
	// the last one started.
	Event int64
	// Cycle is the kernel cycle the statement runs in, or the one that
	// ended (sim.Kernel.Cycles). Boundary reports the latter.
	Cycle    int64
	Boundary bool
	Time     sim.Time
	Delta    uint32
	// Process is the index in the model of the process running the
	// statement, Src the statement's place and Depth the number of
	// frames of the process (1 in its own statements). At the end of a
	// cycle Process is the one that set the value a watch hit on, or
	// the one of the stop before, Src where it waits and Depth 0.
	Process int
	Src     sim.SrcRef
	Depth   int
	// Threads are the processes the interpreter runs, in model
	// order, with their call stacks.
	Threads []Thread
	// Signals are the signals with their values (elab.At.Signals).
	Signals []elab.Value
	// state is the canonical state of the run (tests, Session.encode).
	state []byte
}

// Thread is one process at a stop.
type Thread struct {
	// Process is the index in the model; Path the process's path.
	Process int
	Path    string
	// Frames is the call stack, innermost first; empty before the
	// process starts and after it ends.
	Frames []elab.Frame
}

// Thread returns the thread of process p (nil when the interpreter
// does not run it).
func (s *Stop) Thread(p int) *Thread {
	i, ok := slices.BinarySearchFunc(s.Threads, p, func(t Thread,
		p int,
	) int {
		return t.Process - p
	})
	if !ok {
		return nil
	}
	return &s.Threads[i]
}

func (s *Stop) point() point {
	if s.Boundary {
		return point{s.Cycle, boundary}
	}
	return point{s.Cycle, s.Event}
}

// Result is where a move ended.
type Result struct {
	// Stop is the stop the move reached (nil when it did not stop).
	Stop *Stop
	// Reason is why it stopped (Reason*), Text what a watch or alarm
	// says about it and Watches the IDs of the watches that hit.
	Reason  string
	Text    string
	Watches []int
	// Ended reports that the run ended before a stop
	// (Session.Outcome).
	Ended bool
	// Cancelled reports that Options.Cancelled stopped the move: the
	// session is still where it was.
	Cancelled bool
}

// Cost is what a move ran: replays from a checkpoint and kernel
// cycles, whole ones and those halted part-way. Both are functions of
// the run and the moves.
type Cost struct {
	// Restores counts the checkpoints resumed.
	Restores int
	// Replayed counts the whole kernel cycles replayed and Halted the
	// cycles halted at a statement. Advanced counts the cycles the run
	// itself went on.
	Replayed, Halted, Advanced int64
}

// Session is one testbench run under the debugger. It is not safe
// for concurrent use.
type Session struct {
	h      *hook
	hist   *history
	model  *sim.Model
	design *elab.Design
	opts   simrun.Options

	head    *simrun.Running
	running *simrun.Running // the head or replay being run or read
	cps     store
	// near are the checkpoints a long replay left on its way to the
	// last stop, anchor the one at the start of the stop's cycle.
	near   []checkpoint
	anchor checkpoint

	stop  *Stop
	ended bool
	out   simrun.Outcome
	watch watcher
	cost  Cost
	polls int
	diags int // the head's diagnostics seen so far
	// srcs are the places of statements Why found, sigs the model's
	// signals by path and parts the trace signals of each (cause.go).
	srcs  map[int64]sim.SrcRef // lookup only
	sigs  map[string]int       // lookup only
	parts [][]int
	// encode keeps the canonical state in every Stop (tests).
	encode bool

	// bps are the breakpoint lines; bpOf caches, per statement run,
	// whether its line is one (lookup only).
	bps  map[srcLine]bool
	bpOf map[*sema.SeqStmt]bool
	// lines are the lines of the statements that stop, by path.
	lines map[string][]int
}

// Start elaborates o.Testbench the way simrun.Start does (o.Hook,
// o.Tap, o.Cause, o.Stream and o.Coverage are the session's) and
// returns the session before the run's first statement. When the run
// ends at once (elaboration failed), the session has already ended
// (Outcome).
func Start(o simrun.Options) *Session {
	return StartBudget(o, DefaultBudget)
}

// StartBudget is Start with the most bytes the session's checkpoints
// may take, as simrun.Checkpoint.Size counts them
// (debug.checkpoint_bytes).
func StartBudget(o simrun.Options, budget int64) *Session {
	s := &Session{bps: map[srcLine]bool{},
		bpOf: map[*sema.SeqStmt]bool{}, cps: store{limit: budget}}
	s.h = &hook{s: s}
	s.hist = newHistory(s.h)
	o.Coverage, o.Stream = false, nil
	// A replay reads the files the run read, edited since or not.
	o.Env.FS = env.NewSnapshot(o.Env.FS)
	s.opts = o
	o.Hook = s.h
	o.Tap = func(w trace.Writer) trace.Writer {
		s.hist.Writer = w
		return s.hist
	}
	o.Cause = s.hist.cause
	s.head = simrun.Start(o)
	if s.head.Done() {
		s.out, s.ended = s.head.Outcome(), true
		return s
	}
	s.design = s.head.Design()
	s.model = s.head.Outcome().Model
	s.lines = statementLines(o.Result, s.design)
	s.cps.add(newCheckpoint(0, s.head))
	return s
}

// Model is the elaborated model (nil when elaboration failed).
func (s *Session) Model() *sim.Model { return s.model }

// Stop is the current stop (nil before the first one and after the
// run ended).
func (s *Session) Stop() *Stop { return s.stop }

// Scopes are the hierarchy scopes of the model.
func (s *Session) Scopes() []trace.Scope {
	if s.model == nil {
		return nil
	}
	return s.model.Scopes
}

// Cost is what the last move ran.
func (s *Session) Cost() Cost { return s.cost }

// Outcome is the outcome of the run once a move reached its end.
func (s *Session) Outcome() (simrun.Outcome, bool) {
	if !s.ended {
		return simrun.Outcome{}, false
	}
	return s.out, true
}

// Lines returns the lines of path (project-relative, slash) where a
// statement that can stop starts, in order: the sequential statements
// of processes and of the subprograms the interpreter runs, and the
// concurrent assignments, assertions and procedure calls.
func (s *Session) Lines(path string) []int { return s.lines[path] }

// SetBreakpoints replaces the breakpoints of path with lines and
// reports for each whether a statement starts on it (verified).
func (s *Session) SetBreakpoints(path string, lines []int) []bool {
	for k := range s.bps {
		if k.path == path {
			delete(s.bps, k)
		}
	}
	clear(s.bpOf)
	ok := make([]bool, len(lines))
	for i, l := range lines {
		_, ok[i] = slices.BinarySearch(s.lines[path], l)
		if ok[i] {
			s.bps[srcLine{path, l}] = true
		}
	}
	return ok
}

// Signal finds the signal called name (SignalRef) as the process at
// the current stop sees it: below scopes, innermost first, before the
// rest of the design. It needs the run to have started (Entry).
func (s *Session) Signal(name string, scopes []string) (SignalRef,
	error,
) {
	s.initialize()
	return s.hist.find(name, scopes)
}

// NewWatch builds a data breakpoint for SetWatches (history.newWatch):
// on every event of signal when condition is "", else on an event that
// leaves condition true at the end of its delta cycle; when signal is
// "", where condition becomes true.
func (s *Session) NewWatch(id int, signal, condition string,
	scopes []string,
) (*Watch, error) {
	s.initialize()
	return s.hist.newWatch(id, signal, condition, scopes)
}

// SetWatches replaces the data breakpoints.
func (s *Session) SetWatches(ws []*Watch) { s.watch.watches = ws }

// SetAlarms replaces the reports and diagnostics that stop a move.
// Alarms.Race runs the testbench at two seeds to find the race, once.
func (s *Session) SetAlarms(a Alarms) {
	if a.Race && s.watch.races == nil && s.model != nil {
		s.watch.races = s.findRaces()
	}
	s.watch.alarms = a
}

// findRaces returns the point the run at the session's seed first
// differs from the run at seed 0 (at seed 1 for seed 0), as sim/race
// reports it.
func (s *Session) findRaces() []hit {
	o := s.opts
	o.Hook, o.Tap, o.Cause = nil, nil, nil
	other := uint64(0)
	if o.Seed == 0 {
		other = 1
	}
	d, r, ok := simrun.FindRace(o, [2]uint64{o.Seed, other})
	if !ok {
		return []hit{}
	}
	// The end of the last cycle at or before the difference.
	h := hit{at: point{0, boundary}, reason: ReasonException,
		text: d.Message, proc: -1}
	if !s.advance(func() bool {
		at, delta := s.hist.timeOf(s.hist.length())
		return at > r.Now || at == r.Now && delta > r.Delta
	}) {
		return nil // cancelled: look again next time
	}
	for c := s.hist.length(); c >= 1; c-- {
		at, delta := s.hist.timeOf(c)
		if at < r.Now || at == r.Now && delta <= r.Delta {
			h.at.cyc = c
			break
		}
	}
	return []hit{h}
}

// advance runs the head until done reports true or the run ends; false
// when cancelled.
func (s *Session) advance(done func() bool) bool {
	for !s.head.Done() && !done() {
		if !s.step(0, nil) {
			return false
		}
	}
	return true
}

// initialize runs the first cycle, which declares the signals.
func (s *Session) initialize() {
	if s.model != nil && s.hist.length() == 0 {
		s.step(0, nil)
	}
}

// here is where the session is: before cycle 1 at the start, after
// everything at the end.
func (s *Session) here() point {
	switch {
	case s.ended:
		return point{s.hist.length() + 1, 0}
	case s.stop == nil:
		return point{0, boundary}
	}
	return s.stop.point()
}

// begin starts a move.
func (s *Session) begin() {
	s.cost, s.polls = Cost{}, 0
}

// Entry moves to the run's first statement. After the run ended, it
// does nothing.
func (s *Session) Entry() Result {
	if s.ended {
		return Result{Ended: true}
	}
	s.begin()
	return s.entry()
}

// entry lands on the first statement, or, in a run without one, on the
// end of the first cycle.
func (s *Session) entry() Result {
	if !s.advance(func() bool {
		return s.hist.recs[s.hist.length()].stmts > 0
	}) {
		return s.cancelled()
	}
	if s.hist.recs[s.hist.length()].stmts == 0 {
		return s.land(point{1, boundary}, plain(ReasonEntry))
	}
	return s.land(point{s.hist.cycleOf(1), 1}, plain(ReasonEntry))
}

// Goto moves to statement count n, forward or back: the state there
// is the state any move that reaches n gives. A count past the end of
// the run ends it.
func (s *Session) Goto(n int64) Result {
	if s.ended || n < 1 {
		return Result{Ended: s.ended}
	}
	s.begin()
	if !s.advance(func() bool {
		return s.hist.recs[s.hist.length()].stmts >= n
	}) {
		return s.cancelled()
	}
	if s.hist.recs[s.hist.length()].stmts < n {
		return s.end()
	}
	return s.land(point{s.hist.cycleOf(n), n}, plain(ReasonGoto))
}

// GotoTime moves to the end of the last delta cycle at or before delta
// of time at, forward or back.
func (s *Session) GotoTime(at sim.Time, delta uint32) Result {
	if s.model == nil {
		return Result{Ended: true}
	}
	s.begin()
	past := func(c int64) bool {
		t, d := s.hist.timeOf(c)
		return t > at || t == at && d > delta
	}
	if !s.advance(func() bool { return past(s.hist.length()) }) {
		return s.cancelled()
	}
	c := s.hist.length()
	for c > 1 && past(c) {
		c--
	}
	return s.land(point{c, boundary}, plain(ReasonGoto))
}

// Last moves to the end of the last cycle of the run, whose files are
// closed and whose reports are all made: the place to go back from.
func (s *Session) Last() Result {
	if s.model == nil {
		return Result{Ended: true}
	}
	s.begin()
	if !s.advance(func() bool { return false }) {
		return s.cancelled()
	}
	return s.land(point{s.hist.length(), boundary},
		hit{reason: ReasonGoto, text: "end of the run", proc: -1})
}

// Move runs move m from the current stop, stepping by statements.
// Before the first stop, Continue runs to the first breakpoint and
// every other move goes to the first statement. After the run ended,
// a move forward does nothing and a move back goes on from the end,
// unless the run never started.
func (s *Session) Move(m Move) Result { return s.Step(m, ByStatement) }

// Step runs move m by granularity g, which Continue and
// ReverseContinue ignore.
func (s *Session) Step(m Move, g Granularity) Result {
	back := m == StepBack || m == ReverseContinue
	if s.model == nil || s.ended && !back {
		return Result{Ended: true}
	}
	s.begin()
	if s.stop == nil && !s.ended && m != Continue {
		return s.entry()
	}
	q := query{only: -1}
	switch m {
	case Continue, ReverseContinue:
	case Next, StepIn, StepOut, StepBack:
		s.stepQuery(&q, m, g)
	default:
		return Result{Stop: s.stop}
	}
	if back {
		return s.backward(q)
	}
	return s.forward(q)
}

// query is what a move looks for besides breakpoints and watches.
type query struct {
	// stmt accepts a statement; only names the one process whose
	// statements it accepts, -1 for any. When it is -1 every cycle
	// with a statement has one stmt accepts, its first.
	stmt pred
	only int
	// end accepts the end of a cycle.
	end func(c int64) bool
}

func (s *Session) stepQuery(q *query, m Move, g Granularity) {
	switch g {
	case ByProcess:
		q.stmt = func(e event) (string, bool) {
			return ReasonStep, e.first
		}
	case ByDelta:
		q.end = func(int64) bool { return true }
	case ByTime:
		q.end = s.settled
	default:
		if s.stop == nil || s.stop.Boundary {
			q.stmt = func(event) (string, bool) {
				return ReasonStep, true
			}
			return
		}
		p, d := s.stop.Process, s.stop.Depth
		q.only = p
		if m == StepOut && d > 1 {
			d--
		}
		q.stmt = func(e event) (string, bool) {
			return ReasonStep, e.proc == p &&
				(e.depth <= d || m == StepIn)
		}
	}
}

// settled reports whether cycle c is the last of its time step. The
// caller has run the cycle after it.
func (s *Session) settled(c int64) bool {
	return c == s.hist.length() ||
		s.hist.recs[c+1].at != s.hist.recs[c].at
}

// accept is the predicate of a move: q's statements and the
// breakpoints; nil when it stops at no statement.
func (s *Session) accept(q query) pred {
	if len(s.bps) == 0 {
		return q.stmt
	}
	return func(e event) (string, bool) {
		if q.stmt != nil {
			if why, ok := q.stmt(e); ok {
				return why, true
			}
		}
		return ReasonBreakpoint, e.bp
	}
}

// forward moves to the first point after the current one that q, a
// breakpoint or a watch accepts, or to the end of the run.
func (s *Session) forward(q query) Result {
	from := s.here()
	ok := s.accept(q)
	c := from.cyc
	if from.n == boundary {
		c++
	}
	// r replays the cycles the head has passed, up to at.
	var r *simrun.Running
	at := int64(0)
	for ; ; c++ {
		lo := int64(0)
		if c == from.cyc {
			lo = from.n
		}
		h := s.hist
		found := int64(0)
		switch {
		case c > h.length():
			if s.head.Done() {
				return s.end()
			}
			if !s.step(lo, ok) {
				return s.cancelled()
			}
			found = s.h.found
			r = nil
		case ok != nil && h.recs[c].stmts > max(lo, h.recs[c-1].stmts):
			if r == nil {
				b := s.best(c - 1)
				r, at = s.resume(b), b.cyc
			}
			for ; at < c; at++ {
				if !s.replay(r, at+1, func() {
					if at+1 == c {
						s.h.find(lo, ok, true)
					}
				}) {
					return s.cancelled()
				}
			}
			found = s.h.found
		}
		why := hit{reason: s.h.reason}
		// A glitch shows, and a time step ends, when the next cycle
		// starts.
		if c == s.hist.length() && !s.head.Done() &&
			(q.end != nil || s.watch.alarms.Glitch) {
			if !s.step(0, nil) {
				return s.cancelled()
			}
		}
		if x, hit := s.watch.after(s.hist, c, from); hit &&
			(found == 0 || x.at.n <= found) {
			return s.land(x.at, x)
		}
		if found > 0 {
			return s.land(point{c, found}, why)
		}
		if q.end != nil && q.end(c) {
			return s.land(point{c, boundary}, plain(ReasonStep))
		}
	}
}

// backward moves to the last point before the current one that q, a
// breakpoint or a watch accepts, or to the first statement.
func (s *Session) backward(q query) Result {
	from := s.here()
	ok := s.accept(q)
	last := min(from.cyc, s.hist.length())
	best := hit{}
	if q.stmt != nil && len(s.bps) == 0 {
		// The step itself is near: find it first, then the watches
		// between it and here.
		n, done := s.scanSteps(from, q)
		if !done {
			return s.cancelled()
		}
		best = n
		ok = nil
	}
	if q.end != nil || !s.watch.idle() {
		for c := last; c >= 1 && c >= best.at.cyc; c-- {
			x, found := s.watch.before(s.hist, c, from)
			if e := (point{c, boundary}); q.end != nil &&
				e.compare(from) < 0 && q.end(c) &&
				(!found || x.at.n < boundary) {
				x, found = hit{at: e, reason: ReasonStep,
					proc: -1}, true
			}
			if found {
				if x.at.compare(best.at) >= 0 {
					best = x
				}
				break
			}
		}
	}
	if ok != nil {
		n, done := s.scanBlocks(from, best.at, ok)
		if !done {
			return s.cancelled()
		}
		if n.at.cyc > 0 {
			best = n
		}
	}
	if best.at.cyc == 0 {
		return s.entry()
	}
	return s.land(best.at, best)
}

// scanSteps finds the last statement before from that q accepts, one
// cycle at a time: the cycles its process ran in, which the kernel
// knows (sim.Kernel.LastRun), or, for any process, the last one with a
// statement. So it replays from a checkpoint to one cycle, and lands
// from there. false: cancelled.
func (s *Session) scanSteps(from point, q query) (hit, bool) {
	h := s.hist
	hi := from.n
	for c := from.cyc; c >= 1; hi = boundary {
		if c <= h.length() && h.recs[c].stmts > h.recs[c-1].stmts &&
			hi > h.recs[c-1].stmts+1 {
			n, why, ok := s.scan(c, hi, q.stmt)
			if !ok {
				return hit{}, false
			}
			if n > 0 {
				return hit{at: point{c, n}, reason: why}, true
			}
		}
		if q.only < 0 || c > h.length() {
			c--
			continue
		}
		if c == 1 {
			break
		}
		a, ok := s.anchorAt(c - 1)
		if !ok {
			return hit{}, false
		}
		c = a.cp.Frozen().Kernel().LastRun(q.only)
	}
	return hit{}, true
}

// scan finds the last statement of cycle c below hi that ok accepts,
// and leaves the anchor at the start of c. false: cancelled.
func (s *Session) scan(c, hi int64, ok pred) (int64, string, bool) {
	a, done := s.anchorAt(c - 1)
	if !done {
		return 0, "", false
	}
	if !s.replay(s.resume(a), c, func() {
		s.h.find(0, ok, true)
		s.h.last, s.h.to = true, hi
	}) {
		return 0, "", false
	}
	return s.h.found, s.h.reason, true
}

// scanBlocks finds the last statement between lo and hi (excluded)
// that ok accepts, replaying the intervals between checkpoints from
// the latest back. false: cancelled.
func (s *Session) scanBlocks(hi, lo point, ok pred) (hit, bool) {
	h := s.hist
	for end := min(hi.cyc, h.length()); end > 0 && end >= lo.cyc; {
		b := s.best(end - 1)
		r := s.resume(b)
		out := hit{}
		for c := b.cyc + 1; c <= end; c++ {
			if !s.replay(r, c, func() {
				if c < lo.cyc {
					return
				}
				s.h.find(0, ok, c == end)
				s.h.last = true
				if c == lo.cyc {
					s.h.from = lo.n
				}
				if c == hi.cyc {
					s.h.to = hi.n
				}
			}) {
				return hit{}, false
			}
			if s.h.found > 0 {
				out = hit{at: point{c, s.h.found}, reason: s.h.reason}
			}
		}
		if out.at.cyc > 0 {
			return out, true
		}
		end = b.cyc
	}
	return hit{}, true
}

// step runs the head one cycle and records it; the hook looks for a
// statement after count from that ok accepts (nil: none). It returns
// false, without running, when cancelled.
func (s *Session) step(from int64, ok pred) bool {
	if s.poll() {
		return false
	}
	h, c := s.hist, s.hist.length()+1
	s.h.begin(c, h.recs[c-1].stmts)
	s.h.find(from, ok, false)
	s.running = s.head
	k := s.head.Kernel()
	s.head.Step(1)
	s.cost.Advanced++
	ds := k.DiagnosticsSince(s.diags)
	s.diags += len(ds)
	for _, d := range ds {
		if d.Code == diag.SimGlitch {
			h.glitch = append(h.glitch, glitch{c - 1, d.Message})
		}
	}
	h.end(cycle{at: k.Now(), delta: k.Delta(), stmts: s.h.count,
		steps: k.Steps()})
	if s.head.Done() {
		s.out = s.head.Outcome()
	} else if c%Interval == 0 {
		s.cps.add(newCheckpoint(c, s.head))
		size := s.cps.size
		for _, n := range s.near {
			size += n.size
		}
		if size > s.cps.limit {
			s.near = nil
		}
	}
	return true
}

// resume starts a replay from checkpoint c.
func (s *Session) resume(c checkpoint) *simrun.Running {
	s.cost.Restores++
	return c.cp.Resume()
}

// replay runs r, which has run the cycles before c, one more cycle;
// set may set the hook up. It returns false when cancelled.
func (s *Session) replay(r *simrun.Running, c int64, set func()) bool {
	if s.poll() {
		return false
	}
	s.h.begin(c, s.hist.recs[c-1].stmts)
	if set != nil {
		set()
	}
	// A replay of the cycle a budget ran out in may go on past where
	// the run stopped, as the caches are full (sim.Kernel.SetSteps).
	s.h.to = min(s.h.to, s.hist.recs[c].stmts+1)
	s.running = r
	r.Step(1)
	if s.h.halted {
		s.cost.Halted++
		return true
	}
	s.cost.Replayed++
	if !r.Done() {
		r.Kernel().SetSteps(s.hist.recs[c].steps)
	}
	return true
}

// poll reports whether the move is cancelled, asking every
// simrun.Slice cycles.
func (s *Session) poll() bool {
	s.polls++
	return (s.polls-1)%simrun.Slice == 0 && s.opts.Cancelled != nil &&
		s.opts.Cancelled()
}

func (s *Session) cancelled() Result {
	return Result{Stop: s.stop, Cancelled: true}
}

// end is the result of a move that reached the end of the run.
func (s *Session) end() Result {
	s.stop, s.ended = nil, true
	return Result{Ended: true}
}

// best is the latest checkpoint at or before the end of cycle c.
func (s *Session) best(c int64) checkpoint {
	b := before(s.cps.cps, c, checkpoint{})
	b = before(s.near, c, b)
	if s.anchor.cp != nil {
		b = before([]checkpoint{s.anchor}, c, b)
	}
	return b
}

// anchorAt makes the anchor the run after cycle c, one the run has
// passed, and returns it. A replay over more than one interval, where
// the checkpoints are thinned, leaves checkpoints on its way, spaced
// like those of the store as seen from c, when they fit the budget:
// the next moves back start from them. false: cancelled.
func (s *Session) anchorAt(c int64) (checkpoint, bool) {
	b := s.best(c)
	if b.cyc == c {
		s.anchor = b
		return b, true
	}
	r := s.resume(b)
	var near []checkpoint
	size := s.cps.size
	to := c / Interval
	leave := to-b.cyc/Interval >= 2
	for at := b.cyc + 1; at <= c; at++ {
		if !s.replay(r, at, nil) {
			return checkpoint{}, false
		}
		if !leave || at == c || at%Interval != 0 ||
			!keeps(to, at/Interval, 1) {
			continue
		}
		n := newCheckpoint(at, r)
		if size += n.size; size > s.cps.limit {
			leave = false
			continue
		}
		near = append(near, n)
	}
	if near != nil {
		s.near = near
	}
	s.anchor = newCheckpoint(c, r)
	return s.anchor, true
}

// land moves the session to p, in a cycle the head has run, for the
// reason in why.
func (s *Session) land(p point, why hit) Result {
	st, ok := s.stopAt(p)
	if !ok {
		return s.cancelled()
	}
	if st.Boundary {
		st.Process = why.proc
		if st.Thread(st.Process) == nil && s.stop != nil {
			st.Process = s.stop.Process
		}
		if st.Thread(st.Process) == nil && len(st.Threads) > 0 {
			st.Process = st.Threads[0].Process
		}
		if t := st.Thread(st.Process); t != nil && len(t.Frames) > 0 {
			st.Src = t.Frames[0].Src
		}
	}
	s.stop, s.ended = st, false
	return Result{Stop: st, Reason: why.reason, Text: why.text,
		Watches: why.ids}
}

// stopAt returns the state at p without moving the session. false:
// cancelled.
func (s *Session) stopAt(p point) (*Stop, bool) {
	if p.n == boundary {
		r := s.head
		if p.cyc < s.hist.length() {
			a, ok := s.anchorAt(p.cyc)
			if !ok {
				return nil, false
			}
			r = a.cp.Frozen()
		}
		s.running = r
		st := s.capture(elab.Inspect(s.design, r.Kernel()))
		st.Cycle, st.Boundary = p.cyc, true
		st.Event = s.hist.recs[p.cyc].stmts
		return st, true
	}
	a, ok := s.anchorAt(p.cyc - 1)
	if !ok || !s.replay(s.resume(a), p.cyc, func() {
		s.h.find(p.n-1, func(event) (string, bool) {
			return "", true
		}, true)
		s.h.keep = true
	}) {
		return nil, false
	}
	return s.h.stop, true
}

// statementLines returns, by path, the lines where a statement that
// stops starts: those of the units coverage covers (coverage.Units).
func statementLines(r *sema.Result, d *elab.Design) map[string][]int {
	set := map[string]map[int]bool{} // lookup only
	add := func(f *sema.File, n cst.Node) {
		if n.IsZero() {
			return
		}
		l, _ := f.Lines.LineCol(n.Span().Start)
		if set[f.Path] == nil {
			set[f.Path] = map[int]bool{}
		}
		set[f.Path][l] = true
	}
	var seq func(f *sema.File, ss []*sema.SeqStmt)
	seq = func(f *sema.File, ss []*sema.SeqStmt) {
		for _, st := range ss {
			add(f, st.Node)
			for _, br := range st.Branches {
				seq(f, br.Body)
			}
			seq(f, st.Else)
			for _, a := range st.Alts {
				seq(f, a.Body)
			}
			seq(f, st.Body)
		}
	}
	var conc func(f *sema.File, ss []*sema.Stmt)
	conc = func(f *sema.File, ss []*sema.Stmt) {
		for _, st := range ss {
			switch st.Kind {
			case sema.StmtProcess:
				seq(f, st.Seq)
				continue
			case sema.StmtOther:
				switch st.Node.Kind() {
				case cst.KindConcurrentSimpleSignalAssign,
					cst.KindConcurrentConditionalSignalAssign,
					cst.KindConcurrentSelectedSignalAssign,
					cst.KindConcurrentAssertionStmt,
					cst.KindConcurrentProcedureCallStmt:
					add(f, st.Node)
				}
				continue
			}
			conc(f, st.Body)
			for _, a := range st.Alts {
				conc(f, a.Body)
			}
		}
	}
	if d != nil {
		for _, u := range coverage.Units(r, d.Top) {
			f := u.File
			if f == nil || f.Lines == nil {
				continue
			}
			conc(f, u.Body)
			for _, x := range u.Decls {
				if x.Kind.IsSubprogram() &&
					x.Node.Kind() == cst.KindSubprogramBody &&
					elab.Interpreted(x) {
					seq(f, x.Seq)
				}
			}
		}
	}
	out := make(map[string][]int, len(set))
	for _, p := range slices.Sorted(maps.Keys(set)) {
		out[p] = slices.Sorted(maps.Keys(set[p]))
	}
	return out
}
