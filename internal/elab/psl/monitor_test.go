package psl

import (
	"slices"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/env"
)

// take returns the outcome of a state for a letter.
func (s *MonitorState) take(a []bool) *Branch {
	b := s.Next
	for b.Bool >= 0 {
		if a[b.Bool] {
			b = b.Yes
		} else {
			b = b.No
		}
	}
	return b
}

func (m *Monitor) init() []bool {
	on := make([]bool, len(m.States))
	for i, s := range m.States {
		on[i] = s.Init
	}
	return on
}

func (m *Monitor) step(on []bool, a []bool) (next []bool, fail bool) {
	next = make([]bool, len(on))
	for i := range on {
		if on[i] {
			b := m.States[i].take(a)
			fail = fail || b.Fail
			for _, t := range b.To {
				next[t] = true
			}
		}
	}
	return next, fail
}

func (m *Monitor) pending(on []bool) bool {
	for i, s := range m.States {
		if on[i] && s.Strong {
			return true
		}
	}
	return false
}

// progressed is the runner on the letters of w: the first tick that
// fails, or -1, and whether a strong obligation is open at the end.
func progressed(p *prop, w [][]bool) (fail int, open bool) {
	st, obls := &stepper{}, conjuncts(p)
	for i, a := range w {
		var next []*prop
		for _, o := range obls {
			for _, x := range st.progress(o, a) {
				if x.k == pFalse {
					return i, false
				}
				if x.k != pTrue {
					next = append(next, x)
				}
			}
		}
		obls = next
	}
	return -1, slices.ContainsFunc(obls, pending)
}

func monitorOf(t *testing.T, d *directive) *Monitor {
	t.Helper()
	d.bools = append(d.bools, nil, nil, nil, nil)[:nBools]
	m, err := d.monitor(false)
	if err != nil {
		t.Skip(err)
	}
	return m
}

// TestMonitorIsRunner: a monitor fails first where the runner does, and
// has a strong state at the end if the runner has an obligation open.
func TestMonitorIsRunner(t *testing.T) {
	r := &rng{env.SplitMix64{State: 11}}
	fails, opens := 0, 0
	for it := range 6000 {
		g := genP(r, 3)
		d := &directive{kind: dAssert, prop: g.build()}
		m := monitorOf(t, d)
		w := genWord(r, 1+r.n(9))
		on, fail := m.init(), -1
		for i, a := range w {
			next, f := m.step(on, a)
			if on = next; f {
				fail = i
				break
			}
		}
		want, open := progressed(d.prop, w)
		if fail != want || fail < 0 && m.pending(on) != open {
			t.Fatalf("#%d %s on %v: fails at %d, open %v; want %d, %v",
				it, d.prop.key, w, fail, m.pending(on), want, open)
		}
		if fail >= 0 {
			fails++
		} else if open {
			opens++
		}
	}
	if fails < 100 || opens < 100 {
		t.Errorf("%d failures and %d open ends", fails, opens)
	}
}

// TestMonitorCover: a cover is hit at every tick where a match ends.
func TestMonitorCover(t *testing.T) {
	r := &rng{env.SplitMix64{State: 12}}
	hits := 0
	for it := range 3000 {
		g := genS(r, 3)
		m := monitorOf(t, &directive{kind: dCover, seq: g.build()})
		w := genWord(r, 1+r.n(8))
		on := m.init()
		for j, a := range w {
			next, hit := m.step(on, a)
			on = next
			want := false
			for i := 0; i <= j; i++ {
				want = want || g.match(w, i, j+1)
			}
			if hit != want {
				t.Fatalf("#%d %v: tick %d is %v, want %v", it, w, j,
					hit, want)
			}
			if hit {
				hits++
			}
		}
	}
	if hits < 100 {
		t.Errorf("%d hits", hits)
	}
}

// lasso is the infinite word that repeats w[loop:] after w.
type lasso struct {
	w    [][]bool
	loop int
}

func (l lasso) at(i int) int {
	if n := len(l.w); i >= n {
		return l.loop + (i-l.loop)%(n-l.loop)
	}
	return i
}

func (l lasso) letters(n int) [][]bool {
	out := make([][]bool, n)
	for i := range out {
		out[i] = l.w[l.at(i)]
	}
	return out
}

// far is a number of letters after which a lasso has shown every
// match of the small sequences of genS.
const far = 60

