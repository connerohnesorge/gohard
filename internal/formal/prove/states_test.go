package prove_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/formal/model"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/cycle"
)

// This file has a second opinion on the proofs: a search through the
// states of a small design that package cycle, the meaning of the IR,
// reaches. It shares nothing with package model but the list of resets.

// states is such a search.
type states struct {
	p *cycle.Program
	m *rtl.Module
	d *rtl.Design
	o model.Options

	in     []rtl.NetID // the ports, and x sources made into ports
	values [][]rtl.Const
	elems  []rtl.NetID // registers and latches
	inits  []rtl.Const
	mon    []int // elems that a monitor owns
	mems   []rtl.CellID
	clocks []tick
	// sample are elems that start with the value of their D, raw is the
	// design without asynchronous resets, to work that out.
	samples []int
	raw     *cycle.Program
	resets  []model.ResetInput
	// undriven are the nets that got a port: nobody has to clock them.
	undriven map[string]bool
	steps    int
	props    []rtl.CellID // asserts and covers
	assumes  []rtl.CellID
	alive    map[string]rtl.NetID

	// bad has the properties that are violated or hit, x whether some
	// property was unknown in some state. full: every state was seen.
	bad  map[string]string
	x    bool
	full bool
	seen int
}

// tick is a clock edge.
type tick struct {
	sig  rtl.Sig
	neg  bool
	free bool // it depends on inputs only
}

var errTooLarge = errors.New("too many first states")

