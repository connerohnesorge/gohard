package infer_test

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/infer"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
)

// A shaper makes random designs of the shapes that the passes look for,
// each with variations that they must leave alone.
type shaper struct {
	*rtltest.Rand
	d    *rtl.Design
	m    *rtl.Module
	b    *rtl.Builder
	clk  rtl.Sig
	in   rtl.Sig // free inputs
	n    int
	opts infer.Options
}

func (g *shaper) bit() rtl.Sig { return g.in.Slice(g.Intn(g.in.Width()), 1) }

func (g *shaper) word(w int) rtl.Sig {
	return g.in.Slice(g.Intn(g.in.Width()-w+1), w)
}

func (g *shaper) out(s rtl.Sig) {
	g.n++
	n := g.b.Port(fmt.Sprintf("o%d", g.n), rtl.Out, s.Width())
	g.b.Assign(n, s)
}

// control is a register loading d with a random reset and enable; pick
// makes its constants.
func (g *shaper) control(d rtl.Sig, pick func() rtl.Const) rtl.Reg {
	r := rtl.Reg{Clock: g.clk, D: d, Init: pick(), InitFrom: rtl.InitDecl}
	if g.Bool(2) {
		r.En = g.bit()
	}
	r.Reset = []rtl.ResetKind{rtl.ResetNone, rtl.ResetSync,
		rtl.ResetAsync}[g.Intn(3)]
	if r.Reset != rtl.ResetNone {
		r.Rst, r.Value, r.RstLow = g.bit(), pick(), g.Bool(2)
	}
	return r
}

var encodings = []string{"", "none", "user", "one-hot", "binary", "auto",
	"odd"}

// machine adds a register of an enumeration type.
func (g *shaper) machine() {
	k := 2 + g.Intn(7)
	w := rtl.IntWidth(0, int64(k-1))
	name := fmt.Sprintf("t%d", len(g.d.Types))
	t := rtl.Type{Name: name, Kind: rtl.EnumType, Width: w}
	codes := rtl.BinaryCodes(k)
	for i := range k {
		t.Literals = append(t.Literals,
			rtl.Literal{Name: fmt.Sprintf("s%d", i), Code: codes[i]})
	}
	g.d.Types = append(g.d.Types, t)
	pick := func() rtl.Const { return codes[g.Intn(k)] }
	if g.Bool(3) {
		// Random codes, one bit longer.
		var user []string
		for len(user) < k {
			c := string(g.Const(w+1, "01"))
			if !slices.Contains(user, c) || g.Bool(200) {
				user = append(user, c)
			}
		}
		g.opts.Codes[name] = strings.Join(user, " ")
	}
	// The state alone, or a field of a record.
	path := "q" + strconv.Itoa(len(g.d.Types))
	total, at := w, 0
	record := g.Bool(3)
	if record {
		g.d.Types = append(g.d.Types, rtl.Type{Name: "r" + name,
			Kind: rtl.RecordType, Width: w + 3, Fields: []rtl.Field{
				{Name: "hi", Type: "two"},
				{Name: "state", Type: name},
				{Name: "lo", Type: "logic"},
			}})
		total, at = w+3, 1
	}
	q := g.b.Net(path, total)
	if record {
		g.m.Net(q).Type = "r" + name
	} else {
		g.m.Net(q).Type = name
	}
	if e := encodings[g.Intn(len(encodings))]; e != "" {
		g.m.Net(q).SetAttr(infer.EncodingAttr, e)
	}
	state := g.m.Sig(q).Slice(at, w)
	is := func() rtl.Sig {
		return g.b.Eq(state, rtl.C(pick()))
	}
	cond := func() rtl.Sig {
		switch g.Intn(5) {
		case 0:
			return is()
		case 1:
			return g.b.And(is(), g.bit())
		case 2:
			return g.b.Or(is(), g.bit())
		case 3:
			return g.b.Binary(rtl.Ne, rtl.C(pick()), state, false)
		}
		return g.bit()
	}
	var next func(depth int) rtl.Sig
	next = func(depth int) rtl.Sig {
		switch {
		case k == 1<<w && g.Bool(12):
			return g.word(w)
		case depth == 0 || g.Bool(5):
			if g.Bool(3) {
				return state
			}
			return rtl.C(pick())
		case g.Bool(3):
			var sel, cases []rtl.Sig
			for i := range k {
				sel = append(sel, g.b.Eq(state, rtl.C(codes[i])))
				cases = append(cases, next(depth-1))
			}
			return g.b.Pmux(next(depth-1), sel, cases)
		case w == 1 && g.Bool(3):
			return g.b.Xor(state, g.bit())
		}
		return g.b.Mux(cond(), next(depth-1), next(depth-1))
	}
	d := next(3)
	val := pick
	if record {
		d = rtl.Cat(g.word(2), d, g.b.Xor(g.m.Sig(q).Slice(0, 1), g.bit()))
		val = func() rtl.Const {
			return g.Const(2, "01") + pick() + g.Const(1, "01")
		}
	}
	r := g.control(d, val)
	if r.Reset == rtl.ResetSync && g.Bool(2) {
		r.Rst, r.EnGatesReset = cond(), len(r.En) > 0 && g.Bool(2)
	}
	if r.Init == r.Value {
		r.InitFrom = rtl.InitReset
	}
	g.b.Dff(q, r)
	g.out(is())
	g.out(cond())
	if g.Bool(2) {
		g.out(g.b.Binary(rtl.Lt, state, rtl.C(pick()), false))
	}
	if record || g.Bool(3) {
		g.out(g.m.Sig(q))
	}
}

