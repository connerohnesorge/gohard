package replay

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/sim"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// gapError is a value the policy does not let the replay drive.
type gapError struct {
	what, path string
	at         trace.Time
}

func (e *gapError) Error() string {
	return e.what + " " + e.path + " at " + timeText(e.at)
}

// set gives drive its next value.
type set struct {
	drive int
	val   []eval.Value
}

// step is what changes in one cycle.
type step struct {
	at    trace.Time
	delta uint32
	sets  []set
}

// cursor reads the steps of a plan in order, a batch at a time. It holds
// the last value of each drive and no more, so a trace of any length
// can be replayed. Batches are never written again: copies share them.
type cursor struct {
	p     *Plan
	last  [][]eval.Value // of each drive; nil before its first
	batch []step
	// The next read starts at the entries of next and nextDelta.
	next      trace.Time
	nextDelta uint32
	done      bool
	carry     []step     // read, but to be played after next
	at        trace.Time // of the last entry, and its cycle
	delta     uint32
}

// batchEntries is how many entries a cursor reads at once. It is the
// size of a chunk, so a chunk is unpacked about twice.
const batchEntries = trace.DefaultChunkEntries

func newCursor(p *Plan) cursor {
	return cursor{p: p, last: make([][]eval.Value, len(p.drives))}
}

func (c *cursor) clone() cursor {
	x := *c
	x.last = slices.Clone(c.last)
	x.carry = slices.Clip(c.carry)
	return x
}

// fetch reads the next batch: whole cycles, at least batchEntries
// entries if there are as many.
func (c *cursor) fetch() error {
	c.batch, c.carry = slices.Clone(c.carry), nil
	n := 0
	for e, err := range c.p.src.Trace.EntriesFrom(c.next, c.nextDelta) {
		if err != nil {
			return err
		}
		at, delta := e.Pos()
		if n >= batchEntries && (at != c.at || delta != c.delta) {
			c.next, c.nextDelta = at, delta
			c.order()
			return nil
		}
		c.at, c.delta = at, delta
		n++
		if e.IsEvent {
			continue
		}
		for _, i := range c.p.bySig[e.Change.Signal] {
			if err := c.change(i, &e.Change); err != nil {
				return err
			}
		}
	}
	c.done = true
	c.order()
	return nil
}

// change adds the change x of the signal of drive i to the batch.
func (c *cursor) change(i int, x *trace.Change) error {
	d := &c.p.drives[i]
	first := c.last[i] == nil
	if first && (x.Time != c.p.start(d) || x.Delta != 0) {
		return c.p.noStart(d)
	}
	if !first && d.deposit {
		return nil
	}
	v, err := c.p.value(i, c.last[i], x)
	if err != nil || !first && equal(v, c.last[i]) {
		return err
	}
	c.last[i] = v
	if first { // Override.Init
		if c.p.init[i] == nil {
			c.p.init[i] = v
		}
		return nil
	}
	at, delta := c.p.play(d, x.Time), x.Delta
	if n := len(c.batch); n == 0 || c.batch[n-1].at != at ||
		c.batch[n-1].delta != delta {
		c.batch = append(c.batch, step{at: at, delta: delta})
	}
	s := &c.batch[len(c.batch)-1]
	s.sets = append(s.sets, set{i, v})
	return nil
}

// order sorts the batch by playing time: the streams of a sampled trace
// have setup times of their own. What an entry not read yet may precede
// is carried over.
func (c *cursor) order() {
	if !c.p.header.Sampled() {
		return
	}
	slices.SortStableFunc(c.batch, func(a, b step) int {
		return cmp.Compare(a.at, b.at)
	})
	if c.done {
		return
	}
	n, _ := slices.BinarySearchFunc(c.batch, c.next,
		func(s step, t trace.Time) int { return cmp.Compare(s.at, t) })
	c.batch, c.carry = c.batch[:n:n], c.batch[n:]
}

func equal(a, b []eval.Value) bool {
	return slices.EqualFunc(a, b, func(x, y eval.Value) bool {
		return x.I == y.I &&
			math.Float64bits(x.F) == math.Float64bits(y.F)
	})
}

// play is when the replay plays a change at time at on d.
func (p *Plan) play(d *drive, at trace.Time) trace.Time {
	if !p.header.Sampled() || d.edge {
		return at
	}
	s := p.stream(d)
	if slices.ContainsFunc(p.clocks, func(c clock) bool {
		return c.stream == s
	}) {
		return at
	}
	return at + p.src.setup(&p.header.Streams[s])
}

func (p *Plan) stream(d *drive) int {
	return p.src.Trace.Decls().Signals[d.sig].Stream
}

