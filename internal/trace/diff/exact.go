package diff

import (
	"cmp"
	"slices"
	"strconv"

	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// cycle is what one trace records in one delta cycle.
type cycle struct {
	old     map[int]current // of the changed signals, before the cycle
	changed []int
	events  []trace.Event
}

func (s *side) cycle(at trace.Time, delta uint32) (cycle, error) {
	c := cycle{old: map[int]current{}}
	for s.ok {
		if t, n := s.head.Pos(); t != at || n != delta {
			break
		}
		if s.head.IsEvent {
			c.events = append(c.events, s.head.Event)
		} else {
			i := s.head.Change.Signal
			c.old[i] = s.cur[i]
			c.changed = append(c.changed, i)
			s.apply(&s.head.Change)
		}
		s.advance()
	}
	return c, s.err
}

// exact compares every delta cycle.
func (d *differ) exact() error {
	for {
		at, delta, ok, err := d.next()
		if err != nil {
			return err
		}
		if !ok {
			return d.ends()
		}
		a, err := d.a.cycle(at, delta)
		if err != nil {
			return err
		}
		b, err := d.b.cycle(at, delta)
		if err != nil {
			return err
		}
		if err := d.changes(at, delta, &a, &b); err != nil {
			return err
		}
		if err := d.events(at, delta, a.events, b.events); err != nil {
			return err
		}
	}
}

// changes compares the changes of one cycle.
func (d *differ) changes(at trace.Time, delta uint32, a, b *cycle) error {
	var out []Divergence
	for _, x := range []struct {
		s    *side
		of   [][]int
		open [][]int
		c    *cycle
		swap bool
	}{{d.a, d.ofA, d.openA, a, false}, {d.b, d.ofB, d.openB, b, true}} {
		for _, i := range x.c.changed {
			d.touch(x.of[i])
			if x.of[i] != nil && !moved(x.c.old[i], x.s.cur[i],
				x.open[i]) {
				continue
			}
			c := &x.s.cur[i].Change
			v := Divergence{Kind: Value, Time: at, Delta: delta,
				A: x.s.side(i, c, c.Value)}
			if x.swap {
				v.A, v.B = v.B, v.A
			}
			out = append(out, v)
		}
	}
	slices.Sort(d.touched)
	ps := d.touched
	d.touched = d.touched[:0]
	for _, i := range ps {
		d.mark[i] = false
		p := &d.pairs[i]
		ca, cb := &d.a.cur[p.a], &d.b.cur[p.b]
		// A change outside the slice is none of p's.
		inPair := func(c *cycle, sig int, now *current, rtl bool) bool {
			old, ok := c.old[sig]
			if !ok || !old.set || !rtl {
				return ok
			}
			return !p.conv.Part(old.Value).Equal(p.conv.Part(now.Value))
		}
		inA := inPair(a, p.a, ca, !p.rev)
		inB := inPair(b, p.b, cb, p.rev)
		if !inA && !inB {
			continue
		}
		d.compared = true
		v := Divergence{Kind: Value, Time: at, Delta: delta,
			Approx: p.approx}
		v.A.Signal = d.a.t.Signals[p.a].Path
		v.B.Signal = d.b.t.Signals[p.b].Path
		if inA && inB && ca.Value.Observed() == cb.Value.Observed() &&
			(!ca.Value.Observed() || d.equal(p, ca.Value, cb.Value)) {
			pa, _ := d.a.process(ca.Process)
			pb, _ := d.b.process(cb.Process)
			if d.sameProcess(pa, pb) && ca.Modeled == cb.Modeled &&
				ca.DontCare == cb.DontCare {
				continue
			}
			v.Kind = Driver
		}
		va, vb := p.parts(ca.Value, cb.Value)
		if inA {
			v.A = d.a.side(p.a, &ca.Change, va)
		}
		if inB {
			v.B = d.b.side(p.b, &cb.Change, vb)
		}
		out = append(out, v)
	}
	key := func(v *Divergence) string {
		switch {
		case v.A.Signal == "":
			return v.B.Signal
		case v.B.Signal == "":
			return v.A.Signal
		}
		return min(v.A.Signal, v.B.Signal)
	}
	slices.SortStableFunc(out, func(x, y Divergence) int {
		return cmp.Compare(key(&x), key(&y))
	})
	for _, v := range out {
		if err := d.report(v); err != nil {
			return err
		}
	}
	return nil
}

// moved reports whether one of the elements elems of an array changed.
func moved(old, now current, elems []int) bool {
	if len(elems) == 0 {
		return false
	}
	if !old.set || !old.Value.Observed() || !now.Value.Observed() {
		return true
	}
	return slices.ContainsFunc(elems, func(i int) bool {
		return !old.Value.Elems[i].Equal(now.Value.Elems[i])
	})
}

// sameProcess compares process paths of a and b, after the scopes of the
// map.
func (d *differ) sameProcess(a, b string) bool {
	m := d.o.Map
	return a == b || m.Path(b) == a || m.Path(a) == b
}

// events compares the events of one cycle, one by one.
func (d *differ) events(at trace.Time, delta uint32, a, b []trace.Event,
) error {
	show := func(s *side, es []trace.Event, i int) Side {
		if i >= len(es) {
			return Side{}
		}
		e := &es[i]
		x := Side{Time: e.Time, Delta: e.Delta,
			Value: e.Kind.String() + " " + e.Severity.String() + " " +
				e.File + ":" + strconv.Itoa(e.Line) + " " +
				strconv.Quote(e.Message)}
		x.Process, x.Src = s.process(e.Process)
		return x
	}
	for i := range max(len(a), len(b)) {
		x, y := show(d.a, a, i), show(d.b, b, i)
		if i < len(a) && i < len(b) && x.Value == y.Value &&
			d.sameProcess(x.Process, y.Process) {
			continue
		}
		if err := d.report(Divergence{Kind: Event, Time: at, Delta: delta,
			A: x, B: y}); err != nil {
			return err
		}
	}
	return nil
}