func (g *shaper) counter() {
	w := 2 + g.Intn(5)
	q := g.b.Net("c", w)
	s := g.m.Sig(q)
	d := g.b.Mux(g.bit(), g.b.Add(s, rtl.C(g.Const(w, "01"))),
		g.b.Mux(g.bit(), g.b.Sub(s, rtl.C(rtl.Uint(w, 1))), g.word(w)))
	g.b.Dff(q, g.control(d, func() rtl.Const {
		return g.Const(w, "01")
	}))
	g.out(s)
}

func (g *shaper) shift() {
	w := 2 + g.Intn(6)
	q := g.b.Net("s", w)
	s := g.m.Sig(q)
	d := rtl.Cat(s.Slice(0, w-1), g.bit())
	if g.Bool(2) {
		d = rtl.Cat(g.bit(), s.Slice(1, w-1))
	}
	if g.Bool(2) {
		d = g.b.Mux(g.bit(), d, g.word(w))
	}
	g.b.Dff(q, g.control(d, func() rtl.Const {
		return g.Const(w, "01")
	}))
	g.out(s)
}

// product adds a multiplier whose sum may lose or extend bits.
func (g *shaper) product() {
	reg := func(s rtl.Sig) rtl.Sig {
		if g.Bool(2) {
			return s
		}
		n := g.b.Net("pr", s.Width())
		g.b.Dff(n, g.control(s, func() rtl.Const {
			return g.Const(s.Width(), "01")
		}))
		return g.m.Sig(n)
	}
	a, b := reg(g.word(2+g.Intn(4))), reg(g.word(2+g.Intn(4)))
	signed := g.Bool(2)
	pw := a.Width() + b.Width() - 2 + g.Intn(4)
	p := g.b.MulTo(pw, a, b, signed)
	if g.Bool(5) {
		g.out(p) // read twice
	}
	w := pw - 1 + g.Intn(4)
	if w <= pw {
		p = p.Slice(0, w)
	} else {
		p = p.Extend(w, g.Bool(2))
	}
	acc := g.b.Net("acc", w)
	c := g.m.Sig(acc)
	if g.Bool(2) {
		c = g.word(min(w, 6)).Extend(w, false)
	}
	var s rtl.Sig
	switch g.Intn(3) {
	case 0:
		s = g.b.Add(p, c)
	case 1:
		s = g.b.Add(c, p)
	default:
		s = g.b.Sub(c, p)
		if g.Bool(3) {
			s = g.b.Sub(p, c)
		}
	}
	g.b.Dff(acc, g.control(s, func() rtl.Const {
		return g.Const(w, "01")
	}))
	g.out(g.m.Sig(acc))
}