// start is when the trace must have the first value of d.
func (p *Plan) start(d *drive) trace.Time {
	if !p.header.Sampled() {
		return 0
	}
	return p.header.Streams[p.stream(d)].Offset
}

func (p *Plan) noStart(d *drive) *gapError {
	return &gapError{what: "no value for", at: p.start(d),
		path: p.src.Trace.Decls().Signals[d.sig].Path}
}

// value is what drive i plays for x under the gap policy; last is its
// value before, nil for none.
func (p *Plan) value(i int, last []eval.Value, x *trace.Change,
) ([]eval.Value, error) {
	d := &p.drives[i]
	src := p.src.Trace.Decls()
	path := src.Signals[d.sig].Path
	gap := func(what string) error {
		return &gapError{what: what, path: path, at: x.Time}
	}
	const unseen, unknownVal = "no observed value for",
		"an unknown value for"
	all := func(what string) ([]eval.Value, error) {
		switch p.src.Gaps {
		case Hold:
			if last != nil {
				return last, nil
			}
			return nil, gap(what)
		case DriveX:
			out := make([]eval.Value, len(d.types))
			for j, t := range d.types {
				v, ok := unknown(t)
				if !ok {
					return nil, fmt.Errorf("%s has %s at %s, and its "+
						"type has no X", path, what, timeText(x.Time))
				}
				out[j] = v
			}
			return out, nil
		}
		return nil, gap(what)
	}
	if !x.Value.Observed() {
		return all(unseen)
	}
	v, ok := d.conv.Value(x.Value)
	if !ok {
		if metavalue(src, d.sig, x.Value) {
			return all(unknownVal)
		}
		ty := src.SignalType(d.sig)
		return nil, fmt.Errorf("the value %s of %s at %s is none of %s",
			src.FormatValue(ty, x.Value), path, timeText(x.Time),
			p.pathOf[i])
	}
	elems := v.Elems
	if !d.array {
		elems = []trace.Value{v}
	}
	out := make([]eval.Value, len(d.types))
	for j, e := range elems {
		t := d.types[j]
		if d.bits != "" && isMeta(d.bits[e.Int]) {
			switch p.src.Gaps {
			case Fail:
				return nil, gap(unknownVal)
			case Hold:
				if last == nil {
					return nil, gap(unknownVal)
				}
				out[j] = last[j]
				continue
			case DriveX:
				y, ok := unknown(t)
				if !ok {
					return nil, gap(unknownVal)
				}
				out[j] = y
				continue
			}
		}
		y := eval.Value{T: t, I: e.Int}
		if t.Kind == eval.KindFloating {
			y = eval.Value{T: t, F: e.Real}
		}
		y, err := eval.Check(y, t)
		if err != nil {
			return nil, fmt.Errorf("the value of %s at %s: %w", path,
				timeText(x.Time), err)
		}
		out[j] = y
	}
	return out, nil
}

func isMeta(c byte) bool {
	return c == 'U' || c == 'X' || c == 'W' || c == '-'
}

// metavalue reports whether v, of signal sig of t, has a bit that is
// neither 0 nor 1.
func metavalue(t *trace.Trace, sig int, v trace.Value) bool {
	ty := t.SignalType(sig)
	e := ty
	if ty.Kind == trace.Array {
		e = t.ElemType(ty)
	}
	if e.Kind != trace.Logic {
		return false
	}
	bad := func(v trace.Value) bool {
		return isMeta(v.Logic()) || v.Logic() == 'Z'
	}
	if ty.Kind == trace.Array {
		return slices.ContainsFunc(v.Elems, bad)
	}
	return bad(v)
}

// prepare reads the whole trace once: it checks every value against the
// gap policy before anything runs, and finds the initial values and the
// end.
func (p *Plan) prepare() error {
	p.bySig = make([][]int, len(p.src.Trace.Decls().Signals))
	for i := range p.drives {
		s := p.drives[i].sig
		p.bySig[s] = append(p.bySig[s], i)
	}
	p.init = make([][]eval.Value, len(p.drives))
	c := newCursor(p)
	var err error
	for err == nil && !c.done {
		err = c.fetch()
	}
	var gap *gapError
	if err != nil && !errors.As(err, &gap) {
		return err
	}
	// A drive with no first value is an earlier gap than any after its
	// start.
	for i := range p.drives {
		g := p.noStart(&p.drives[i])
		if c.last[i] == nil && (gap == nil && c.done || gap != nil &&
			g.at < gap.at) {
			gap = g
		}
	}
	if gap != nil {
		return gap
	}
	return p.end(&c)
}

