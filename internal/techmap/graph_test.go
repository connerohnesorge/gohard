package techmap

import (
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl/rtltest"
)

// value returns the 64 results of l, given 64 values for each input.
func value(g *graph, in map[uint32]uint64) []uint64 {
	v := make([]uint64, len(g.n))
	at := func(l lit) uint64 {
		if l.neg() {
			return ^v[l>>1]
		}
		return v[l>>1]
	}
	for i := range g.n {
		switch n := &g.n[i]; n.kind {
		case kAnd:
			v[i] = at(n.a) & at(n.b)
		case kCarry:
			a, b, c := at(n.a), at(n.b), at(n.c)
			v[i] = a&b | a&c | b&c
		default:
			v[i] = in[uint32(i)]
		}
	}
	return v
}

// TestForms builds every function of four variables.
func TestForms(t *testing.T) {
	lib := &library{}
	step := 1
	if testing.Short() {
		step = 37
	}
	vars := [4]table{0xaaaa, 0xcccc, 0xf0f0, 0xff00}
	for f := 0; f < 1<<16; f += step {
		for _, x := range lib.of(table(f)) {
			v := []table{0, vars[0], vars[1], vars[2], vars[3]}
			at := func(l lit) table { return v[l>>1].notIf(l.neg()) }
			for _, s := range x.step {
				v = append(v, at(s[0])&at(s[1]))
			}
			if got := at(x.out); got != table(f) {
				t.Fatalf("%04x: the form makes %04x", f, got)
			}
		}
	}
}

// TestPasses: restructuring and covering keep every function, and
// every LUT reads what exists.
func TestPasses(t *testing.T) {
	r := rtltest.NewRand(5)
	lib, d := &library{}, UP5K.usual()
	smaller := 0
	for range 200 {
		g := newGraph(1 << 20)
		ls := []lit{lit0}
		in := map[uint32]uint64{}
		for range 3 + r.Intn(9) {
			l := g.input()
			ls, in[l.node()] = append(ls, l), r.Uint64()
		}
		pick := func() lit {
			return ls[r.Intn(len(ls))].notIf(r.Bool(2))
		}
		for range 5 + r.Intn(150) {
			var l lit
			switch r.Intn(5) {
			case 0, 1:
				l = g.and(pick(), pick())
			case 2:
				l = g.xor(pick(), pick())
			case 3:
				l = g.mux(pick(), pick(), pick())
			default:
				l = g.carry(pick(), pick(), pick())
			}
			ls = append(ls, l)
		}
		var roots []lit
		for range 1 + r.Intn(8) {
			roots = append(roots, pick())
		}
		read := func(g *graph, in map[uint32]uint64, l lit) uint64 {
			v := value(g, in)[l>>1]
			if l.neg() {
				v = ^v
			}
			return v
		}
		before := g.size(roots)
		for pass := range 5 {
			var h *graph
			var m []lit
			switch pass {
			case 0, 3:
				h, m = balance(g, roots, d)
			default:
				h, m = rewrite(g, roots, lib, d, pass == 2)
			}
			next := map[uint32]uint64{}
			for i, v := range in {
				if m[i] != none {
					next[m[i].node()] = v
				}
			}
			for i, l := range roots {
				to := l.onto(m)
				if a, b := read(g, in, l), read(h, next, to); a != b {
					t.Fatalf("pass %d changes root %d: %x, was %x", pass,
						i, b, a)
				}
				roots[i] = to
			}
			g, in = h, next
		}
		if g.size(roots) < before {
			smaller++
		}
		c := newCover(g, roots, d, nil, 9)
		c.solve(0, 4)
		v := value(g, in)
		for i := range g.n {
			if g.n[i].kind != kAnd || c.ref[i] == 0 {
				continue
			}
			k := &c.cuts[i][c.best[i]]
			var got uint64
			for b := range 64 {
				at := 0
				for j, l := range k.leaves() {
					if c.ref[l] == 0 && g.n[l].kind >= kAnd {
						t.Fatalf("the LUT of %d reads %d, which has none",
							i, l)
					}
					at |= int(v[l]>>b&1) << j
				}
				got |= uint64(k.t>>at&1) << b
			}
			if got != v[i] {
				t.Fatalf("the LUT of node %d is wrong", i)
			}
		}
	}
	if smaller < 100 {
		t.Errorf("only %d of 200 graphs became smaller", smaller)
	}
}

// TestEnables: where the enable that enables finds is 0 the register
// would have loaded its own value, and where it is 1 the new data is the
// old. All values of the inputs are tried for random logic, deep enough
// for ways back to the register that need a signal and its inverse.
func TestEnables(t *testing.T) {
	r := rtltest.NewRand(11)
	graphs, found := 100_000, 0
	if testing.Short() {
		graphs = 10_000
	}
	for i := range graphs {
		g := newGraph(1 << 12)
		in := map[uint32]uint64{}
		lits := []lit{}
		for _, v := range []uint64{0xaa, 0xcc, 0xf0} {
			l := g.input()
			in[l.node()] = v
			lits = append(lits, l)
		}
		q := lits[0]
		for range 4 + r.Intn(26) {
			at := func() lit {
				near := len(lits)
				if r.Bool(2) {
					near = 4
				}
				k := len(lits) - 1 - r.Intn(min(near, len(lits)))
				return lits[k].notIf(r.Bool(2))
			}
			if l := g.and(at(), at()); !l.constant() {
				lits = append(lits, l&^1)
			}
		}
		d := lits[len(lits)-1].notIf(r.Bool(2))
		n := &netlist{g: g, regs: []reg{{q: q, d: d, en: lit1}}}
		n.enables(1)
		x := n.regs[0]
		if x.en == lit1 && x.d == d {
			continue
		}
		found++
		v := value(g, in)
		at := func(l lit) uint64 {
			if l.neg() {
				return ^v[l>>1]
			}
			return v[l>>1]
		}
		next := at(x.en)&at(x.d) | ^at(x.en)&at(q)
		if uint8(next) != uint8(at(d)) {
			t.Fatalf("graph %d: the register loads %02x, want %02x", i,
				uint8(next), uint8(at(d)))
		}
	}
	if found < graphs/20 {
		t.Errorf("only %d of %d registers have an enable", found, graphs)
	}
}
