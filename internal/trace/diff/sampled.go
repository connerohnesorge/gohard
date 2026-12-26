package diff

import (
	"fmt"
	"slices"

	"github.com/connerohnesorge/gohard/v3/internal/trace"
	"github.com/connerohnesorge/gohard/v3/internal/trace/tracemap"
)

// sampler steps one trace from clock edge to clock edge.
type sampler struct {
	s     *side
	touch func(sig int)
	// The clock: a signal with BitsOf bits, or if sig < 0 a stream.
	sig, stream int
	bits        string
	from, to    byte
	level       byte // of the clock; 0 before its first value
	// The changes of the time step of the last edge, which the values
	// at the edge do not have.
	after []trace.Change
	n     uint64
}

// next moves to the next edge, leaving the values just before it.
func (x *sampler) next() (trace.Time, bool, error) {
	if x.sig < 0 {
		st := &x.s.t.Header.Streams[x.stream]
		at := st.At(x.n)
		if at > x.s.t.Header.End || at < st.Offset {
			return 0, false, nil
		}
		for {
			e, ok := x.s.peek()
			if !ok {
				break
			}
			t, _ := e.Pos()
			if t > at {
				break
			}
			if err := x.s.step(t, x.apply); err != nil {
				return 0, false, err
			}
		}
		x.n++
		return at, true, x.s.err
	}
	for {
		for i := range x.after {
			x.apply(&x.after[i])
		}
		x.after = x.after[:0]
		e, ok := x.s.peek()
		if !ok {
			return 0, false, x.s.err
		}
		at, _ := e.Pos()
		old := x.level
		err := x.s.step(at, func(c *trace.Change) {
			x.after = append(x.after, *c)
			if c.Signal == x.sig && c.Value.Observed() {
				x.level = tracemap.Strong(
					tracemap.Bits(x.bits, c.Value)[0])
			}
		})
		if err != nil {
			return 0, false, err
		}
		if old == x.from && x.level == x.to {
			x.n++
			return at, true, nil
		}
	}
}

func (x *sampler) apply(c *trace.Change) {
	x.s.apply(c)
	x.touch(c.Signal)
}

// clock finds the clock, which has one of names, in a trace.
func (d *differ) clock(s *side, names []string) (*sampler, error) {
	x := &sampler{s: s, sig: -1, from: '0', to: '1'}
	if d.o.Falling {
		x.from, x.to = '1', '0'
	}
	for _, n := range names {
		for i := range s.t.Header.Streams {
			if tracemap.Canon(s.t.Header.Streams[i].Name) == n {
				x.stream = i
				return x, nil
			}
		}
	}
	if !s.t.Header.Sampled() {
		for _, n := range names {
			i, ok := s.t.Lookup(n)
			if !ok {
				continue
			}
			ty := s.t.SignalType(i)
			x.sig, x.bits = i, tracemap.BitsOf(ty, s.t.ElemType(ty))
			if ty.Kind == trace.Array || x.bits == "" {
				return nil, fmt.Errorf("%s is no clock: its type is %s",
					n, ty.Name)
			}
			return x, nil
		}
	}
	return nil, fmt.Errorf("trace %s has no clock %s",
		s.t.Header.Testbench, names[0])
}

// clockNames are the paths the clock may have in the traces.
func (d *differ) clockNames() []string {
	name := tracemap.Canon(d.o.Clock)
	names := []string{name}
	add := func(n string) {
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	if m := d.o.Map; m != nil {
		add(m.Path(name))
		add(m.Reverse().Path(name))
		for _, c := range m.Clocks {
			if c.Net == name || c.Stream == name {
				add(c.Stream)
				add(c.Net)
			}
		}
	}
	for i := range d.pairs {
		x := d.a.t.Signals[d.pairs[i].a].Path
		y := d.b.t.Signals[d.pairs[i].b].Path
		if x == name || y == name {
			add(x)
			add(y)
		}
	}
	return names
}

// sampled compares the values at the edges of the clock.
func (d *differ) sampled() error {
	names := d.clockNames()
	x, err := d.clock(d.a, names)
	if err != nil {
		return err
	}
	y, err := d.clock(d.b, names)
	if err != nil {
		return err
	}
	if err := d.sameClock(x, y); err != nil {
		return err
	}
	if err := d.widths(x, y); err != nil {
		return err
	}
	for {
		at, okA, err := x.next()
		if err != nil {
			return err
		}
		_, okB, err := y.next()
		if err != nil {
			return err
		}
		if !okA || !okB {
			break
		}
		d.rep.SamplesA, d.rep.SamplesB = x.n, y.n
		if err := d.compare(at, x.n-1); err != nil {
			return err
		}
	}
	common := min(x.n, y.n)
	for _, s := range []*sampler{x, y} {
		for {
			_, ok, err := s.next()
			if err != nil {
				return err
			}
			if !ok {
				break
			}
		}
	}
	d.rep.SamplesA, d.rep.SamplesB = x.n, y.n
	if common == 0 {
		return fmt.Errorf("the clock %s has %d edges in one trace and %d "+
			"in the other", names[0], x.n, y.n)
	}
	if x.n == y.n || x.sig < 0 || y.sig < 0 {
		return nil // a capture sees only a part of a run
	}
	a, b := d.rep.EndA, d.rep.EndB
	return d.report(Divergence{Kind: End, Time: min(a, b), Sample: common,
		A: Side{Time: a}, B: Side{Time: b}})
}

// sameClock drops the pairs with a signal of another stream.
func (d *differ) sameClock(x, y *sampler) error {
	kept := d.pairs[:0]
	for _, p := range d.pairs {
		sa, sb := &d.a.t.Signals[p.a], &d.b.t.Signals[p.b]
		if x.sig < 0 && sa.Stream != x.stream ||
			y.sig < 0 && sb.Stream != y.stream {
			d.rep.Skipped = append(d.rep.Skipped, Skip{A: sa.Path,
				B: sb.Path, Reason: "sampled by another clock"})
			continue
		}
		kept = append(kept, p)
	}
	d.pairs = kept
	onlyA, onlyB := d.rep.OnlyA, d.rep.OnlyB
	if err := d.index(); err != nil {
		return err
	}
	x.touch = func(sig int) { d.touch(d.ofA[sig]) }
	y.touch = func(sig int) { d.touch(d.ofB[sig]) }
	d.rep.OnlyA, d.rep.OnlyB = onlyA, onlyB
	return nil
}