// memory adds a memory whose read address is a register.
func (g *shaper) memory() {
	aw, w := 1+g.Intn(3), 1+g.Intn(4)
	mem := rtl.Memory{Depth: 1 << aw, Width: w, InitFrom: rtl.InitDecl}
	for i := range mem.Depth {
		mem.Init = append(mem.Init, rtl.Word{Addr: i,
			Data: g.Const(w, "01")})
	}
	addr := g.b.Net("a", aw)
	r := g.control(g.word(aw), func() rtl.Const {
		return g.Const(aw, "01")
	})
	if g.Bool(2) {
		r.En = nil
	}
	g.b.Dff(addr, r)
	data := g.b.Net("rd", w)
	mem.Reads = []rtl.ReadPort{{Addr: g.m.Sig(addr), Data: data}}
	for range g.Intn(3) {
		en := g.bit()
		var ens []rtl.Sig
		for range w {
			ens = append(ens, en)
		}
		mem.Writes = append(mem.Writes, rtl.WritePort{Addr: g.word(aw),
			Data: g.word(w), En: rtl.Cat(ens...), Clock: g.clk,
			ClockNeg: g.Bool(6)})
	}
	g.b.Memory("mem", mem)
	g.out(g.m.Sig(data))
	if g.Bool(3) {
		g.out(g.m.Sig(addr))
	}
}

// shaped returns a random design and the options to run on it.
func shaped(seed uint64) (*rtl.Design, infer.Options) {
	g := &shaper{Rand: rtltest.NewRand(seed), d: &rtl.Design{}}
	g.opts.Codes = map[string]string{}
	g.d.AddFile("top.vhd", "")
	g.d.Types = []rtl.Type{{Name: "logic", Width: 1},
		{Name: "two", Kind: rtl.IntType, High: 3, Width: 2}}
	g.d.Top = "top"
	g.d.Modules = []*rtl.Module{rtl.NewModule("top")}
	g.m = g.d.Modules[0]
	g.b = rtl.NewBuilder(g.d, g.m)
	g.clk = g.m.Sig(g.b.Port("clk", rtl.In, 1))
	g.in = g.m.Sig(g.b.Port("in", rtl.In, 12))
	kinds := []func(){g.machine, g.machine, g.counter, g.shift,
		g.product, g.memory}
	for range 1 + g.Intn(3) {
		kinds[g.Intn(len(kinds))]()
	}
	return g.d, g.opts
}

func parse(t testing.TB, text []byte) *rtl.Design {
	t.Helper()
	d, err := rtl.Decode(text)
	if err != nil {
		t.Fatalf("%v\n%s", err, text)
	}
	return d
}