// forever is the reference semantics of g at letter i of an infinite
// word.
func (l lasso) forever(g *gp, i int) bool {
	i = l.at(i)
	b := func(k, b int) bool { return l.w[l.at(k)][b] }
	all := func(f func(k int) bool) bool {
		for k := i; k < i+2*len(l.w); k++ {
			if !f(k) {
				return false
			}
		}
		return true
	}
	// first returns the n-th letter from i on where x holds, or -1.
	first := func(x, n int) int {
		end := i + (n+2)*len(l.w)
		for k := i; k < end; k++ {
			if b(k, x) {
				if n--; n == 0 {
					return k
				}
			}
		}
		return -1
	}
	event := func(n int) bool {
		if k := first(g.b, n); k >= 0 {
			return l.forever(g.l, k)
		}
		return !g.strong
	}
	switch g.op {
	case "bool":
		return b(i, g.b)
	case "nbool":
		return !b(i, g.b)
	case "and":
		return l.forever(g.l, i) && l.forever(g.r, i)
	case "or":
		return l.forever(g.l, i) || l.forever(g.r, i)
	case "implies":
		return !b(i, g.b) || l.forever(g.l, i)
	case "always":
		return all(func(k int) bool { return l.forever(g.l, k) })
	case "eventually":
		return first(g.b, 1) >= 0
	case "next":
		return l.forever(g.l, i+g.n)
	case "until":
		end := first(g.b2, 1)
		if end < 0 {
			return !g.strong && all(func(k int) bool { return b(k, g.b) })
		}
		for k := i; k < end || g.incl && k == end; k++ {
			if !b(k, g.b) {
				return false
			}
		}
		return true
	case "before":
		x, y := first(g.b, 1), first(g.b2, 1)
		if x < 0 {
			return y < 0 && !g.strong
		}
		return y < 0 || x < y || g.incl && x == y
	case "abort":
		if end := first(g.b, 1); end >= 0 {
			w := l.letters(end)
			return g.l.holds(w, i, end, true)
		}
		return l.forever(g.l, i)
	case "nextevent":
		return event(g.n + 1)
	case "nexteventa", "nexteventE":
		for k := g.n + 1; k <= g.hi+1; k++ {
			if event(k) == (g.op == "nexteventE") {
				return g.op == "nexteventE"
			}
		}
		return g.op != "nexteventE"
	}
	w := l.letters(i + far)
	from := i + 1
	if g.op == "never" {
		from = i + 2*len(l.w)
	}
	for k := i; k < from; k++ {
		for j := k + 1; j <= len(w); j++ {
			if !g.s.match(w, k, j) {
				continue
			}
			switch {
			case g.op == "never":
				return false
			case g.overlap && !l.forever(g.l, j-1),
				!g.overlap && !l.forever(g.l, j):
				return false
			}
		}
	}
	return true
}

// violated reports whether m rejects the infinite word: it fails at a
// tick, or strong states follow each other for ever.
func (m *Monitor) violated(l lasso) bool {
	on := m.init()
	seen := map[string]bool{}
	type node struct{ state, at int }
	edges := map[node][]node{}
	for i := 0; ; i++ {
		at := l.at(i)
		key := make([]byte, 0, len(on)+1)
		for _, x := range on {
			key = append(key, '0'+map[bool]byte{true: 1}[x])
		}
		key = append(key, byte(at))
		if seen[string(key)] {
			break
		}
		seen[string(key)] = true
		for s := range on {
			if !on[s] || !m.States[s].Strong {
				continue
			}
			var to []node
			for _, t := range m.States[s].take(l.w[at]).To {
				if m.States[t].Strong {
					to = append(to, node{t, l.at(i + 1)})
				}
			}
			edges[node{s, at}] = to
		}
		next, fail := m.step(on, l.w[at])
		if fail {
			return true
		}
		on = next
	}
	// Remove what leads nowhere: a cycle stays.
	for changed := true; changed; {
		changed = false
		for n, to := range edges {
			if !slices.ContainsFunc(to, func(t node) bool {
				_, ok := edges[t]
				return ok
			}) {
				delete(edges, n)
				changed = true
			}
		}
	}
	return len(edges) > 0
}

// TestMonitorForever: on infinite words a monitor that says it can
// decides as the reference semantics does.
func TestMonitorForever(t *testing.T) {
	r := &rng{env.SplitMix64{State: 13}}
	done, live, refused := 0, 0, 0
	for it := range 8000 {
		g := genP(r, 2)
		d := &directive{kind: dAssert, prop: g.build()}
		m := monitorOf(t, d)
		if m.Liveness != "" {
			refused++
			continue
		}
		l := lasso{w: genWord(r, 1+r.n(4))}
		l.loop = r.n(len(l.w))
		want := !l.forever(g, 0)
		if got := m.violated(l); got != want {
			t.Fatalf("#%d %s on %v from %d: violated %v, want %v", it,
				d.prop.key, l.w, l.loop, got, want)
		}
		done++
		if f, _ := progressed(d.prop, l.letters(far)); want && f < 0 {
			live++
		}
	}
	t.Logf("%d checked, %d violated by no tick, %d refused", done, live,
		refused)
	if live < 100 || refused > done {
		t.Errorf("too few liveness violations")
	}
}

// TestRestrict: a restrict directive holds while the run can still be
// the beginning of a match, or was one that cannot go on.
func TestRestrict(t *testing.T) {
	rst := boolS(0, false)
	run := func(s *sere, w string) int {
		d := &directive{
			kind: dAssert, prop: sereP(states([]*sere{s}), false),
		}
		d.bools = append(d.bools, nil)
		m, err := d.monitor(true)
		if err != nil {
			t.Fatal(err)
		}
		on := m.init()
		for i, c := range w {
			next, fail := m.step(on, []bool{c == '1'})
			if fail {
				return i
			}
			on = next
		}
		return -1
	}
	// {rst[*2]; not rst[*]} and {rst; not rst}
	long := cat(rep(rst, 2, 2), star(boolS(0, true)))
	short := cat(rst, boolS(0, true))
	for _, c := range []struct {
		s    *sere
		w    string
		want int
	}{
		{long, "110000", -1}, {long, "100", 1}, {long, "0", 0},
		{long, "11001", 4}, {short, "1010", -1}, {short, "11", 1},
	} {
		if got := run(c.s, c.w); got != c.want {
			t.Errorf("%s on %s fails at %d, want %d", c.s.key, c.w, got,
				c.want)
		}
	}
}