// end finds where the run stops.
func (p *Plan) end(c *cursor) error {
	h := &p.header
	if !h.Sampled() {
		p.stop = h.End
		if c.at == h.End {
			p.stopDelta = c.delta
		}
		return nil
	}
	const most = trace.Time(math.MaxInt64)
	for i := range h.Streams {
		st := &h.Streams[i]
		if h.End < st.Offset {
			return fmt.Errorf("the stream %s has no sample", st.Name)
		}
		k := uint64((h.End - st.Offset) / st.Period)
		if h.End > most || st.Period > most-h.End {
			return errors.New("it ends too late")
		}
		p.steps = max(p.steps, k+1)
		p.stop = max(p.stop, st.At(k+1))
		for j := range p.clocks {
			if p.clocks[j].stream == i {
				p.clocks[j].last = k
			}
		}
	}
	return nil
}

// player is the process that plays a plan.
type player struct {
	p     *Plan
	cur   cursor
	i     int      // the next step of cur.batch
	edges []uint64 // of each clock: 2k is the edge of sample k, 2k+1
	// the way back
}

func newPlayer(p *Plan) *player {
	return &player{p: p, cur: newCursor(p),
		edges: make([]uint64, len(p.clocks))}
}

// Clone implements sim.Code.
func (y *player) Clone() sim.Code {
	c := *y
	c.cur = y.cur.clone()
	c.edges = slices.Clone(y.edges)
	return &c
}

// peek returns the cycle in which something changes next, and which
// clock changes in it, -1 for the next step of the trace.
func (y *player) peek() (at trace.Time, delta uint32, clk int, ok bool,
	err error,
) {
	for y.i == len(y.cur.batch) && !y.cur.done {
		if err = y.cur.fetch(); err != nil {
			return at, delta, clk, ok,
				err
		}
		y.i = 0
	}
	clk = -1
	if y.i < len(y.cur.batch) {
		s := &y.cur.batch[y.i]
		at, delta, ok = s.at, s.delta, true
	}
	for j := range y.p.clocks {
		c := &y.p.clocks[j]
		k := y.edges[j]
		if k > 2*c.last {
			continue
		}
		st := &y.p.header.Streams[c.stream]
		t := st.At(k / 2)
		if k%2 == 0 {
			t += c.setup
		} else {
			t += st.Period
		}
		if !ok || t < at {
			at, delta, clk, ok = t, 0, j, true
		}
	}
	return at, delta, clk, ok,
		err
}

// Resume implements sim.Code.
func (y *player) Resume(c *sim.Ctx) (sim.Wait, error) {
	now, cycle := c.Now(), c.Delta()
	wait := func(at trace.Time) (sim.Wait, error) {
		return sim.Wait{HasFor: true, For: int64(at - now)}, nil
	}
	// The cycle this call assigns values for, once assigned is set.
	var at trace.Time
	var delta uint32
	assigned := false
	for {
		if err := c.Budget().Step(1); err != nil {
			return sim.Wait{}, err
		}
		t, d, clk, ok, err := y.peek()
		if err != nil {
			return sim.Wait{}, err
		}
		switch {
		case assigned && (!ok || t != at || d != delta):
			return wait(at)
		case !ok && y.p.stop > now:
			return wait(y.p.stop)
		case !ok && y.p.stopDelta > cycle && y.p.stop == now:
			return wait(now)
		case !ok:
			c.Stop(0, true, sim.SrcRef{})
			return sim.Wait{}, nil
		case t < now || t == now && d <= cycle:
			return sim.Wait{}, errors.New("a replayed value is late")
		case t > now && d > 0:
			return wait(t)
		case t == now && d > cycle+1:
			return wait(now)
		}
		at, delta, assigned = t, d, true
		if err := y.assign(c, clk, int64(t-now)); err != nil {
			return sim.Wait{}, err
		}
	}
}

// assign schedules the change peek returned.
func (y *player) assign(c *sim.Ctx, clk int, after int64) error {
	put := func(t sim.Target, v eval.Value) error {
		return c.Assign(t, []sim.WaveElem{{Value: v, After: after}},
			sim.Mechanism{Transport: true})
	}
	if clk >= 0 {
		x := &y.p.clocks[clk]
		v := x.on
		if y.edges[clk]%2 == 1 {
			v = x.off
		}
		y.edges[clk]++
		return put(x.target, v)
	}
	s := &y.cur.batch[y.i]
	y.i++
	for _, a := range s.sets {
		if err := c.Budget().Step(1); err != nil {
			return err
		}
		if len(a.val) == 0 {
			continue
		}
		if err := put(y.p.drives[a.drive].target, list(a.val)); err != nil {
			return err
		}
	}
	return nil
}

// list is a composite value with the elements v.
func list(v []eval.Value) eval.Value {
	if len(v) == 1 {
		return v[0]
	}
	return eval.Value{E: v}
}