// differ runs two designs on the same inputs and describes the first
// output where the second does not agree. exact demands equal values;
// without it an x of either side agrees with anything.
func differ(t testing.TB, a, b *rtl.Design, seed uint64, exact bool) string {
	t.Helper()
	var ms [2]*cycle.Machine
	for i, d := range []*rtl.Design{a, b} {
		if err := rtl.Validate(d); err != nil {
			t.Fatalf("seed %d: %v\n%s", seed, err, rtl.Encode(d))
		}
		p, err := cycle.Compile(d, d.Top, cycle.Options{})
		if err != nil {
			t.Fatalf("seed %d: %v\n%s", seed, err, rtl.Encode(d))
		}
		ms[i] = p.New()
	}
	r := rtltest.NewRand(seed)
	fa, fb := ms[0].Program().Module(), ms[1].Program()
	for step := range 60 {
		for _, p := range fa.Ports {
			n := fa.Net(p.Net)
			if p.Dir == rtl.Out {
				continue
			}
			v := r.Const(n.Width, "01")
			if n.Name == "clk" {
				v = rtl.Uint(1, uint64(step&1))
			}
			ms[0].Set(p.Net, v)
			ms[1].Set(fb.Net(n.Name), v)
		}
		ea, eb := ms[0].Settle(), ms[1].Settle()
		if ea != nil {
			return ""
		}
		if eb != nil {
			return eb.Error()
		}
		for _, p := range fa.Ports {
			n := fa.Net(p.Net)
			x, y := ms[0].Get(p.Net), ms[1].Get(fb.Net(n.Name))
			for k := range x.Width() {
				i, j := x.Bit(k), y.Bit(k)
				if i != j && (exact || i.Defined() && j.Defined()) {
					return fmt.Sprintf("step %d: %s was %s, is %s", step,
						n.Name, x, y)
				}
			}
		}
	}
	return ""
}

func checkShaped(t testing.TB, seed uint64) *rtl.Design {
	t.Helper()
	d, o := shaped(seed)
	text := rtl.Encode(d)
	infer.Run(d, o)
	if s := differ(t, parse(t, text), d, seed, true); s != "" {
		t.Fatalf("seed %d, %v: %s\n%s\n%s", seed, o, s, text,
			rtl.Encode(d))
	}
	return d
}

// TestPreserve: the passes keep the outputs of designs full of the
// shapes they change, find all of those shapes, and running them again
// changes nothing but encodings already given.
func TestPreserve(t *testing.T) {
	n := uint64(3000)
	if testing.Short() {
		n = 300
	}
	seen := map[string]int{}
	for seed := range n {
		d := checkShaped(t, seed)
		for _, x := range d.Modules[0].Notes {
			seen[x.Kind]++
			if e, _ := x.Attr("encoding"); e != "" {
				seen[e]++
			}
			if e, _ := x.Attr("was"); e != "" {
				seen["recoded"]++
			}
		}
		for i := range d.Modules[0].Cells {
			c := &d.Modules[0].Cells[i]
			if c.Kind == rtl.Macc {
				seen["fused"]++
			}
			if c.Mem != nil && len(c.Mem.Reads[0].Clock) > 0 {
				seen["clocked"]++
			}
		}
	}
	for _, k := range []string{infer.NoteFSM, infer.NoteCounter,
		infer.NoteShift, infer.NoteMacc, "one-hot", "binary", "user",
		"recoded", "fused", "clocked"} {
		if seen[k] < int(n)/100 {
			t.Errorf("%s: only %d times in %d designs", k, seen[k], n)
		}
	}
}

func FuzzPreserve(f *testing.F) {
	f.Add(uint64(1))
	f.Fuzz(func(t *testing.T, seed uint64) { checkShaped(t, seed) })
}

// TestPreserveRandom: the passes also keep designs of arbitrary logic,
// with unknown values, latches, buses and loops.
func TestPreserveRandom(t *testing.T) {
	n := uint64(1500)
	if testing.Short() {
		n = 200
	}
	for seed := range n {
		c := rtltest.All
		c.Defined = seed%2 == 0
		c.Loops = seed%8 == 7
		d := rtltest.Random(seed, c)
		text := rtl.Encode(d)
		infer.Run(d, infer.Options{})
		if s := differ(t, parse(t, text), d, seed, false); s != "" {
			t.Fatalf("seed %d: %s\n%s\n%s", seed, s, text, rtl.Encode(d))
		}
	}
}

