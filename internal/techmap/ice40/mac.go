package ice40

import "github.com/connerohnesorge/gohard/v3/internal/rtl"

// mac is SB_MAC16: four 8x8 multipliers with an adder tree and two
// 16-bit accumulators, written with the signal names of cells_sim.v.
func (x *model) mac() {
	b := x.b
	zero := func(w int) rtl.Sig { return rtl.C(rtl.Fill(w, rtl.Zero)) }
	neg := x.flag("NEG_TRIGGER")
	ce := x.in("CE")
	// reg returns d through a register, which is there but not used if
	// the parameter is 0.
	reg := func(use bool, d rtl.Sig, rst string, hold rtl.Sig) rtl.Sig {
		if !use {
			return d
		}
		en := ce
		if hold != nil {
			en = b.And(ce, b.Not(hold))
		}
		w := d.Width()
		q := b.Net("r", w)
		b.Dff(q, rtl.Reg{
			Clock: x.in("CLK"), ClockNeg: neg, D: d, En: en,
			Reset: rtl.ResetAsync, Rst: x.in(rst),
			Value: rtl.Fill(w, rtl.Zero),
		})
		return b.M.Sig(q)
	}
	c := reg(x.flag("C_REG"), x.in("C"), "IRSTTOP", x.in("CHOLD"))
	a := reg(x.flag("A_REG"), x.in("A"), "IRSTTOP", x.in("AHOLD"))
	bb := reg(x.flag("B_REG"), x.in("B"), "IRSTBOT", x.in("BHOLD"))
	d := reg(x.flag("D_REG"), x.in("D"), "IRSTBOT", x.in("DHOLD"))

	byBytes := x.flag("MODE_8x8")
	as, bs := x.flag("A_SIGNED"), x.flag("B_SIGNED")
	half := func(s rtl.Sig, high, signed bool) rtl.Sig {
		if high {
			return s.Slice(8, 8).Extend(16, signed)
		}
		return s.Slice(0, 8).Extend(16, signed && byBytes)
	}
	mul := func(p, q rtl.Sig) rtl.Sig { return b.MulTo(16, p, q, false) }
	ah, al := half(a, true, as), half(a, false, as)
	bh, bl := half(bb, true, bs), half(bb, false, bs)
	f := mul(ah, bh)
	j := mul(al.Slice(0, 8).Extend(16, false), bh)
	k := mul(ah, bl.Slice(0, 8).Extend(16, false))
	g := mul(al, bl)
	f = reg(x.flag("TOP_8x8_MULT_REG"), f, "IRSTTOP", nil)
	g = reg(x.flag("BOT_8x8_MULT_REG"), g, "IRSTBOT", nil)
	if x.flag("PIPELINE_16x16_MULT_REG1") {
		if byBytes {
			// Their registers never load in this mode.
			x.failf("PIPELINE_16x16_MULT_REG1 in 8x8 mode has no model")
		}
		j = reg(true, j, "IRSTTOP", nil)
		k = reg(true, k, "IRSTBOT", nil)
	}
	shl := func(s rtl.Sig, n int, signed bool) rtl.Sig {
		s = s.Extend(24, signed)
		return rtl.Cat(s, zero(n)).Extend(32, false)
	}
	// Bits above the 24th of the sign-extended terms leave the 32 bits.
	l := b.Add(b.Add(g.Extend(32, false), shl(k, 8, as)),
		b.Add(shl(j, 8, bs), rtl.Cat(f, zero(16))))
	if x.flag("PIPELINE_16x16_MULT_REG2") {
		if byBytes {
			x.failf("PIPELINE_16x16_MULT_REG2 in 8x8 mode has no model")
		}
		l = reg(true, l, "IRSTBOT", nil)
	}

	q, s := b.Net("Q", 16), b.Net("S", 16)
	pick := func(n int, of ...rtl.Sig) rtl.Sig { return of[n] }
	// The lower half.
	y := b.M.Sig(s)
	if x.flag("BOTADDSUB_UPPERINPUT") {
		y = d
	}
	z := pick(x.number("BOTADDSUB_LOWERINPUT", 2), bb, g, l.Slice(0, 16),
		rtl.Repeat(x.in("SIGNEXTIN"), 16))
	sub := x.in("ADDSUBBOT")
	lci := pick(x.number("BOTADDSUB_CARRYSELECT", 2), zero(1),
		rtl.C("1"), x.in("ACCUMCI"), x.in("CI"))
	sum := func(p, y, sub, ci rtl.Sig) (v, co rtl.Sig) {
		t := b.Add(b.Add(p.Extend(17, false),
			b.Xor(y, rtl.Repeat(sub, 16)).Extend(17, false)),
			ci.Extend(17, false))
		return t.Slice(0, 16), t.Slice(16, 1)
	}
	yz, lco := sum(z, y, sub, lci)
	r := b.Mux(x.in("OLOADBOT"), d, b.Xor(yz, rtl.Repeat(sub, 16)))
	// The upper half.
	w := b.M.Sig(q)
	if x.flag("TOPADDSUB_UPPERINPUT") {
		w = c
	}
	u := pick(x.number("TOPADDSUB_LOWERINPUT", 2), a, f, l.Slice(16, 16),
		rtl.Repeat(z.Slice(15, 1), 16))
	subT := x.in("ADDSUBTOP")
	hci := pick(x.number("TOPADDSUB_CARRYSELECT", 2), zero(1),
		rtl.C("1"), lco, b.Xor(lco, sub))
	xw, co := sum(u, w, subT, hci)
	p := b.Mux(x.in("OLOADTOP"), c, b.Xor(xw, rtl.Repeat(subT, 16)))
	acc := func(q rtl.NetID, d rtl.Sig, rst, hold string) {
		b.Dff(q, rtl.Reg{
			Clock: x.in("CLK"), ClockNeg: neg, D: d,
			En:    b.And(ce, b.Not(x.in(hold))),
			Reset: rtl.ResetAsync, Rst: x.in(rst),
			Value: rtl.Fill(16, rtl.Zero),
		})
	}
	acc(q, p, "ORSTTOP", "OHOLDTOP")
	acc(s, r, "ORSTBOT", "OHOLDBOT")
	x.drive("O", rtl.Cat(
		pick(x.number("TOPOUTPUT_SELECT", 2), p, b.M.Sig(q), f,
			l.Slice(16, 16)),
		pick(x.number("BOTOUTPUT_SELECT", 2), r, b.M.Sig(s), g,
			l.Slice(0, 16))))
	x.drive("ACCUMCO", co)
	x.drive("CO", b.Xor(co, subT))
	x.drive("SIGNEXTOUT", u.Slice(15, 1))
}
