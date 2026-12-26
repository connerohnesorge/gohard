package simdbg

import (
	"cmp"
	"slices"

	"github.com/connerohnesorge/gohard/v3/internal/sim"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// history is what a run has done so far, by cycle: the changes of
// every signal a trace can hold with what set them, the reports, and
// the counters a replay needs. It answers every question about signal
// values, forwards or backwards, without running anything (#74). A
// live session fills it as its run records its trace (Change, Event);
// a post-mortem session fills it from a finished trace (load).
type history struct {
	trace.Writer // the run's own; nil when loaded from a trace

	h       *hook // of a live run: the statement running now
	design  trace.Design
	types   map[string]int // lookup only
	byPath  map[string]int // lookup only
	recs    []cycle        // recs[c] is the end of cycle c; recs[0] zero
	changes []change
	last    []int32 // per signal: its last change, -1 none
	idx     map[int][]int32
	events  []reported
	glitch  []glitch
	proc    int32 // of Cause, for the next Change
	site    int64
}

// cycle is the state of the run after one kernel cycle
// (sim.Kernel.Cycles).
type cycle struct {
	at     trace.Time
	delta  uint32
	stmts  int64 // statements started so far
	steps  int64 // evaluation steps used so far
	change int   // len(changes)
	event  int   // len(events)
	glitch int   // len(glitch)
}

// change is one value change.
type change struct {
	v    trace.Value
	cyc  int64
	site int64 // the statement that assigned it; 0 not known
	sig  int32
	proc int32 // -1: none (an initial value)
	prev int32 // the signal's change before; -1 none
	mod  bool  // modeled
}

// reported is an assertion violation or report.
type reported struct {
	trace.Event
	cyc  int64
	stmt int64 // the statement that made it; 0: no interpreter process
}

// glitch is a sim/glitch diagnostic.
type glitch struct {
	cyc  int64
	text string
}

func newHistory(h *hook) *history {
	return &history{h: h, recs: make([]cycle, 1), idx: map[int][]int32{}}
}

// Begin implements trace.Writer.
func (h *history) Begin(hd trace.Header, d trace.Design) error {
	h.declare(d)
	return h.Writer.Begin(hd, d)
}

func (h *history) declare(d trace.Design) {
	h.design = d
	h.types, h.byPath = map[string]int{}, map[string]int{}
	for i, t := range d.Types {
		h.types[t.Name] = i
	}
	h.last = make([]int32, len(d.Signals))
	for i, s := range d.Signals {
		h.last[i] = -1
		h.byPath[s.Path] = i
	}
}

// cause is the sim.Options.Cause of the run.
func (h *history) cause(_ int, proc int32, site int64) {
	h.proc, h.site = proc, site
}

// Change implements trace.Writer.
func (h *history) Change(c trace.Change) error {
	h.add(change{v: c.Value, cyc: int64(len(h.recs)), site: h.site,
		sig: int32(c.Signal), proc: h.proc, mod: c.Modeled})
	return h.Writer.Change(c)
}

func (h *history) add(c change) {
	c.prev = h.last[c.sig]
	if c.prev >= 0 && h.changes[c.prev].v.Equal(c.v) {
		return // another field of its record changed
	}
	h.last[c.sig] = int32(len(h.changes))
	h.changes = append(h.changes, c)
}

// Event implements trace.Writer.
func (h *history) Event(e trace.Event) error {
	r := reported{Event: e, cyc: int64(len(h.recs))}
	r.Process--
	if h.h.cyc == r.cyc && h.h.proc == r.Process && h.h.ran == r.cyc {
		r.stmt = h.h.count
	}
	h.events = append(h.events, r)
	return h.Writer.Event(e)
}

// end closes the cycle being filled.
func (h *history) end(c cycle) {
	c.change, c.event, c.glitch = len(h.changes), len(h.events),
		len(h.glitch)
	h.recs = append(h.recs, c)
}

// length is the last cycle that has ended.
func (h *history) length() int64 { return int64(len(h.recs)) - 1 }

// cycleOf is the cycle statement n started in.
func (h *history) cycleOf(n int64) int64 {
	i, _ := slices.BinarySearchFunc(h.recs, n, func(c cycle,
		n int64,
	) int {
		return cmp.Compare(c.stmts, n)
	})
	return int64(i)
}

// index returns the changes of signal sig, in order.
func (h *history) index(sig int) []int32 {
	ix := h.idx[sig]
	done := int32(-1)
	if len(ix) > 0 {
		done = ix[len(ix)-1]
	}
	from := len(ix)
	for i := h.last[sig]; i != done; i = h.changes[i].prev {
		ix = append(ix, i)
	}
	slices.Reverse(ix[from:])
	h.idx[sig] = ix
	return ix
}

// at returns the last change of sig at or before the end of cycle c,
// nil when it has no value yet.
func (h *history) at(sig int, c int64) *change {
	ix := h.index(sig)
	n, _ := slices.BinarySearchFunc(ix, c, func(i int32, c int64) int {
		if h.changes[i].cyc <= c {
			return -1
		}
		return 1
	})
	if n == 0 {
		return nil
	}
	return &h.changes[ix[n-1]]
}

// event returns the change of sig in cycle c, nil when it has none.
// The initial values are no events.
func (h *history) event(sig int, c int64) *change {
	x := h.at(sig, c)
	if x == nil || x.cyc != c || x.prev < 0 {
		return nil
	}
	return x
}

// typeOf returns the type of signal sig and its element type (nil for
// a scalar).
func (h *history) typeOf(sig int) (ty, elem *trace.Type) {
	i, ok := h.types[h.design.Signals[sig].Type]
	if !ok {
		return nil, nil
	}
	ty = &h.design.Types[i]
	if ty.Kind == trace.Array {
		if i, ok := h.types[ty.Elem]; ok {
			elem = &h.design.Types[i]
		}
	}
	return ty, elem
}

// timeOf is the time and delta of cycle c.
func (h *history) timeOf(c int64) (sim.Time, uint32) {
	r := &h.recs[min(c, h.length())]
	return r.at, r.delta
}

// load fills h from a finished trace: a cycle is one (time, delta)
// that has a change or an event.
func (h *history) load(r *trace.Reader) error {
	d := r.Decls()
	h.declare(trace.Design{Types: d.Types, Scopes: d.Scopes,
		Signals: d.Signals, Processes: d.Processes, Names: d.Names})
	open := false
	var cur cycle
	for e, err := range r.Entries() {
		if err != nil {
			return err
		}
		at, delta := e.Pos()
		if open && (at != cur.at || delta != cur.delta) {
			h.end(cur)
		}
		cur, open = cycle{at: at, delta: delta}, true
		if !e.IsEvent {
			c := &e.Change
			h.add(change{v: c.Value, cyc: int64(len(h.recs)),
				sig: int32(c.Signal), proc: int32(c.Process) - 1,
				mod: c.Modeled})
			continue
		}
		ev := reported{Event: e.Event, cyc: int64(len(h.recs))}
		ev.Process--
		h.events = append(h.events, ev)
	}
	if open {
		h.end(cur)
	}
	return nil
}