// TestDeterministic: equal designs give equal results.
func TestDeterministic(t *testing.T) {
	for seed := range uint64(100) {
		var out [2]string
		for i := range out {
			d, o := shaped(seed)
			fs := infer.Run(d, o)
			for k := range fs {
				fs[k].Module = nil
			}
			r, err := infer.Collect(d, nil)
			if err != nil {
				t.Fatal(err)
			}
			out[i] = fmt.Sprintf("%s%v%s", rtl.Encode(d), fs,
				r.Format(nil))
		}
		if out[0] != out[1] {
			t.Fatalf("seed %d: two runs differ", seed)
		}
	}
}

// TestMutants: the comparison of TestPreserve notices each of the
// mistakes that a pass could make.
func TestMutants(t *testing.T) {
	cells := func(d *rtl.Design, f func(c *rtl.Cell) bool) bool {
		for i := range d.Modules[0].Cells {
			if f(&d.Modules[0].Cells[i]) {
				return true
			}
		}
		return false
	}
	recoded := func(d *rtl.Design) *rtl.Cell {
		for i := range d.Modules[0].Cells {
			c := &d.Modules[0].Cells[i]
			if c.Kind == rtl.Dff && strings.Contains(
				d.Modules[0].Net(c.Y).Type, "$") {
				return c
			}
		}
		return nil
	}
	flip := func(c rtl.Const) rtl.Const {
		b := []byte(c)
		b[len(b)-1] ^= 1
		return rtl.Const(b)
	}
	for _, x := range []struct {
		name  string
		spoil func(d *rtl.Design) bool
	}{
		{"init code", func(d *rtl.Design) bool {
			c := recoded(d)
			if c == nil {
				return false
			}
			c.Reg.Init, c.Reg.InitFrom = flip(c.Reg.Init), rtl.InitDecl
			return true
		}},
		{"reset code", func(d *rtl.Design) bool {
			c := recoded(d)
			if c == nil || c.Reg.Value == "" {
				return false
			}
			c.Reg.Value, c.Reg.InitFrom = flip(c.Reg.Value), rtl.InitDecl
			return true
		}},
		{"next code", func(d *rtl.Design) bool {
			c := recoded(d)
			if c == nil {
				return false
			}
			b := c.Reg.D.Bits()
			b[0], b[1] = b[1], b[0]
			c.Reg.D = rtl.FromBits(b)
			return true
		}},
		{"decoded bit", func(d *rtl.Design) bool {
			for i := range d.Modules[0].Nets {
				n := &d.Modules[0].Nets[i]
				if strings.HasSuffix(n.Name, "$code") && n.Width > 1 {
					b := n.Assign.Bits()
					b[0], b[1] = b[1], b[0]
					n.Assign = rtl.FromBits(b)
					return true
				}
			}
			return false
		}},
		{"macc sign", func(d *rtl.Design) bool {
			return cells(d, func(c *rtl.Cell) bool {
				if c.Kind == rtl.Macc {
					c.Signed = !c.Signed
				}
				return c.Kind == rtl.Macc
			})
		}},
		{"macc sub", func(d *rtl.Design) bool {
			return cells(d, func(c *rtl.Cell) bool {
				if c.Kind == rtl.Macc {
					c.Sub = !c.Sub
				}
				return c.Kind == rtl.Macc
			})
		}},
		{"read old word", func(d *rtl.Design) bool {
			return cells(d, func(c *rtl.Cell) bool {
				if c.Mem == nil || len(c.Mem.Reads[0].Collide) == 0 {
					return false
				}
				c.Mem.Reads[0].Collide[0] = rtl.ReadOld
				return true
			})
		}},
		{"first word", func(d *rtl.Design) bool {
			return cells(d, func(c *rtl.Cell) bool {
				if c.Mem == nil || c.Mem.Reads[0].Init == "" {
					return false
				}
				c.Mem.Reads[0].Init = flip(c.Mem.Reads[0].Init)
				return true
			})
		}},
	} {
		tried, caught := 0, 0
		for seed := uint64(0); seed < 5000 && tried < 40; seed++ {
			d, o := shaped(seed)
			text := rtl.Encode(d)
			infer.Run(d, o)
			if !x.spoil(d) {
				continue
			}
			tried++
			if differ(t, parse(t, text), d, seed, true) != "" {
				caught++
			}
		}
		if tried < 10 || caught < tried/8 {
			t.Errorf("%s: caught %d of %d", x.name, caught, tried)
		}
		t.Logf("%s: caught %d of %d", x.name, caught, tried)
	}
}