// explore visits up to limit states. The result is nil if the design has
// something that the search cannot do.
func explore(t testing.TB, d *rtl.Design, m *model.Model,
	o model.Options, limit int,
) *states {
	t.Helper()
	flat, err := rtl.Flatten(d, d.Top, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	outer := map[string]bool{}
	for _, c := range d.Module(d.Top).Cells {
		outer[c.Name] = true
	}
	s := &states{d: flat, m: flat.Modules[0], o: o,
		bad: map[string]string{}, alive: map[string]rtl.NetID{},
		undriven: map[string]bool{}}
	// Every unknown constant of a net becomes a port, so that it takes
	// both values.
	for i := 1; i < len(s.m.Nets); i++ {
		n := &s.m.Nets[i]
		if len(n.Assign) == 1 && n.Assign[0].Net == 0 &&
			strings.Trim(string(n.Assign[0].Const), "x-") == "" {
			n.Assign = nil
			s.undriven[n.Name] = true
			s.m.Ports = append(s.m.Ports,
				rtl.Port{Net: rtl.NetID(i), Dir: rtl.In})
		}
	}
	if s.p, err = cycle.Compile(flat, flat.Top,
		cycle.Options{}); err != nil {
		t.Fatal(err)
	}
	s.resets, s.steps = m.Resets, m.ResetSteps
	s.d = s.p.Design()
	s.m = s.p.Module()
	s.read(outer)
	if len(s.samples) > 0 {
		x, err := rtl.Flatten(flat, flat.Top, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		for i := range x.Modules[0].Cells {
			if r := x.Modules[0].Cells[i].Reg; r != nil &&
				(r.Reset == rtl.ResetAsync || r.Reset == rtl.ResetLoad) {
				r.Reset, r.Rst, r.Load = rtl.ResetNone, nil, nil
				r.RstLow, r.Value = false, ""
			}
		}
		if s.raw, err = cycle.Compile(x, x.Top,
			cycle.Options{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.search(limit); err != nil {
		if errors.Is(err, errTooLarge) || errors.Is(err,
			cycle.ErrUnsettled) {
			return nil
		}
		t.Fatal(err)
	}
	return s
}

func (s *states) read(outer map[string]bool) {
	res := rtl.NewResolver(s.m)
	for _, p := range s.m.Ports {
		if p.Dir == rtl.In {
			s.in = append(s.in, p.Net)
			s.values = append(s.values, s.legal(p.Net))
		}
	}
	clock := func(x rtl.Sig, neg bool) {
		if len(x) == 0 || slices.ContainsFunc(s.clocks,
			func(c tick) bool {
				return c.sig.Same(x) && c.neg == neg
			}) {
			return
		}
		b := res.Bit(x.Bits()[0])
		if b.Net != 0 {
			s.clocks = append(s.clocks, tick{x, neg, s.onlyInputs(x)})
		}
	}
	for i := 1; i < len(s.m.Cells); i++ {
		c, id := &s.m.Cells[i], rtl.CellID(i)
		switch {
		case c.Reg != nil:
			s.element(c.Y, c.Reg.Init, c.Reg.InitFrom,
				c.Kind == rtl.Latch)
			clock(c.Reg.Clock, c.Reg.ClockNeg)
		case c.Mem != nil:
			if len(c.Mem.Writes) > 0 {
				s.mems = append(s.mems, id)
			}
			for _, r := range c.Mem.Reads {
				if len(r.Clock) > 0 {
					s.element(r.Data, r.Init, r.InitFrom(), false)
					clock(r.Clock, r.ClockNeg)
				}
			}
			for _, w := range c.Mem.Writes {
				clock(w.Clock, w.ClockNeg)
			}
		case c.Kind == rtl.Assume:
			if _, r := c.Attr(rtl.AttrRestrict); !outer[c.Name] {
				if !r {
					s.props = append(s.props, id)
				}
				break
			}
			s.assumes = append(s.assumes, id)
		case c.Kind.Property():
			s.props = append(s.props, id)
		}
	}
	for i := 1; i < len(s.m.Nets); i++ {
		if _, ok := s.m.Nets[i].Attr(rtl.AttrAlive); ok {
			s.alive[strings.TrimSuffix(s.m.Nets[i].Name,
				rtl.AliveSuffix)] = rtl.NetID(i)
		}
	}
}

func (s *states) element(n rtl.NetID, init rtl.Const, from rtl.InitFrom,
	latch bool,
) {
	net := s.m.Net(n)
	_, monitor := net.Attr(rtl.AttrMonitor)
	_, exact := net.Attr(rtl.AttrExact)
	_, implied := net.Attr(rtl.AttrImplied)
	if _, ok := net.Attr(rtl.AttrSample); ok {
		s.samples = append(s.samples, len(s.elems))
	}
	if monitor {
		s.mon = append(s.mon, len(s.elems))
	}
	if !exact && (!s.o.KeepInit || implied && s.o.FreeImplied ||
		latch && s.o.FreeLatches) || from == rtl.InitNone {
		init = ""
	}
	s.elems = append(s.elems, n)
	s.inits = append(s.inits, init)
}

// cone returns the nets that x depends on without a register.
func (s *states) cone(x rtl.Sig) map[rtl.NetID]bool {
	seen := map[rtl.NetID]bool{}
	var add func(x rtl.Sig)
	add = func(x rtl.Sig) {
		for _, c := range x {
			if c.Net == 0 || seen[c.Net] {
				continue
			}
			seen[c.Net] = true
			add(s.m.Net(c.Net).Assign)
			for i := range s.m.Cells {
				d := &s.m.Cells[i]
				reads := false
				d.Outputs(func(_ string, n rtl.NetID) {
					reads = reads || n == c.Net
				})
				d.Buses(func(_ string, b *rtl.Sig) {
					for _, y := range *b {
						reads = reads || y.Net == c.Net
					}
				})
				if reads && !slices.Contains(s.elems, c.Net) {
					d.Inputs(func(_ string, y *rtl.Sig) { add(*y) })
				}
			}
		}
	}
	add(x)
	return seen
}

func (s *states) onlyInputs(x rtl.Sig) bool {
	for n := range s.cone(x) {
		if s.undriven[s.m.Net(n).Name] {
			return false
		}
		for i := range s.m.Cells {
			c := &s.m.Cells[i]
			if c.Y == n && (c.Kind == rtl.Dff || c.Kind == rtl.Latch) {
				return false
			}
			if c.Mem != nil && slices.ContainsFunc(c.Mem.Reads,
				func(r rtl.ReadPort) bool { return r.Data == n }) {
				return false
			}
		}
	}
	return true
}

// legal returns the values of a net that are values of its type.
func (s *states) legal(id rtl.NetID) []rtl.Const {
	n := s.m.Net(id)
	if n.Width > 6 {
		return nil
	}
	t := s.d.Type(n.Type)
	var out []rtl.Const
	for v := range 1 << n.Width {
		c := rtl.Uint(n.Width, uint64(v))
		ok := true
		switch {
		case t == nil:
		case t.Kind == rtl.EnumType:
			ok = slices.ContainsFunc(t.Literals, func(l rtl.Literal) bool {
				return l.Code == c
			})
		case t.Kind == rtl.IntType:
			x := int64(v)
			if t.Low < 0 && c[0] == '1' {
				x -= 1 << n.Width
			}
			ok = x >= t.Low && x <= t.High
		}
		if ok {
			out = append(out, c)
		}
	}
	return out
}

// product calls f with every choice of one value of each list.
func product(vs [][]rtl.Const, f func([]rtl.Const) error) error {
	at := make([]rtl.Const, len(vs))
	var next func(i int) error
	next = func(i int) error {
		if i == len(vs) {
			return f(at)
		}
		for _, v := range vs[i] {
			at[i] = v
			if err := next(i + 1); err != nil {
				return err
			}
		}
		return nil
	}
	return next(0)
}

// A place is a settled state: the values of the inputs, elements and
// memory words, and how far the reset sequence is.
type place struct {
	vals string
	// edges has the edges so far of every free clock, and for every
	// reset 1 if it is over for good.
	edges string
	from  int
	alive map[string]bool
	ticks []int // the free clocks that ticked on the way here
}

const maxFirst = 1 << 14

func (s *states) search(limit int) error {
	words := [][]rtl.Const{}
	size := 1
	first := make([][]rtl.Const, len(s.elems))
	for i, c := range s.inits {
		w := s.m.Net(s.elems[i]).Width
		first[i] = []rtl.Const{rtl.Fill(w, rtl.Zero)}
		if slices.Contains(s.samples, i) {
			continue
		}
		if first[i] = s.legal(s.elems[i]); c != "" {
			first[i] = []rtl.Const{c}
			for k := 0; k < len(first[i]); k++ {
				for at := strings.IndexAny(string(first[i][k]),
					"xz-"); at >= 0; at = strings.IndexAny(
					string(first[i][k]), "xz-") {
					v := first[i][k]
					first[i][k] = v[:at] + "0" + v[at+1:]
					first[i] = append(first[i], v[:at]+"1"+v[at+1:])
				}
			}
		}
		size *= len(first[i])
	}
	for _, id := range s.mems {
		c := s.m.Cell(id)
		_, implied := c.Attr(rtl.AttrImplied)
		loaded := s.o.KeepInit && !(implied && s.o.FreeImplied)
		for a := range c.Mem.Depth {
			i := slices.IndexFunc(c.Mem.Init, func(w rtl.Word) bool {
				return w.Addr == a
			})
			var all []rtl.Const
			for v := range 1 << c.Mem.Width {
				all = append(all, rtl.Uint(c.Mem.Width, uint64(v)))
			}
			if loaded && i >= 0 && c.Mem.Init[i].Data.Defined() {
				all = []rtl.Const{c.Mem.Init[i].Data}
			}
			words = append(words, all)
			size *= len(all)
		}
	}
	for _, v := range s.values {
		size *= len(v)
	}
	if size > maxFirst || size == 0 {
		return errTooLarge
	}
	nets := slices.Concat(s.in, s.elems)
	all := slices.Concat(s.values, first, words)
	index := map[string]int{}
	var ps []place
	add := func(p place) {
		k := p.vals + p.edges
		if i, ok := index[k]; ok {
			_ = i
			return
		}
		index[k] = len(ps)
		ps = append(ps, p)
	}
	type arc struct {
		from, to int
		alive    map[string]bool
		ticks    []int
	}
	var arcs []arc
	arrive := func(m *cycle.Machine, from int, edges string,
		ticks []int,
	) error {
		for i, r := range s.resets {
			n := s.m.FindNet(r.Net)
			on := m.Get(n).Bit(r.Bit) == rtl.Zero == r.Low
			at := len(s.clocks) + i
			if !on && !s.over(edges) || on && edges[at] == '1' {
				return nil
			}
			if !on && s.o.Reset == model.ResetOnce {
				edges = edges[:at] + "1" + edges[at+1:]
			}
		}
		started := s.over(edges)
		for _, id := range s.assumes {
			en, a := m.Property(id)
			if s.watches(id) && !started {
				continue
			}
			if en != rtl.Zero && a == rtl.Zero {
				return nil
			}
			if en != rtl.Zero && a != rtl.One {
				s.x = true
				return nil
			}
		}
		alive := map[string]bool{}
		if started {
			for name, n := range s.alive {
				v := m.Get(n)
				alive[name], s.x = v == "1", s.x || !v.Defined()
			}
			for _, id := range s.props {
				c := s.m.Cell(id)
				en, a := m.Property(id)
				hit := a == rtl.Zero
				if c.Kind == rtl.Cover {
					hit = a == rtl.One
				}
				if en == rtl.One && hit {
					if s.bad[c.Name] == "" {
						s.bad[c.Name] = s.path(ps, from, m)
					}
				} else if en != rtl.Zero && !a.Defined() {
					s.x = true
				}
			}
		}
		if !started && s.steps > 0 {
			next := []byte(edges)
			for _, i := range ticks {
				next[i] = min(next[i]+1, byte('0'+s.steps))
			}
			edges = string(next)
			for _, i := range s.mon {
				m.SetState(s.elems[i], s.inits[i])
			}
			if err := m.Settle(); err != nil {
				return err
			}
		}
		// An unknown register may be a clock whose edge is not seen here.
		for _, n := range s.elems {
			s.x = s.x || !m.Get(n).Defined()
		}
		p := place{vals: s.key(m), edges: edges, from: from,
			alive: alive, ticks: ticks}
		add(p)
		if from >= 0 {
			arcs = append(arcs, arc{from,
				index[p.vals+p.edges], alive, ticks})
		}
		return nil
	}
	load := func(m *cycle.Machine, at []rtl.Const) {
		for i, n := range nets {
			if i < len(s.in) {
				m.Set(n, at[i])
			} else {
				m.SetState(n, at[i])
			}
		}
		i := len(nets)
		for _, id := range s.mems {
			for a := range s.m.Cell(id).Mem.Depth {
				m.SetWord(id, a, at[i])
				i++
			}
		}
	}
	none := strings.Repeat("0", len(s.clocks)+len(s.resets))
	err := product(all, func(at []rtl.Const) error {
		m := s.p.New()
		load(m, at)
		if len(s.samples) > 0 {
			raw := s.raw.New()
			load(raw, at)
			if err := raw.Settle(); err != nil {
				return err
			}
			for _, i := range s.samples {
				for k := range s.m.Cells {
					if c := &s.m.Cells[k]; c.Y == s.elems[i] {
						m.SetState(c.Y, raw.Probe(c.Reg.D))
					}
				}
			}
		}
		if err := m.Settle(); err != nil {
			return err
		}
		return arrive(m, -1, none, nil)
	})
	if err != nil {
		return err
	}
	i := 0
	for ; i < len(ps) && i < limit; i++ {
		base := s.at(ps[i].vals)
		if err := base.Settle(); err != nil {
			return err
		}
		var before []rtl.Bit
		for _, c := range s.clocks {
			before = append(before, base.Probe(c.sig).Bit(0))
		}
		err := product(s.values, func(at []rtl.Const) error {
			m := base.Clone()
			for k, n := range s.in {
				m.Set(n, at[k])
			}
			// The clocks at once, before registers change them.
			if err := m.Settle(); err != nil {
				return err
			}
			var ticks []int
			for k, c := range s.clocks {
				if !c.free {
					continue
				}
				x, y := before[k], m.Probe(c.sig).Bit(0)
				if c.neg {
					x, y = y, x
				}
				if x == rtl.Zero && y == rtl.One {
					ticks = append(ticks, k)
				}
			}
			return arrive(m, i, ps[i].edges, ticks)
		})
		if err != nil {
			return err
		}
	}
	s.seen, s.full = i, i == len(ps)
	// A run without an end: a loop with a moment at which the net is 1
	// and an edge of every free clock.
	for name := range s.alive {
		if s.bad[name] != "" {
			continue
		}
		next := make([][]int, len(ps))
		for k, a := range arcs {
			next[a.from] = append(next[a.from], k)
		}
		comp := components(len(ps), func(n int, f func(int)) {
			for _, k := range next[n] {
				f(arcs[k].to)
			}
		})
		ok := map[int]bool{}
		ticked := map[int]map[int]bool{}
		for _, a := range arcs {
			c := comp[a.from]
			if c != comp[a.to] {
				continue
			}
			ok[c] = ok[c] || a.alive[name]
			if ticked[c] == nil {
				ticked[c] = map[int]bool{}
			}
			for _, k := range a.ticks {
				ticked[c][k] = true
			}
		}
		for c := range ok {
			good := ok[c]
			for k, x := range s.clocks {
				good = good && (!x.free || ticked[c][k])
			}
			if good {
				s.bad[name] = "a run without an end"
			}
		}
	}
	return nil
}

// watches reports whether an assumption is the register of a monitor.
func (s *states) watches(id rtl.CellID) bool {
	c := s.m.Cell(id)
	n, ok := s.m.Whole(rtl.NewResolver(s.m).Sig(c.A))
	i := slices.Index(s.elems, n)
	return ok && i >= 0 && slices.Contains(s.mon, i)
}

// over reports whether every free clock had the edges of the reset.
func (s *states) over(edges string) bool {
	for i, c := range s.clocks {
		if c.free && int(edges[i]-'0') < s.steps {
			return false
		}
	}
	return true
}

func (s *states) key(m *cycle.Machine) string {
	var b strings.Builder
	for _, n := range slices.Concat(s.in, s.elems) {
		b.WriteString(string(m.Get(n)))
		b.WriteByte(' ')
	}
	for _, id := range s.mems {
		for a := range s.m.Cell(id).Mem.Depth {
			b.WriteString(string(m.Word(id, a)))
			b.WriteByte(' ')
		}
	}
	return b.String()
}

// at returns a machine in the state of a key.
func (s *states) at(key string) *cycle.Machine {
	m := s.p.New()
	f := strings.Fields(key)
	// The logic is worked out with the inputs, then the state is set.
	for i, n := range s.in {
		m.Set(n, rtl.Const(f[i]))
	}
	set := func() {
		k := len(s.in)
		for _, n := range s.elems {
			m.SetState(n, rtl.Const(f[k]))
			k++
		}
		for _, id := range s.mems {
			for a := range s.m.Cell(id).Mem.Depth {
				m.SetWord(id, a, rtl.Const(f[k]))
				k++
			}
		}
	}
	set()
	return m
}

func (s *states) path(ps []place, from int, m *cycle.Machine) string {
	out := s.key(m)
	for ; from >= 0; from = ps[from].from {
		out = ps[from].vals + " " + ps[from].edges + "\n" + out
	}
	var names []string
	for _, n := range slices.Concat(s.in, s.elems) {
		names = append(names, s.m.Net(n).Name)
	}
	return strings.Join(names, " ") + "\n" + out
}

// components returns the strongly connected component of each node.
func components(n int, next func(n int, f func(int))) []int {
	low, num := make([]int, n), make([]int, n)
	comp := make([]int, n)
	for i := range comp {
		comp[i] = -1
	}
	var stack []int
	count, comps := 0, 0
	type frame struct {
		n, at int
		to    []int
	}
	for root := range n {
		if num[root] != 0 {
			continue
		}
		var todo []frame
		enter := func(v int) {
			count++
			num[v], low[v] = count, count
			stack = append(stack, v)
			f := frame{n: v}
			next(v, func(w int) { f.to = append(f.to, w) })
			todo = append(todo, f)
		}
		enter(root)
		for len(todo) > 0 {
			f := &todo[len(todo)-1]
			if f.at < len(f.to) {
				w := f.to[f.at]
				f.at++
				if num[w] == 0 {
					enter(w)
				} else if comp[w] < 0 {
					low[f.n] = min(low[f.n], num[w])
				}
				continue
			}
			v := f.n
			todo = todo[:len(todo)-1]
			if len(todo) > 0 {
				u := todo[len(todo)-1].n
				low[u] = min(low[u], low[v])
			}
			if low[v] == num[v] {
				for {
					w := stack[len(stack)-1]
					stack = stack[:len(stack)-1]
					comp[w] = comps
					if w == v {
						break
					}
				}
				comps++
			}
		}
	}
	return comp
}
