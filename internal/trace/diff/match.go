package diff

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/connerohnesorge/gohard/v3/internal/trace"
	"github.com/connerohnesorge/gohard/v3/internal/trace/tracemap"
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
		if err != nil && errors.Is(err, tracemap.ErrWidth) && !n.Approx &&
			!n.Sliced && d.o.Mode != Exact {
			w := [2]int{k, i}
			if rev {
				w = [2]int{i, k}
			}
			d.wide = append(d.wide, w)
			return nil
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
	d.openA = make([][]int, len(d.ofA))
	d.openB = make([][]int, len(d.ofB))
	wideA, wideB := map[int]bool{}, map[int]bool{} // lookup only
	for _, w := range d.wide {
		wideA[w[0]], wideB[w[1]] = true, true
	}
	only := func(t *trace.Trace, of, open [][]int, wide map[int]bool,
		rtl func(*pair) bool,
	) []string {
		var out []string
		for i := range of {
			s := &t.Signals[i]
			if of[i] == nil {
				if !wide[i] {
					out = append(out, s.Path)
				}
				continue
			}
			open[i] = d.uncovered(s, of[i], rtl)
			out = append(out, ranges(s, open[i])...)
		}
		return out
	}
	d.rep.OnlyA = only(d.a.t, d.ofA, d.openA, wideA,
		func(p *pair) bool { return !p.rev })
	d.rep.OnlyB = only(d.b.t, d.ofB, d.openB, wideB,
		func(p *pair) bool { return p.rev })
	if len(d.pairs)+len(d.wide) == 0 && (d.o.Mode != Exact ||
		len(d.ofA)+len(d.ofB) == 0 && !d.bare()) {
		return errors.New("the traces have no signal in common; relate " +
			"their names with a map file")
	}
	return nil
}

// bare reports whether Exact has something to compare in two traces
// without any signal: their processes and events.
func (d *differ) bare() bool {
	return d.o.Mode == Exact && len(d.ofA)+len(d.ofB) == 0 &&
		len(d.a.t.Processes) > 0 && len(d.b.t.Processes) > 0
}

// uncovered returns the elements of s that none of its pairs compares;
// rtl reports whether s is the side of a pair that may be sliced.
func (d *differ) uncovered(s *trace.Signal, pairs []int,
	rtl func(*pair) bool,
) []int {
	var has []bool
	for _, k := range pairs {
		p := &d.pairs[k]
		if !rtl(p) || !p.conv.Sliced() {
			return nil
		}
		if has == nil {
			has = make([]bool, s.Len())
		}
		lo, n := p.conv.Range()
		for i := lo; i < lo+n; i++ {
			has[i] = true
		}
	}
	var out []int
	for i, ok := range has {
		if !ok {
			out = append(out, i)
		}
	}
	return out
}

// ranges names the elements of s, which are in ascending order, as
// slices.
func ranges(s *trace.Signal, elems []int) []string {
	at := func(i int) string {
		if s.Downto {
			return strconv.FormatInt(s.Left-int64(i), 10)
		}
		return strconv.FormatInt(s.Left+int64(i), 10)
	}
	to := " to "
	if s.Downto {
		to = " downto "
	}
	var out []string
	for i := 0; i < len(elems); {
		k := i
		for k+1 < len(elems) && elems[k+1] == elems[k]+1 {
			k++
		}
		out = append(out, s.Path+"("+at(elems[i])+to+at(elems[k])+")")
		i = k + 1
	}
	return out
}