// TestEdges: a state machine takes exactly the edges found, under
// exactly their conditions, before and after it gets another encoding.
func TestEdges(t *testing.T) {
	n := uint64(1500)
	if testing.Short() {
		n = 200
	}
	taken := 0
	for seed := range n {
		d, o := shaped(seed)
		if seed%2 == 0 {
			infer.Run(d, o)
		}
		p, err := cycle.Compile(d, d.Top, cycle.Options{})
		if err != nil {
			t.Fatal(err)
		}
		m, r, mod := p.New(), rtltest.NewRand(seed), d.Modules[0]
		probe := func(s rtl.Sig) rtl.Const {
			s = slices.Clone(s)
			for i := range s {
				if s[i].Net != 0 {
					s[i].Net = p.Net(mod.Net(s[i].Net).Name)
				}
			}
			return m.Probe(s)
		}
		set := func(clk string) {
			if clk == "0" {
				m.Set(p.Net("in"), r.Const(12, "01"))
			}
			m.Set(p.Net("clk"), rtl.Const(clk))
			if err := m.Settle(); err != nil {
				t.Fatal(err)
			}
		}
		fs := infer.Extract(d, mod, 0)
		state := func(f *infer.FSM) int {
			v := probe(f.Sig)
			return slices.IndexFunc(f.States,
				func(s infer.State) bool { return s.Code == v })
		}
		for range 40 {
			set("0")
			want := make([]int, len(fs))
			for i := range fs {
				f := &fs[i]
				want[i] = -1
				from := state(f)
				if from < 0 || f.States[from].Unreachable {
					t.Fatalf("seed %d: %s is in %d", seed, f.Name, from)
				}
				if f.Partial {
					continue
				}
				id := register(mod, f)
				if reg := mod.Cell(id).Reg; reg.Rst != nil &&
					!infer.OwnReset(mod, id) &&
					(probe(reg.Rst) == "1") != reg.RstLow {
					continue
				}
				for _, e := range f.Edges {
					if e.From != from || !holds(e.When, probe) {
						continue
					}
					if want[i] >= 0 {
						t.Fatalf("seed %d: %s leaves %d twice\n%s", seed,
							f.Name, from, rtl.Encode(d))
					}
					want[i] = e.To
				}
				if want[i] < 0 {
					t.Fatalf("seed %d: %s has no edge from %d\n%s", seed,
						f.Name, from, rtl.Encode(d))
				}
			}
			set("1")
			for i, w := range want {
				if got := state(&fs[i]); w >= 0 && got != w {
					t.Fatalf("seed %d: %s goes to %d, want %d\n%s", seed,
						fs[i].Name, got, w, rtl.Encode(d))
				} else if w >= 0 {
					taken++
				}
			}
		}
	}
	if taken < int(n)*10 {
		t.Errorf("only %d edges taken", taken)
	}
}

func holds(when [][]infer.Cond, probe func(rtl.Sig) rtl.Const) bool {
	return slices.ContainsFunc(when, func(cs []infer.Cond) bool {
		return !slices.ContainsFunc(cs, func(c infer.Cond) bool {
			return (probe(rtl.FromBits([]rtl.SigBit{c.Bit})) == "1") !=
				c.Value
		})
	})
}

// register returns the register of a state machine.
func register(m *rtl.Module, f *infer.FSM) rtl.CellID {
	n := rtl.NewResolver(m).Sig(f.Sig)[0].Net
	for i := range m.Cells {
		if m.Cells[i].Kind == rtl.Dff && m.Cells[i].Y == n {
			return rtl.CellID(i)
		}
	}
	return 0
}
