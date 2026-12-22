package simdbg

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/elab"
	"github.com/connerohnesorge/gohard/v2/internal/sim"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// ErrNoCode is what a post-mortem session without a simulation behind
// it answers a request that needs the code of the processes.
var ErrNoCode = errors.New("this trace holds signals only: step by " +
	"delta or time")

// Post is a post-mortem session (#74): a finished trace, of a
// simulation, a hardware capture or a formal counterexample, under the
// debugger's moves. Its cycles are the (time, delta) points where the
// trace has a change or a report. Moving through time, data
// breakpoints and Why read the trace alone. The first step into code
// (by statement or process) of the trace of a simulation or a replay
// runs the live session to its end, checks that it recorded this very
// trace, and goes on in it.
type Post struct {
	hist  *history
	hd    trace.Header
	stop  *Stop
	watch watcher
	procs []Thread // the trace's processes, with their place

	// start starts the live session of the trace's run; nil when there
	// is none.
	start func() (*Session, error)
	live  *Session
	err   error
	// bps are the breakpoints to set in the live session.
	bps []postLines
}

type postLines struct {
	path  string
	lines []int
}

// Open loads the finished trace r. live, which may be nil, starts a
// session of the run that recorded it.
func Open(r *trace.Reader, live func() (*Session, error)) (*Post,
	error,
) {
	p := &Post{hist: newHistory(nil), hd: r.Header(), start: live}
	if err := p.hist.load(r); err != nil {
		return nil, err
	}
	if p.hist.length() == 0 {
		return nil, errors.New("the trace has no change and no report")
	}
	for i, x := range p.hist.design.Processes {
		src, _ := srcOf(x.Src)
		p.procs = append(p.procs, Thread{Process: i, Path: x.Path,
			Frames: []elab.Frame{{Name: x.Path[strings.LastIndexByte(
				x.Path, '.')+1:], Src: src}}})
	}
	if len(p.procs) == 0 {
		// A capture has no process: one thread shows its signals.
		p.procs = []Thread{{Path: p.hd.Testbench,
			Frames: []elab.Frame{{Name: p.hd.Testbench}}}}
	}
	return p, nil
}

// srcOf is the first place of a trace's src field.
func srcOf(s string) (sim.SrcRef, bool) {
	ps, err := trace.ParseSrc(s)
	if err != nil || len(ps) == 0 {
		return sim.SrcRef{}, false
	}
	x := ps[0]
	return sim.SrcRef{Path: x.File, Line: x.Line, Col: x.Col,
		EndLine: x.EndLine, EndCol: x.EndCol}, true
}

// Live is the session the post-mortem went on in, nil before a step
// into code. LiveErr is why that failed.
func (p *Post) Live() *Session { return p.live }

// LiveErr is why the last step into code did not happen.
func (p *Post) LiveErr() error { return p.err }

// Scopes are the scopes of the trace's design.
func (p *Post) Scopes() []trace.Scope { return p.hist.design.Scopes }

// Stop is the current stop.
func (p *Post) Stop() *Stop {
	if p.live != nil {
		return p.live.Stop()
	}
	return p.stop
}

// Cost is what the last move ran: nothing before a step into code.
func (p *Post) Cost() Cost {
	if p.live != nil {
		return p.live.Cost()
	}
	return Cost{}
}

// Outcome reports no outcome: a post-mortem session never ends by
// itself.
func (p *Post) Outcome() (simrun.Outcome, bool) {
	return simrun.Outcome{}, false
}

// SetBreakpoints keeps the lines for the live session: a trace has no
// statements, so none is verified before a step into code.
func (p *Post) SetBreakpoints(path string, lines []int) []bool {
	if p.live != nil {
		return p.live.SetBreakpoints(path, lines)
	}
	p.bps = slices.DeleteFunc(p.bps, func(b postLines) bool {
		return b.path == path
	})
	p.bps = append(p.bps, postLines{path, slices.Clone(lines)})
	return make([]bool, len(lines))
}

// Signal is Session.Signal.
func (p *Post) Signal(name string, scopes []string) (SignalRef, error) {
	if p.live != nil {
		return p.live.Signal(name, scopes)
	}
	return p.hist.find(name, scopes)
}

// NewWatch is Session.NewWatch.
func (p *Post) NewWatch(id int, signal, condition string,
	scopes []string,
) (*Watch, error) {
	if p.live != nil {
		return p.live.NewWatch(id, signal, condition, scopes)
	}
	return p.hist.newWatch(id, signal, condition, scopes)
}

