package diff

import (
	"cmp"
	"errors"
	"fmt"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/trace"
	"github.com/connerohnesorge/gohard/v2/internal/trace/tracemap"
)

// match finds the pairs of signals to compare.
func (d *differ) match() error {
	m, rev, err := d.orient()
	if err != nil {
		return err
	}
	// The renamed signals: those of B unless rev.
	named := map[int]bool{}
	seen := map[[2]int]bool{}
	add := func(n *trace.NameMap, rev, explicit bool) error {
		from, to := d.b.t, d.a.t
		if rev {
			from, to = to, from
		}
		skip := func(reason string) {
			s := Skip{A: n.RTL, B: n.Signal, Reason: reason}
			if rev {
				s.A, s.B = s.B, s.A
			}
			d.rep.Skipped = append(d.rep.Skipped, s)
		}
		i, ok := from.Lookup(n.Signal)
		if !ok {
			skip("no signal " + n.Signal)
			return nil
		}
		k, ok := to.Lookup(n.RTL)
		if !ok {
			skip("no signal " + n.RTL)
			return nil
		}
		c, err := tracemap.NewConv(from, i, to, k, n)
		if err != nil && explicit {
			return fmt.Errorf("%s and %s: %w", n.Signal, n.RTL, err)
		}
		if err != nil {
			skip(err.Error())
			return nil
		}
		p := pair{a: k, b: i, conv: c, rev: rev, approx: n.Approx}
		if rev {
			p.a, p.b = i, k
		}
		if key := [2]int{p.a, p.b}; !n.Sliced {
			if seen[key] {
				return nil
			}
			seen[key] = true
		}
		d.pairs = append(d.pairs, p)
		return nil
	}
	if m != nil {
		for i := range m.Names {
			n := &m.Names[i]
			if n.Init {
				continue
			}
			if err := add(&n.NameMap, rev, true); err != nil {
				return err
			}
			t := d.b.t
			if rev {
				t = d.a.t
			}
			if s, ok := t.Lookup(n.Signal); ok {
				named[s] = true
			}
		}
	}
	// The scopes, and the name maps in the traces.
	from, to := d.b, d.a
	if rev {
		from, to = to, from
	}
	if len(from.t.Names) == 0 && len(to.t.Names) > 0 &&
		(m == nil || len(m.Names)+len(m.Scopes) == 0) {
		from, to, rev = to, from, !rev
	}
	own := map[string][]*trace.NameMap{}
	for i := range from.t.Names {
		n := &from.t.Names[i]
		own[n.Signal] = append(own[n.Signal], n)
	}
	for i := range from.t.Signals {
		path := from.t.Signals[i].Path
		if named[i] {
			continue
		}
		ns := own[path]
		if ns == nil {
			ns = []*trace.NameMap{{RTL: path}}
		}
		for _, n := range ns {
			x := *n
			x.Signal, x.RTL = path, m.Path(n.RTL)
			if _, ok := to.t.Lookup(x.RTL); !ok {
				continue
			}
			if err := add(&x, rev, false); err != nil {
				return err
			}
		}
	}
	return d.index()
}

// orient tells whether the names of the map are those of A.
func (d *differ) orient() (*tracemap.Map, bool, error) {
	m := d.o.Map
	if m == nil || len(m.Names)+len(m.Scopes) == 0 {
		return m, false, nil
	}
	fits := func(from, to *trace.Trace) int {
		n := 0
		for i := range m.Names {
			_, ok1 := from.Lookup(m.Names[i].Signal)
			_, ok2 := to.Lookup(m.Names[i].RTL)
			if ok1 && ok2 {
				n++
			}
		}
		if len(m.Scopes) > 0 {
			for i := range from.Signals {
				p := from.Signals[i].Path
				if q := m.Path(p); q != p {
					if _, ok := to.Lookup(q); ok {
						n++
					}
				}
			}
		}
		return n
	}
	fwd, back := fits(d.b.t, d.a.t), fits(d.a.t, d.b.t)
	if fwd+back == 0 {
		return nil, false, errors.New("no record of the map fits the " +
			"signals of the traces")
	}
	return m, back > fwd, nil
}

// index orders the pairs, the same way for either order of the traces,
// and finds the signals without a partner.
func (d *differ) index() error {
	key := func(p *pair) (string, string) {
		x, y := d.a.t.Signals[p.a].Path, d.b.t.Signals[p.b].Path
		return min(x, y), max(x, y)
	}
	slices.SortStableFunc(d.pairs, func(p, q pair) int {
		p1, p2 := key(&p)
		q1, q2 := key(&q)
		lp, _ := p.conv.Range()
		lq, _ := q.conv.Range()
		return cmp.Or(cmp.Compare(p1, q1), cmp.Compare(p2, q2),
			cmp.Compare(lp, lq))
	})
	d.ofA = make([][]int, len(d.a.t.Signals))
	d.ofB = make([][]int, len(d.b.t.Signals))
	d.mark = make([]bool, len(d.pairs))
	for i := range d.pairs {
		p := &d.pairs[i]
		d.ofA[p.a] = append(d.ofA[p.a], i)
		d.ofB[p.b] = append(d.ofB[p.b], i)
	}
	d.rep.Signals = len(d.pairs)
	only := func(t *trace.Trace, of [][]int) []string {
		var out []string
		for i := range of {
			if of[i] == nil {
				out = append(out, t.Signals[i].Path)
			}
		}
		return out
	}
	d.rep.OnlyA, d.rep.OnlyB = only(d.a.t, d.ofA), only(d.b.t, d.ofB)
	if len(d.pairs) == 0 && d.o.Mode != Exact &&
		len(d.ofA)+len(d.ofB) > 0 {
		return errors.New("the traces have no signal in common; relate " +
			"their names with a map file")
	}
	return nil
}
