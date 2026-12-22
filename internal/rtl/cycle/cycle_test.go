package cycle_test

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
)

func compile(t testing.TB, d *rtl.Design, o cycle.Options) *cycle.Program {
	t.Helper()
	if err := rtl.Validate(d); err != nil {
		t.Fatal(err)
	}
	p, err := cycle.Compile(d, d.Top, o)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// seeds is raised for a long run: go test -cycle.seeds 5000.
var seeds = flag.Uint64("cycle.seeds", 25, "random designs per test")

// TestReference runs random designs with random inputs, x and z among
// them, on the compiled evaluator and on the reference model: every net
// and memory word must be the same after every instant.
func TestReference(t *testing.T) {
	configs := []struct {
		name string
		c    rtltest.Config
	}{
		{"plain", rtltest.Config{}},
		{"defined", rtltest.Config{
			Defined: true, Mems: true, Hier: true, Clocks: true,
		}},
		{"loops", rtltest.Config{Loops: true, Latches: true}},
		{"clocks", rtltest.Config{Clocks: true, Mems: true, Latches: true}},
		{"wide", rtltest.Config{
			MaxWidth: 150, Cells: 30, Mems: true, Latches: true,
		}},
		{"all", rtltest.All},
	}
	// Seeds that once failed: a false clock edge while the power-up
	// state settles, and a register that loads itself shifted.
	known := map[string]uint64{"all": 265, "wide": 325}
	n := *seeds
	for _, x := range configs {
		t.Run(x.name, func(t *testing.T) {
			for seed := range n {
				compare(t, seed, x.c)
			}
			if seed, ok := known[x.name]; ok {
				compare(t, seed, x.c)
			}
		})
	}
}

func compare(t *testing.T, seed uint64, c rtltest.Config) {
	t.Helper()
	d := rtltest.Random(seed, c)
	r := rtltest.NewRand(seed)
	free := r.Bool(2)
	p := compile(t, d, cycle.Options{FreeInit: free})
	m, f := p.New(), p.Module()
	model := newRef(f, free)
	// settle runs both and reports whether they came to rest.
	settle := func(set map[rtl.NetID]rtl.Const) bool {
		err := m.Settle()
		rest := model.settle(set)
		if rest != (err == nil) ||
			err != nil && !errors.Is(err, cycle.ErrUnsettled) {
			t.Fatalf("seed %d: %v, but the reference settles: %v\n%s",
				seed, err, rest, rtl.Encode(d))
		}
		return rest
	}
	first := map[rtl.NetID]rtl.Const{}
	for _, x := range f.Ports {
		if r.Bool(2) && x.Dir != rtl.Out {
			first[x.Net] = r.Const(f.Net(x.Net).Width, "01")
			m.Set(x.Net, first[x.Net])
		}
	}
	if !settle(first) {
		return
	}
	check := func(step string) {
		t.Helper()
		for i := 1; i < len(f.Nets); i++ {
			got := m.Get(rtl.NetID(i))
			if want := toConst(model.val[i]); got != want {
				t.Fatalf("seed %d, %s: %s = %s, want %s\n%s", seed, step,
					f.Nets[i].Name, got, want, rtl.Encode(d))
			}
		}
		for i := range f.Cells {
			for a, w := range model.mem[rtl.CellID(i)] {
				got := m.Word(rtl.CellID(i), a)
				if want := toConst(w); got != want {
					t.Fatalf("seed %d, %s: %s(%d) = %s, want %s\n%s", seed,
						step, f.Cells[i].Name, a, got, want, rtl.Encode(d))
				}
			}
		}
	}
	check("power-up")
	for step := range 40 {
		set := map[rtl.NetID]rtl.Const{}
		for _, x := range f.Ports {
			n := f.Net(x.Net)
			clock := n.Name == "clk" || n.Name == "clk2"
			if x.Dir == rtl.Out || !clock && !r.Bool(3) {
				continue
			}
			from := "01"
			if step%8 == 7 && !c.Defined {
				from = "01xz"
			}
			set[x.Net] = r.Const(n.Width, from)
			if !m.Set(x.Net, set[x.Net]) {
				t.Fatalf("cannot set %s", n.Name)
			}
		}
		if !settle(set) {
			return
		}
		check(fmt.Sprintf("step %d", step))
	}
}

// TestRefinement: a value the evaluator gives in spite of unknown
// inputs is the value for every choice of the unknown bits, over whole
// runs. This is what makes x sound in the agreement law.
func TestRefinement(t *testing.T) {
	n := *seeds
seeds:
	for seed := range n {
		d := rtltest.Random(seed, rtltest.Config{
			Mems: true, Latches: true, Hier: true, Loops: seed%2 == 1,
		})
		r := rtltest.NewRand(seed)
		p := compile(t, d, cycle.Options{})
		some := p.New() // with x in the inputs and the state
		full := p.New()
		f := p.Module()
		for i := range f.Cells {
			c := &f.Cells[i]
			if c.Reg != nil {
				full.SetState(c.Y, fill(r, some.Get(c.Y)))
			}
			if c.Mem == nil {
				continue
			}
			for a := range c.Mem.Depth {
				id := rtl.CellID(i)
				full.SetWord(id, a, fill(r, some.Word(id, a)))
			}
		}
		for step := range 30 {
			for _, x := range f.Ports {
				n := f.Net(x.Net)
				if x.Dir == rtl.Out {
					continue
				}
				v := r.Const(n.Width, "0101x")
				if n.Name == "clk" {
					v = rtl.Uint(1, uint64(step&1))
				}
				some.Set(x.Net, v)
				full.Set(x.Net, fill(r, v))
			}
			if some.Settle() != nil || full.Settle() != nil {
				continue seeds
			}
			for i := 1; i < len(f.Nets); i++ {
				a, b := some.Get(rtl.NetID(i)), full.Get(rtl.NetID(i))
				for j := range a.Width() {
					if a.Bit(j).Defined() && a.Bit(j) != b.Bit(j) {
						t.Fatalf("seed %d, step %d: %s is %s but %s with "+
							"known inputs\n%s", seed, step, f.Nets[i].Name,
							a, b, rtl.Encode(d))
					}
				}
			}
		}
	}
}

// fill replaces x by random bits.
func fill(r *rtltest.Rand, c rtl.Const) rtl.Const {
	b := []byte(c)
	for i := range b {
		if b[i] == 'x' {
			b[i] = "01"[r.Intn(2)]
		}
	}
	return rtl.Const(b)
}

func load(t testing.TB, name string) *rtl.Design {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "testdata", name+".rtl"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := rtl.Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// TestCounter runs the counter example through an asynchronous reset in
// the middle of a cycle.
func TestCounter(t *testing.T) {
	p := compile(t, load(t, "counter"), cycle.Options{})
	m := p.New()
	clk, rst, en := p.Net("clk"), p.Net("rst_n"), p.Net("en")
	m.SetUint(clk, 0)
	m.SetUint(rst, 1)
	m.SetUint(en, 1)
	want := func(v uint64) {
		t.Helper()
		if got, ok := m.Uint(p.Net("count")); !ok || got != v {
			t.Fatalf("count = %s, want %d", m.Get(p.Net("count")), v)
		}
	}
	for i := range 20 {
		if err := m.Tick(clk); err != nil {
			t.Fatal(err)
		}
		want(uint64(i+1) % 16)
	}
	m.SetUint(rst, 0)
	if err := m.Settle(); err != nil {
		t.Fatal(err)
	}
	want(0)
	if err := m.Tick(clk); err != nil {
		t.Fatal(err)
	}
	want(0)
	// The reset released with the edge: sampled after the change.
	m.SetUint(rst, 1)
	m.SetUint(clk, 1)
	if err := m.Settle(); err != nil {
		t.Fatal(err)
	}
	want(1)
	m.SetUint(en, 0)
	m.SetUint(clk, 0)
	if err := m.Tick(clk); err != nil {
		t.Fatal(err)
	}
	want(1)
}

// TestRAM checks that the RAM example reads the old word.
func TestRAM(t *testing.T) {
	p := compile(t, load(t, "ram"), cycle.Options{})
	m := p.New()
	clk := p.Net("clk")
	step := func(we, addr, din uint64, want string) {
		t.Helper()
		m.SetUint(p.Net("we"), we)
		m.SetUint(p.Net("addr"), addr)
		m.SetUint(p.Net("din"), din)
		if err := m.Tick(clk); err != nil {
			t.Fatal(err)
		}
		if got := m.Get(p.Net("dout")); string(got) != want {
			t.Fatalf("dout = %s, want %s", got, want)
		}
	}
	m.SetUint(clk, 0)
	step(1, 3, 0x5a, "xxxxxxxx")
	step(1, 3, 0xff, "01011010")
	step(0, 3, 0, "11111111")
	step(0, 4, 0, "xxxxxxxx")
}

func TestCloneAndState(t *testing.T) {
	p := compile(t, load(t, "counter"), cycle.Options{})
	m := p.New()
	clk := p.Net("clk")
	m.SetUint(clk, 0)
	m.SetUint(p.Net("rst_n"), 1)
	m.SetUint(p.Net("en"), 1)
	c := m.Clone() // with staged inputs
	c.SetState(p.Net("q"), "1001")
	for _, x := range []*cycle.Machine{m, c} {
		if err := x.Tick(clk); err != nil {
			t.Fatal(err)
		}
	}
	if a, b := m.Get(p.Net("count")), c.Get(p.Net("count")); a != "0001" ||
		b != "1010" {
		t.Fatalf("got %s and %s", a, b)
	}
	if m.Set(p.Net("count"), "0000") || m.Set(clk, "00") ||
		c.SetState(p.Net("q"), "0") || c.SetState(p.Net("count"), "0000") {
		t.Fatal("a bad Set was accepted")
	}
}

// TestUnsettled: registers changing each other forever end in an error,
// not a hang, and the machine can go on.
func TestUnsettled(t *testing.T) {
	m := rtl.NewModule("ring")
	d := &rtl.Design{Top: "ring", Modules: []*rtl.Module{m}}
	b := rtl.NewBuilder(d, m)
	run := b.Port("run", rtl.In, 1)
	q := b.Port("q", rtl.Out, 1)
	b.Dff(q, rtl.Reg{
		Clock: m.Sig(run), D: m.Sig(q),
		Reset: rtl.ResetLoad, Rst: m.Sig(run), Load: b.Not(m.Sig(q)),
		Init: "0", InitFrom: rtl.InitDecl,
	})
	p := compile(t, d, cycle.Options{})
	x := p.New()
	x.SetUint(run, 0)
	if err := x.Settle(); err != nil {
		t.Fatal(err)
	}
	x.SetUint(run, 1)
	if err := x.Settle(); !errors.Is(err, cycle.ErrUnsettled) {
		t.Fatalf("got %v", err)
	}
	x.SetUint(run, 0)
	if err := x.Settle(); err != nil {
		t.Fatal(err)
	}
}

// TestRipple counts with registers that clock each other: a chain of
// derived clocks within one instant.
func TestRipple(t *testing.T) {
	const n = 12
	m := rtl.NewModule("ripple")
	d := &rtl.Design{Top: "ripple", Modules: []*rtl.Module{m}}
	b := rtl.NewBuilder(d, m)
	clk := b.Port("clk", rtl.In, 1)
	count := b.Port("count", rtl.Out, n)
	clock, neg := m.Sig(clk), false
	var all rtl.Sig
	for range n {
		q := b.Net("q", 1)
		b.Dff(q, rtl.Reg{
			Clock: clock, ClockNeg: neg, D: b.Not(m.Sig(q)),
			Init: "0", InitFrom: rtl.InitDecl,
		})
		clock, neg = m.Sig(q), true
		all = rtl.Cat(clock, all)
	}
	b.Assign(count, all)
	p := compile(t, d, cycle.Options{})
	x := p.New()
	x.SetUint(clk, 0)
	for i := range uint64(5000) {
		if err := x.Tick(clk); err != nil {
			t.Fatal(err)
		}
		if got, _ := x.Uint(count); got != (i+1)%(1<<n) {
			t.Fatalf("count = %d after %d cycles", got, i+1)
		}
	}
}

// lutModel gives the example primitive LUT2 its behaviour.
func lutModel(inst *rtl.Instance) (*rtl.Module, error) {
	if inst.Of != "LUT2" {
		return nil, nil
	}
	init, ok := inst.Param("INIT")
	if !ok {
		return nil, errors.New("no INIT")
	}
	m := rtl.NewModule("LUT2")
	b := rtl.NewBuilder(nil, m)
	i := b.Port("I", rtl.In, 2)
	o := b.Port("O", rtl.Out, 1)
	b.Assign(o, b.Bmux(1, rtl.C(init.Bits), m.Sig(i)))
	return m, nil
}

// TestModels runs a mapped netlist of primitives through their models,
// and without them.
func TestModels(t *testing.T) {
	prim := rtl.NewModule("LUT2")
	prim.Kind = rtl.Primitive
	pb := rtl.NewBuilder(nil, prim)
	pb.Port("I", rtl.In, 2)
	pb.Port("O", rtl.Out, 1)
	m := rtl.NewModule("top")
	d := &rtl.Design{Top: "top", Modules: []*rtl.Module{prim, m}}
	b := rtl.NewBuilder(d, m)
	in := b.Port("i", rtl.In, 2)
	for _, x := range []struct {
		out  string
		init rtl.Const
	}{{"x", "0110"}, {"a", "1000"}} {
		o := b.Port(x.out, rtl.Out, 1)
		b.Instance("lut_"+x.out, rtl.Instance{
			Of: "LUT2",
			Params: []rtl.Param{
				{Name: "INIT", Kind: rtl.ParamBits, Bits: x.init},
			},
			Conns: []rtl.Conn{
				{Port: "I", Sig: m.Sig(in)},
				{Port: "O", Dir: rtl.Out, Sig: m.Sig(o)},
			},
		})
	}
	p := compile(t, d, cycle.Options{Models: lutModel})
	x := p.New()
	for v := range uint64(4) {
		x.SetUint(p.Net("i"), v)
		if err := x.Settle(); err != nil {
			t.Fatal(err)
		}
		a, _ := x.Uint(p.Net("a"))
		s, _ := x.Uint(p.Net("x"))
		if a != v>>1&v || s != v>>1^v&1 {
			t.Errorf("i = %d: a = %d, x = %d", v, a, s)
		}
	}
	p = compile(t, d, cycle.Options{})
	x = p.New()
	if err := x.Settle(); err != nil {
		t.Fatal(err)
	}
	if got := x.Get(p.Net("a")); got != "x" {
		t.Errorf("black box output is %s", got)
	}
	if !x.Set(p.Net("a"), "1") {
		t.Error("a black box output cannot be set")
	}
	bad := func(*rtl.Instance) (*rtl.Module, error) {
		return rtl.NewModule("empty"), nil
	}
	if _, err := cycle.Compile(d, "top",
		cycle.Options{Models: bad}); err == nil {
		t.Error("a model without ports was accepted")
	}
}

// Benchmark5k is the size of neorv32_cpu: about 5000 cells, a tenth of
// them registers. One op is one clock cycle with changing inputs;
// 10,000 of them must stay in the range of seconds.
func Benchmark5k(b *testing.B) {
	d := rtltest.Random(7, rtltest.Config{
		Cells: 4300, MaxWidth: 32, Mems: true, Defined: true,
	})
	p := compile(b, d, cycle.Options{})
	m, f := p.New(), p.Module()
	r := rtltest.NewRand(1)
	clk := p.Net("clk")
	m.SetUint(clk, 0)
	b.ResetTimer()
	for range b.N {
		for _, x := range f.Ports {
			if x.Dir == rtl.In && x.Net != clk {
				m.SetUint(x.Net, r.Uint64())
			}
		}
		if err := m.Tick(clk); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(len(f.Cells)-1), "cells")
	b.ReportMetric(float64(m.Steps())/float64(b.N), "ops/cycle")
}

// TestBitDeps: an output bit does not change with an operand bit that
// BitDeps leaves out, which loop search and bit-blasting rely on.
func TestBitDeps(t *testing.T) {
	for seed := range 10**seeds + 1 {
		if seed == 10**seeds {
			seed = 1162 // an x in a sum reached the bits below it
		}
		d := rtltest.Random(seed, rtltest.Config{Cells: 1, Mems: true})
		p := compile(t, d, cycle.Options{})
		f := p.Module()
		res := rtl.NewResolver(f)
		r := rtltest.NewRand(seed)
		for i := range f.Cells {
			c := &f.Cells[i]
			if !c.Kind.Comb() && c.Mem == nil {
				continue
			}
			c.Outputs(func(_ string, out rtl.NetID) {
				for bit := range f.Net(out).Width {
					uses := map[rtl.SigBit]bool{}
					f.BitDeps(c, out, bit, func(b rtl.SigBit) {
						uses[res.Bit(b)] = true
					})
					independent(t, p, r, seed, out, bit, uses)
				}
			})
		}
	}
}

// independent flips the inputs not in uses and compares one output bit.
func independent(
	t *testing.T, p *cycle.Program, r *rtltest.Rand, seed uint64,
	out rtl.NetID, bit int, uses map[rtl.SigBit]bool,
) {
	t.Helper()
	f := p.Module()
	// Bits of other cells' outputs cannot be set: a cell that reads
	// them is skipped by treating them as used.
	a, b := p.New(), p.New()
	for _, x := range f.Ports {
		if x.Dir != rtl.In {
			continue
		}
		v := []byte(r.Const(f.Net(x.Net).Width, "01"))
		a.Set(x.Net, rtl.Const(v))
		clock := f.Net(x.Net).Name == "clk"
		for i := range v {
			at := len(v) - 1 - i
			if !clock && !uses[rtl.SigBit{Net: x.Net, Bit: i}] {
				v[at] ^= 1
			}
		}
		b.Set(x.Net, rtl.Const(v))
	}
	for b := range uses {
		if b.Net != 0 && !isInput(f, b.Net) {
			return
		}
	}
	if a.Settle() != nil || b.Settle() != nil {
		return
	}
	if x, y := a.Get(out).Bit(bit), b.Get(out).Bit(bit); x != y {
		t.Fatalf("seed %d: %s[%d] changes from %s to %s with a bit that "+
			"BitDeps leaves out\n%s", seed, f.Net(out).Name, bit, x, y,
			rtl.Encode(&rtl.Design{Modules: []*rtl.Module{f}}))
	}
}

func isInput(f *rtl.Module, n rtl.NetID) bool {
	p, ok := f.Port(f.Net(n).Name)
	return ok && p.Dir == rtl.In
}