// SetWatches is Session.SetWatches. The watches made before the step
// into code are made again for the live session.
func (p *Post) SetWatches(ws []*Watch) {
	p.watch.watches = ws
	if p.live == nil {
		return
	}
	var out []*Watch
	for _, w := range ws {
		if w.of != p.live.hist {
			var err error
			w, err = p.live.NewWatch(w.ID, w.signal, w.condition,
				w.scopes)
			if err != nil {
				continue // a signal the trace has, the run has too
			}
		}
		out = append(out, w)
	}
	p.live.SetWatches(out)
}

// SetAlarms is Session.SetAlarms. A trace holds no diagnostics, so the
// glitch and race alarms stop only after a step into code.
func (p *Post) SetAlarms(a Alarms) {
	p.watch.alarms = a
	if p.live != nil {
		p.live.SetAlarms(a)
	}
}

// Why is Session.Why from the trace alone: the process that drove the
// value, not the statement.
func (p *Post) Why(r SignalRef) (Cause, bool) {
	if p.live != nil {
		r, err := p.live.Signal(r.Path, nil)
		if err != nil {
			return Cause{}, false
		}
		return p.live.Why(r)
	}
	out, ok := p.hist.why(r.sig, r.elem, p.here())
	if ok && out.Process >= 0 {
		x := &p.hist.design.Processes[out.Process]
		out.Path, out.Modeled = x.Path, out.Modeled || x.Modeled
		out.Src, _ = srcOf(x.Src)
	}
	return out, ok
}

// Cone is Session.Cone; before a step into code it is Why, as a trace
// does not say what a process reads.
func (p *Post) Cone(r SignalRef, depth int) (Cause, bool) {
	if p.live == nil {
		return p.Why(r)
	}
	r, err := p.live.Signal(r.Path, nil)
	if err != nil {
		return Cause{}, false
	}
	return p.live.Cone(r, depth)
}

func (p *Post) here() int64 {
	if p.stop == nil {
		return 0
	}
	return p.stop.Cycle
}

// Entry moves to the first point of the trace.
func (p *Post) Entry() Result {
	if p.live != nil {
		return p.live.Entry()
	}
	return p.land(1, plain(ReasonEntry))
}

// Last moves to the last point of the trace.
func (p *Post) Last() Result {
	if p.live != nil {
		return p.live.Last()
	}
	c, why := p.hist.length(), plain(ReasonGoto)
	why.text = "end of the trace"
	if x, ok := p.watch.after(p.hist, c, point{}); ok {
		// No move meets what stops here: say it now.
		why.text, why.proc = why.text+"; "+x.text, x.proc
	}
	return p.land(c, why)
}

// Goto moves to statement n, which only a live session has.
func (p *Post) Goto(n int64) Result {
	if !p.enter() {
		return Result{Stop: p.stop}
	}
	return p.live.Goto(n)
}

// GotoTime is Session.GotoTime.
func (p *Post) GotoTime(at sim.Time, delta uint32) Result {
	if p.live != nil {
		return p.live.GotoTime(at, delta)
	}
	c := p.hist.length()
	for ; c > 1; c-- {
		t, d := p.hist.timeOf(c)
		if t < at || t == at && d <= delta {
			break
		}
	}
	return p.land(c, plain(ReasonGoto))
}

// Move is Session.Move.
func (p *Post) Move(m Move) Result { return p.Step(m, ByStatement) }

// Step is Session.Step. A move forward past the end stops at the last
// point. A step by statement or process goes on in the live session;
// when there is none it does not move, and LiveErr says why.
func (p *Post) Step(m Move, g Granularity) Result {
	p.err = nil
	if p.live == nil && p.stop == nil && m != Continue {
		return p.Entry()
	}
	steps := m != Continue && m != ReverseContinue
	if p.live == nil && steps && (g == ByStatement || g == ByProcess) &&
		!p.enter() {
		return Result{Stop: p.stop}
	}
	if p.live != nil {
		r := p.live.Step(m, g)
		if r.Ended {
			r = p.live.Last()
		}
		return r
	}
	d, from := int64(1), point{p.here(), boundary}
	if m == StepBack || m == ReverseContinue {
		d = -1
	}
	n := p.hist.length()
	for c := from.cyc + d; c >= 1 && c <= n; c += d {
		if x, ok := p.watch.after(p.hist, c, point{}); ok {
			return p.land(c, x)
		}
		if steps && (g == ByDelta || c == n ||
			p.hist.recs[c+1].at != p.hist.recs[c].at) {
			return p.land(c, plain(ReasonStep))
		}
	}
	if d < 0 {
		return p.Entry()
	}
	return p.Last()
}

