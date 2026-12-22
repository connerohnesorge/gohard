package export

import (
	"errors"
	"fmt"
	mathbits "math/bits"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// unary and binary list the word-level cells whose operands are
// extended to the width of the result.
var (
	unary = map[string]rtl.Kind{
		"$not": rtl.Not, "$neg": rtl.Neg,
	}
	reduce = map[string]rtl.Kind{
		"$reduce_and": rtl.ReduceAnd, "$reduce_or": rtl.ReduceOr,
		"$reduce_xor": rtl.ReduceXor, "$reduce_bool": rtl.ReduceOr,
	}
	binary = map[string]rtl.Kind{
		"$and": rtl.And, "$or": rtl.Or, "$xor": rtl.Xor,
		"$xnor": rtl.Xnor, "$add": rtl.Add, "$sub": rtl.Sub,
		"$div": rtl.Div, "$mod": rtl.Mod, "$modfloor": rtl.ModFloor,
	}
	shift = map[string]rtl.Kind{
		"$shl": rtl.Shl, "$sshl": rtl.Shl, "$shr": rtl.Shr,
		"$sshr": rtl.Sshr,
	}
	compare = map[string]rtl.Kind{
		"$eq": rtl.Eq, "$ne": rtl.Ne, "$lt": rtl.Lt, "$le": rtl.Le,
		"$gt": rtl.Gt, "$ge": rtl.Ge,
	}
	property = map[string]rtl.Kind{
		"$assert": rtl.Assert, "$assume": rtl.Assume,
		"$cover": rtl.Cover,
	}
	gate = map[string]rtl.Kind{
		"$_AND_": rtl.And, "$_OR_": rtl.Or, "$_XOR_": rtl.Xor,
		"$_XNOR_": rtl.Xnor, "$_NOT_": rtl.Not,
	}
	regs = map[string]rtl.ResetKind{
		"$dff": rtl.ResetNone, "$dffe": rtl.ResetNone,
		"$adff": rtl.ResetAsync, "$adffe": rtl.ResetAsync,
		"$sdff": rtl.ResetSync, "$sdffe": rtl.ResetSync,
		"$sdffce": rtl.ResetSync, "$aldff": rtl.ResetLoad,
		"$aldffe": rtl.ResetLoad, "$dlatch": rtl.ResetNone,
		"$adlatch": rtl.ResetAsync,
	}
)

func (r *raiser) cell(c *Cell, attrs []rtl.Attr) error {
	name := irName(c.ID)
	a, b, y := c.Port("A"), c.Port("B"), c.Port("Y")
	as, bs := r.flag(c, "A_SIGNED"), r.flag(c, "B_SIGNED")
	w := y.Width()
	// add places the main cell of c, whose result has cw bits.
	add := func(x rtl.Cell, cw int) error {
		x.Name, x.Attrs = name, attrs
		id, err := r.output(name+"_y", y, cw)
		if err != nil {
			return err
		}
		r.b.Cell(x, id, 0)
		return nil
	}
	if len(a) == 0 && c.Type[0] == '$' && !isReg(c.Type) &&
		c.Type != "$mem_v2" {
		return errors.New("no operand A")
	}
	if len(y) == 0 && c.Type[0] == '$' && !isReg(c.Type) &&
		c.Type != "$mem_v2" && property[c.Type] == 0 {
		return nil // drives nothing
	}
	needB := func(n int) error {
		if len(b) == 0 || n >= 0 && b.Width() != n {
			return errors.New("operand B has a wrong width")
		}
		return nil
	}
	switch t := c.Type; {
	case t == "$pos" || t == "$_BUF_" || t == "$buf":
		return r.connect(y, a.Extend(w, as))
	case unary[t] != 0:
		return add(rtl.Cell{Kind: unary[t], A: a.Extend(w, as)}, w)
	case reduce[t] != 0:
		return add(rtl.Cell{Kind: reduce[t], A: a}, 1)
	case t == "$reduce_xnor" || t == "$logic_not":
		k := rtl.ReduceOr
		if t == "$reduce_xnor" {
			k = rtl.ReduceXor
		}
		return add(rtl.Cell{Kind: rtl.Not, A: r.b.Unary(k, a)}, 1)
	case t == "$logic_and" || t == "$logic_or":
		if err := needB(-1); err != nil {
			return err
		}
		k := rtl.And
		if t == "$logic_or" {
			k = rtl.Or
		}
		return add(rtl.Cell{
			Kind: k, A: r.b.Unary(rtl.ReduceOr, a),
			B: r.b.Unary(rtl.ReduceOr, b),
		}, 1)
	case binary[t] != 0:
		if err := needB(-1); err != nil {
			return err
		}
		k, s, n := binary[t], as && bs, w
		if k == rtl.Div || k == rtl.Mod || k == rtl.ModFloor {
			n = max(w, a.Width(), b.Width())
		}
		return r.cut(name, y, n, func(y rtl.NetID) {
			r.b.Cell(rtl.Cell{
				Name: name, Kind: k, Signed: s && k.TakesSigned(),
				A: a.Extend(n, s), B: b.Extend(n, s),
				Meta: rtl.Meta{Attrs: attrs},
			}, y, 0)
		})
	case t == "$mul":
		if err := needB(-1); err != nil {
			return err
		}
		return add(rtl.Cell{
			Kind: rtl.Mul, A: a, B: b, Signed: as && bs,
		}, w)
	case t == "$macc_v2":
		return r.macc(c, add, w)
	case shift[t] != 0:
		if err := needB(-1); err != nil {
			return err
		}
		if bs {
			return errors.New("a signed shift amount")
		}
		k, n := shift[t], max(w, a.Width())
		if k == rtl.Sshr && !as {
			k = rtl.Shr
		}
		return r.cut(name, y, n, func(y rtl.NetID) {
			r.b.Cell(rtl.Cell{
				Name: name, Kind: k, A: a.Extend(n, as), B: b,
				Meta: rtl.Meta{Attrs: attrs},
			}, y, 0)
		})
	case t == "$shiftx" || t == "$shift":
		if err := needB(-1); err != nil {
			return err
		}
		if bs {
			fill := rtl.X
			if t == "$shift" {
				a, fill = a.Extend(max(w, a.Width()), as), rtl.Zero
			}
			v, err := r.shiftBoth(a, b, w, fill)
			if err != nil {
				return err
			}
			return r.connect(y, v)
		}
		if t == "$shiftx" {
			return add(rtl.Cell{Kind: rtl.Shiftx, A: a, B: b}, w)
		}
		n := max(w, a.Width())
		return r.cut(name, y, n, func(y rtl.NetID) {
			r.b.Cell(rtl.Cell{
				Name: name, Kind: rtl.Shr, A: a.Extend(n, as), B: b,
				Meta: rtl.Meta{Attrs: attrs},
			}, y, 0)
		})
	case compare[t] != 0 || t == "$eqx" || t == "$nex":
		if err := needB(-1); err != nil {
			return err
		}
		k, s, n := compare[t], as && bs, max(a.Width(), b.Width())
		if t == "$eqx" {
			k = rtl.Eq
		} else if t == "$nex" {
			k = rtl.Ne
		}
		return add(rtl.Cell{
			Kind: k, Signed: s && k.TakesSigned(),
			A: a.Extend(n, s), B: b.Extend(n, s),
		}, 1)
	case t == "$mux" || t == "$_MUX_":
		return add(rtl.Cell{Kind: rtl.Mux, A: a, B: b, S: c.Port("S")}, w)
	case t == "$pmux":
		return add(rtl.Cell{Kind: rtl.Pmux, A: a, B: b, S: c.Port("S")}, w)
	case t == "$bmux":
		return add(rtl.Cell{Kind: rtl.Bmux, A: a, S: c.Port("S")}, w)
	case t == "$demux":
		return add(rtl.Cell{Kind: rtl.Demux, A: a, S: c.Port("S")}, w)
	case t == "$lut":
		v, _ := c.Param("LUT")
		if n := a.Width(); n > 20 || len(v.Bits) != 1<<n {
			return errors.New("bad table")
		}
		return add(rtl.Cell{Kind: rtl.Bmux, A: rtl.C(v.Bits), S: a}, w)
	case gate[t] != 0:
		return add(rtl.Cell{Kind: gate[t], A: a, B: b}, w)
	case t == "$_NAND_" || t == "$_NOR_":
		if err := needB(1); err != nil {
			return err
		}
		k := rtl.And
		if t == "$_NOR_" {
			k = rtl.Or
		}
		return add(rtl.Cell{Kind: rtl.Not, A: r.b.Binary(k, a, b, false)},
			w)
	case t == "$_ANDNOT_" || t == "$_ORNOT_":
		if err := needB(1); err != nil {
			return err
		}
		k := rtl.And
		if t == "$_ORNOT_" {
			k = rtl.Or
		}
		return add(rtl.Cell{Kind: k, A: a, B: r.b.Not(b)}, w)
	case t == "$tribuf" || t == "$_TBUF_":
		en := c.Port("EN")
		if t == "$_TBUF_" {
			en = c.Port("E")
		}
		r.b.Cell(rtl.Cell{
			Name: name, Kind: rtl.Tribuf, A: a, S: en, Bus: y,
			Meta: rtl.Meta{Attrs: attrs},
		}, 0, 0)
		return nil
	case property[t] != 0:
		r.b.Cell(rtl.Cell{
			Name: name, Kind: property[t], A: a, S: c.Port("EN"),
			Meta: rtl.Meta{Attrs: attrs},
		}, 0, 0)
		return nil
	case t == "$mem_v2":
		return r.memory(c, name, attrs)
	case isReg(t):
		return r.reg(c, name, attrs)
	case t[0] == '$' && r.mods[t] == nil:
		return errors.New("an unknown kind of cell")
	}
	return r.instance(c, name, attrs)
}

// shiftBoth returns w bits of a from the signed number by on. The bits
// outside a are fill.
func (r *raiser) shiftBoth(a, by rtl.Sig, w int, fill rtl.Bit) (
	rtl.Sig, error,
) {
	k := by.Width() - 1 // the sign
	n := min(k, mathbits.Len(uint(w-1)))
	// Down to -1<<n some bits of a may be left.
	below := rtl.C(rtl.Fill(1<<n, fill))
	if a.Width()+w+1<<n > rtl.MaxWidth {
		return nil, errors.New("a signed shift of too many bits")
	}
	shift := func(a, by rtl.Sig) rtl.Sig {
		if fill == rtl.X {
			return r.b.Shiftx(w, a, by)
		}
		a = a.Extend(max(w, a.Width()), false)
		return r.b.Binary(rtl.Shr, a, by, false).Slice(0, w)
	}
	neg := by.Slice(k, 1)
	if n == k {
		// With the sign inverted it counts from the least it can be.
		at := r.b.Not(neg)
		if k > 0 {
			at = rtl.Cat(at, by.Slice(0, k))
		}
		return shift(rtl.Cat(a, below), at), nil
	}
	at := rtl.C("0")
	if n > 0 {
		at = by.Slice(0, n)
	}
	near := r.b.Unary(rtl.ReduceAnd, by.Slice(n, k-n))
	far := rtl.C(rtl.Fill(w, fill))
	return r.b.Mux(neg,
		r.b.Mux(near, shift(rtl.Cat(a, below), at), far),
		shift(a, by.Slice(0, k))), nil
}

// cut calls f with the net for a result of n bits, of which y takes the
// low ones.
func (r *raiser) cut(
	name string, y rtl.Sig, n int, f func(y rtl.NetID),
) error {
	if n == y.Width() {
		id, err := r.output(name+"_y", y, n)
		if err == nil {
			f(id)
		}
		return err
	}
	id := r.m.AddNet(rtl.Net{Name: r.b.Name(name + "_y"), Width: n})
	f(id)
	return r.connect(y, r.m.Sig(id).Extend(y.Width(), false))
}

func (r *raiser) flag(c *Cell, name string) bool {
	v, _ := c.Param(name)
	return strings.Contains(string(v.Bits), "1")
}

func (r *raiser) macc(
	c *Cell, add func(rtl.Cell, int) error, w int,
) error {
	np, _ := c.Param("NPRODUCTS")
	na, _ := c.Param("NADDENDS")
	if np.int(0) != 1 || na.int(0) != 1 || r.flag(c, "ADDEND_NEGATED") ||
		r.flag(c, "A_SIGNED") != r.flag(c, "C_SIGNED") {
		return errors.New("only one product and one added term")
	}
	return add(rtl.Cell{
		Kind: rtl.Macc, A: c.Port("A"), B: c.Port("B"), C: c.Port("C"),
		Signed: r.flag(c, "A_SIGNED"), Sub: r.flag(c, "PRODUCT_NEGATED"),
	}, w)
}

func isReg(t string) bool {
	if _, ok := regs[t]; ok {
		return true
	}
	_, ok := bitReg(t)
	return ok
}

// A regShape is what the name of a single-bit register or latch says.
type regShape struct {
	kind                 rtl.ResetKind
	latch, en, ce        bool
	clkNeg, enNeg, rstLo bool
	value                rtl.Const
}

// bitReg takes names such as $_DFFE_PP0P_ apart: the letters are the
// polarities of clock, reset, reset value and enable.
func bitReg(t string) (s regShape, ok bool) {
	t, ok = strings.CutPrefix(t, "$_")
	t, ok2 := strings.CutSuffix(t, "_")
	base, code, ok3 := strings.Cut(t, "_")
	if !ok || !ok2 || !ok3 {
		return s, false
	}
	var form string // c clock, e enable, r reset, v value
	switch base {
	case "DFF", "DLATCH":
		form = "c"
		if len(code) == 3 {
			s.kind, form = rtl.ResetAsync, "crv"
		}
		s.latch = base == "DLATCH"
	case "DFFE":
		form, s.en = "ce", true
		if len(code) == 4 {
			s.kind, form = rtl.ResetAsync, "crve"
		}
	case "SDFF":
		s.kind, form = rtl.ResetSync, "crv"
	case "SDFFE", "SDFFCE":
		s.kind, form, s.en = rtl.ResetSync, "crve", true
		s.ce = base == "SDFFCE"
	case "ALDFF":
		s.kind, form = rtl.ResetLoad, "cr"
	case "ALDFFE":
		s.kind, form, s.en = rtl.ResetLoad, "cre", true
	default:
		return s, false
	}
	if len(form) != len(code) {
		return s, false
	}
	for i := range len(form) {
		x := code[i]
		neg := x == 'N'
		if form[i] == 'v' {
			if x != '0' && x != '1' {
				return s, false
			}
			s.value = rtl.Const(code[i : i+1])
			continue
		}
		if !neg && x != 'P' {
			return s, false
		}
		switch form[i] {
		case 'c':
			s.clkNeg = neg
		case 'e':
			s.enNeg = neg
		case 'r':
			s.rstLo = neg
		}
	}
	if s.latch {
		s.en, s.enNeg, s.clkNeg = true, s.clkNeg, false
	}
	return s, true
}

func (r *raiser) reg(c *Cell, name string, attrs []rtl.Attr) error {
	s, single := bitReg(c.Type)
	clk, en, rst, ad := "C", "E", "R", "AD"
	if s.kind == rtl.ResetLoad {
		rst = "L"
	}
	if !single {
		clk, en = "CLK", "EN"
		s.kind = regs[c.Type]
		s.latch = strings.HasSuffix(c.Type, "latch")
		s.en = len(c.Port("EN")) > 0
		s.ce = c.Type == "$sdffce"
		s.clkNeg = !s.latch && !r.flag(c, "CLK_POLARITY")
		s.enNeg = s.en && !r.flag(c, "EN_POLARITY")
		p := map[rtl.ResetKind]string{
			rtl.ResetAsync: "ARST", rtl.ResetSync: "SRST",
			rtl.ResetLoad: "ALOAD",
		}[s.kind]
		if p != "" {
			rst, s.rstLo = p, !r.flag(c, p+"_POLARITY")
			v, _ := c.Param(p + "_VALUE")
			s.value = v.Bits
		}
	}
	q := c.Port("Q")
	if len(q) == 0 {
		return nil
	}
	x := rtl.Reg{D: c.Port("D"), Reset: s.kind, RstLow: s.rstLo}
	if s.en {
		x.En = c.Port(en)
		if s.enNeg && len(x.En) == 1 {
			x.En = r.b.Not(x.En)
		}
	}
	if !s.latch {
		x.Clock, x.ClockNeg = c.Port(clk), s.clkNeg
	}
	switch s.kind {
	case rtl.ResetNone:
	case rtl.ResetLoad:
		x.Rst, x.Load = c.Port(rst), c.Port(ad)
	default:
		x.Rst, x.Value = c.Port(rst), s.value
		x.EnGatesReset = s.ce
	}
	init := make([]byte, q.Width())
	known := false
	for i, b := range q.Bits() {
		init[len(init)-1-i] = 'x'
		if v, ok := r.init[r.find(b)]; ok {
			init[len(init)-1-i] = v.String()[0]
			known = true
		}
	}
	if known {
		x.Init = rtl.Const(init)
		x.InitFrom = initFrom(c, &x)
	}
	kind := rtl.Dff
	if s.latch {
		kind = rtl.Latch
	}
	id, err := r.output(name+"_q", q, q.Width())
	if err != nil {
		return err
	}
	r.b.Cell(rtl.Cell{
		Name: name, Kind: kind, Reg: &x, Meta: rtl.Meta{Attrs: attrs},
	}, id, 0)
	return nil
}

// initFrom returns the origin the export noted, if it is still true.
func initFrom(c *Cell, x *rtl.Reg) rtl.InitFrom {
	v, _ := prop(c.Attrs, `\gohard.init_from`)
	if v.Text == rtl.InitReset.String() && (x.Reset == rtl.ResetLoad ||
		x.Reset != rtl.ResetNone && x.Init == x.Value) {
		return rtl.InitReset
	}
	return rtl.InitDecl
}

// maxCollide bounds the pairs of a read and a write port of a memory: a
// short text can have 1<<20 ports of each kind.
const maxCollide = 1 << 20

func (r *raiser) memory(c *Cell, name string, attrs []rtl.Attr) error {
	get := func(name string) int {
		v, _ := c.Param(name)
		return v.int(0)
	}
	mask := func(name string) rtl.Const {
		v, _ := c.Param(name)
		return v.Bits
	}
	one := func(m rtl.Const, i int) bool { return m.Bit(i) == rtl.One }
	depth, width, abits := get("SIZE"), get("WIDTH"), get("ABITS")
	nr, nw := get("RD_PORTS"), get("WR_PORTS")
	m := rtl.Memory{Depth: depth, Width: width}
	if depth < 1 || width < 1 || abits < 1 || width > rtl.MaxWidth ||
		depth > rtl.MaxMemBits/width || abits > rtl.MaxWidth ||
		nr*width != c.Port("RD_DATA").Width() ||
		nr*abits != c.Port("RD_ADDR").Width() ||
		nw*width != c.Port("WR_DATA").Width() ||
		nw*width != c.Port("WR_EN").Width() ||
		nw*abits != c.Port("WR_ADDR").Width() ||
		nw != c.Port("WR_CLK").Width() || nr != c.Port("RD_CLK").Width() ||
		nr != c.Port("RD_EN").Width() || nr != c.Port("RD_SRST").Width() {
		return errors.New("bad memory size")
	}
	if nr*nw > maxCollide {
		return errors.New("a memory with too many ports")
	}
	if off, _ := c.Param("OFFSET"); off.int(-1) != 0 {
		return errors.New("a memory whose first address is not 0")
	}
	if strings.Contains(string(mask("RD_WIDE_CONTINUATION")+
		mask("WR_WIDE_CONTINUATION")), "1") {
		return errors.New("a memory with wide ports")
	}
	at := func(port string, i, w int) rtl.Sig {
		return c.Port(port).Slice(i*w, w)
	}
	for i := range nw {
		if !one(mask("WR_CLK_ENABLE"), i) {
			return errors.New("a memory with a write port without clock")
		}
		m.Writes = append(m.Writes, rtl.WritePort{
			Addr: at("WR_ADDR", i, abits), Data: at("WR_DATA", i, width),
			En: at("WR_EN", i, width), Clock: at("WR_CLK", i, 1),
			ClockNeg: !one(mask("WR_CLK_POLARITY"), i),
			Srcs:     r.srcs(c.Attrs, `\gohard.write`+itoa(i)),
		})
	}
	for i := range nr {
		arst, ok := at("RD_ARST", i, 1).Const()
		if !ok || arst == "1" {
			return errors.New("a read port with an asynchronous reset")
		}
		data, err := r.output(name+"_q"+itoa(i),
			at("RD_DATA", i, width), width)
		if err != nil {
			return err
		}
		p := rtl.ReadPort{
			Addr: at("RD_ADDR", i, abits), Data: data,
			Srcs: r.srcs(c.Attrs, `\gohard.read`+itoa(i)),
		}
		if !one(mask("RD_CLK_ENABLE"), i) {
			m.Reads = append(m.Reads, p)
			continue
		}
		p.Clock = at("RD_CLK", i, 1)
		p.ClockNeg = !one(mask("RD_CLK_POLARITY"), i)
		if en := at("RD_EN", i, 1); !en.Same(rtl.C("1")) {
			p.En = en
		}
		word := func(name string) rtl.Const {
			c := mask(name)
			if len(c) < (i+1)*width {
				return rtl.Fill(width, rtl.X)
			}
			return c.Slice(i*width, width)
		}
		if rst := at("RD_SRST", i, 1); !rst.Same(rtl.C("0")) {
			p.Rst, p.Value = rst, word("RD_SRST_VALUE")
			if one(mask("RD_CE_OVER_SRST"), i) && len(p.En) > 0 {
				p.Rst = r.b.And(rst, p.En)
			}
		}
		if v := word("RD_INIT_VALUE"); v != rtl.Fill(width, rtl.X) {
			p.Init = v
		}
		for j := range nw {
			k := rtl.ReadOld
			if one(mask("RD_TRANSPARENCY_MASK"), i*nw+j) {
				k = rtl.ReadNew
			} else if one(mask("RD_COLLISION_X_MASK"), i*nw+j) {
				k = rtl.ReadX
			}
			p.Collide = append(p.Collide, k)
		}
		m.Reads = append(m.Reads, p)
	}
	init, unknown := mask("INIT"), rtl.Fill(width, rtl.X)
	for a := 0; a < depth && (a+1)*width <= len(init); a++ {
		if w := init.Slice(a*width, width); w != unknown {
			m.Init = append(m.Init, rtl.Word{Addr: a, Data: w})
		}
	}
	if len(m.Init) > 0 {
		m.InitFrom = rtl.InitDecl
	}
	r.b.Cell(rtl.Cell{
		Name: name, Kind: rtl.Mem, Mem: &m, Meta: rtl.Meta{Attrs: attrs},
	}, 0, 0)
	return nil
}

// guess makes a module for a cell type the netlist does not define, if
// it says the directions of the ports.
func (r *raiser) guess(c *Cell) (*rtl.Module, error) {
	m := rtl.NewModule(irName(c.Type))
	m.Kind, m.Entity = rtl.Primitive, m.Name
	for _, p := range c.Ports {
		if !p.HasDir || len(p.Sig) == 0 {
			return nil, fmt.Errorf("no module %s", c.Type)
		}
		id := m.AddNet(rtl.Net{
			Name: irName(p.ID), Width: p.Sig.Width(),
			Tri: p.Dir == rtl.InOut,
		})
		m.Ports = append(m.Ports, rtl.Port{Net: id, Dir: p.Dir})
	}
	r.mods[c.Type] = m
	r.lib = append(r.lib, m)
	r.guessed[m] = true
	return m, nil
}

func (r *raiser) instance(c *Cell, name string, attrs []rtl.Attr) error {
	of := r.mods[c.Type]
	if of == nil {
		var err error
		if of, err = r.guess(c); err != nil {
			return err
		}
	}
	r.used[of] = true
	x := rtl.Instance{Of: of.Name}
	for _, p := range c.Params {
		if of.Kind == rtl.Logic {
			return errors.New("parameters on a module with a body")
		}
		x.Params = append(x.Params,
			raiseParam(unescape(strings.TrimPrefix(p.ID, `\`)), p.Value))
	}
	slices.SortFunc(x.Params, func(a, b rtl.Param) int {
		return strings.Compare(a.Name, b.Name)
	})
	for _, p := range c.Ports {
		x, ok := of.Port(irName(p.ID))
		if !ok {
			return fmt.Errorf("%s has no port %s", c.Type, p.ID)
		}
		// guess has the widths of the first instance only.
		if w := of.Net(x.Net).Width; r.guessed[of] && len(p.Sig) > 0 &&
			p.Sig.Width() != w {
			return fmt.Errorf("port %s of %s has %d bits here and %d "+
				"elsewhere", p.ID, c.Type, p.Sig.Width(), w)
		}
	}
	for _, p := range of.Ports {
		n := of.Net(p.Net)
		k := slices.IndexFunc(c.Ports, func(x PortConn) bool {
			return irName(x.ID) == n.Name
		})
		var s rtl.Sig
		if k >= 0 {
			s = c.Ports[k].Sig
		}
		switch p.Dir {
		case rtl.In:
			if len(s) == 0 {
				s = rtl.C(rtl.Fill(n.Width, rtl.X))
			}
			s = s.Extend(n.Width, false)
		case rtl.Out:
			if len(s) == 0 {
				continue
			}
			id, err := r.output(name+"_"+n.Name, s, n.Width)
			if err != nil {
				return err
			}
			s = r.m.Sig(id)
		default:
			if len(s) == 0 {
				continue
			}
		}
		x.Conns = append(x.Conns, rtl.Conn{
			Port: n.Name, Dir: p.Dir, Sig: s,
		})
	}
	slices.SortFunc(x.Conns, func(a, b rtl.Conn) int {
		return strings.Compare(a.Port, b.Port)
	})
	r.b.Cell(rtl.Cell{
		Name: name, Kind: rtl.Inst, Inst: &x,
		Meta: rtl.Meta{Attrs: attrs},
	}, 0, 0)
	return nil
}