// land moves to the end of cycle c.
func (p *Post) land(c int64, why hit) Result {
	h := p.hist
	at, delta := h.timeOf(c)
	st := &Stop{Cycle: c, Boundary: true, Time: at, Delta: delta,
		Process: max(why.proc, 0), Threads: p.procs}
	if why.proc < 0 && p.stop != nil {
		st.Process = p.stop.Process
	}
	if st.Process < len(p.procs) {
		st.Src = p.procs[st.Process].Frames[0].Src
	}
	for i := range h.design.Signals {
		x := h.at(i, c)
		if x == nil {
			continue
		}
		ty, et := h.typeOf(i)
		st.Signals = append(st.Signals, elab.Value{
			Name: h.design.Signals[i].Path, Type: h.design.Signals[i].Type,
			Value: image(ty, et, x.v)})
	}
	p.stop, p.err = st, nil
	return Result{Stop: st, Reason: why.reason, Text: why.text,
		Watches: why.ids}
}

// enter starts the live session at the current point.
func (p *Post) enter() bool {
	if p.live != nil {
		return true
	}
	p.err = ErrNoCode
	if p.start == nil ||
		p.hd.Source != trace.Sim && p.hd.Source != trace.Replay {
		return false
	}
	s, err := p.start()
	if err != nil {
		p.err = fmt.Errorf("simulating the trace again: %w", err)
		return false
	}
	// The whole trace is checked, wherever the stop is: one that was cut
	// short is right up to its end.
	if r := s.Last(); r.Cancelled {
		p.err = errors.New("simulating the trace again was cancelled")
		return false
	}
	if err := p.same(s); err != nil {
		p.err = err
		return false
	}
	at, delta := p.hist.timeOf(max(1, p.here()))
	if r := s.GotoTime(at, delta); r.Stop == nil {
		p.err = errors.New("the simulation does not reach the trace")
		return false
	}
	p.live, p.err = s, nil
	for _, b := range p.bps {
		s.SetBreakpoints(b.path, b.lines)
	}
	p.SetWatches(p.watch.watches)
	s.SetAlarms(p.watch.alarms)
	return true
}

// same checks that the run of s, which is over, recorded the trace:
// every change, every report and the end. The sources, the
// configuration and gohard are then those that recorded it.
func (p *Post) same(s *Session) error {
	h, l := p.hist, s.hist
	differ := func(what string, t sim.Time) error {
		return fmt.Errorf("the simulation differs from the trace at "+
			"%s, %d fs: the sources, the seed, the configuration or "+
			"gohard changed since it was recorded", what, uint64(t))
	}
	last, lastDelta := h.timeOf(h.length())
	cut := false
	// next reports whether the trace and the run agree on having an
	// entry; one of the run in or after the trace's last cycle shows that the
	// trace was cut.
	next := func(in, live bool, t sim.Time, d uint32) (more, ok bool) {
		if !in && live && (t > last || t == last && d >= lastDelta) {
			cut, live = true, false
		}
		return in, in == live
	}
	for i := range h.design.Signals {
		path := h.design.Signals[i].Path
		k, ok := l.byPath[path]
		if !ok {
			return differ(path, 0)
		}
		a, b := h.index(i), l.index(k)
		for n := 0; ; n++ {
			x, xt, xd := h.nth(a, n)
			y, yt, yd := l.nth(b, n)
			more, ok := next(x != nil, y != nil, yt, yd)
			switch {
			case !ok && !more:
				return differ(path, yt)
			case !ok || more && yt > xt:
				return differ(path, xt)
			case more && (xt != yt || xd != yd || !x.v.Equal(y.v)):
				return differ(path, yt)
			}
			if !more {
				break
			}
		}
	}
	for n := 0; n < len(h.events) || n < len(l.events); n++ {
		var x, y reported
		if n < len(h.events) {
			x = h.events[n]
		}
		if n < len(l.events) {
			y = l.events[n]
		}
		more, ok := next(n < len(h.events), n < len(l.events), y.Time,
			y.Delta)
		if !ok || more && (x.Time != y.Time || x.Delta != y.Delta ||
			x.Kind != y.Kind || x.Severity != y.Severity ||
			x.Message != y.Message) {
			return differ("a report", max(x.Time, y.Time))
		}
		if !more {
			break
		}
	}
	if end := s.out.End; cut || end > p.hd.End {
		return fmt.Errorf("the trace is cut short: its last record is "+
			"at %d fs, delta %d, and the run has more, up to %d fs; "+
			"debug the testbench or its repro file instead",
			uint64(last), lastDelta, uint64(end))
	} else if end < p.hd.End {
		return differ("the end of the run", end)
	}
	return nil
}

// nth is change n of a signal's list ix, with its time and delta; nil
// past the end.
func (h *history) nth(ix []int32, n int) (*change, sim.Time, uint32) {
	if n >= len(ix) {
		return nil, 0, 0
	}
	x := &h.changes[ix[n]]
	at, delta := h.timeOf(x.cyc)
	return x, at, delta
}
