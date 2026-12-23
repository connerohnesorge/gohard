package synth

import (
	"errors"
	"math"
	"math/bits"

	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// This file is the word-level hardware of the predefined operations on
// symbolic operands (eval.Symbolic). The value a cell computes is the
// one eval.Apply gives for the same operands.

var errOperands = errors.New("an operation on values that are no " +
	"hardware")

// Operation implements eval.Symbolic.
func (vs *values) Operation(_ *eval.Budget, o eval.Op, rt *eval.Type,
	args ...eval.Value,
) (eval.Value, error) {
	for _, a := range args {
		switch a.Kind() {
		case eval.KindArray:
			if a.F != 0 {
				return a, errWholeMem(a)
			}
		case eval.KindFloating:
			return eval.Value{}, errReal
		case eval.KindPhysical:
			return eval.Value{}, errTime
		}
	}
	if len(args) == 1 {
		return vs.unary(o, rt, args[0])
	}
	x, y := args[0], args[1]
	switch o {
	case eval.OpAnd, eval.OpOr, eval.OpNand, eval.OpNor, eval.OpXor,
		eval.OpXnor:
		return vs.logic(o, rt, x, y)
	case eval.OpEq, eval.OpNe:
		b, err := vs.eq(x, y)
		if o == eval.OpNe {
			b = vs.g.not(b)
		}
		return vs.boolean(rt, b), err
	case eval.OpLt, eval.OpLe, eval.OpGt, eval.OpGe:
		b, err := vs.order(o, x, y)
		return vs.boolean(rt, b), err
	case eval.OpMatchEq, eval.OpMatchNe:
		b, err := vs.match(x, y, true)
		if o == eval.OpMatchNe {
			b = vs.g.not(b)
		}
		return vs.boolean(rt, b), err
	case eval.OpMatchLt, eval.OpMatchLe, eval.OpMatchGt,
		eval.OpMatchGe:
		b, err := vs.order(o-eval.OpMatchLt+eval.OpLt, x, y)
		return vs.boolean(rt, b), err
	case eval.OpSll, eval.OpSrl, eval.OpSla, eval.OpSra, eval.OpRol,
		eval.OpRor:
		bs, ok := vs.vecBits(x)
		if !ok {
			return eval.Value{}, errOperands
		}
		r, err := vs.shiftOp(o, bs, y)
		if err != nil || len(bs) == 0 {
			return x, err
		}
		return vs.vector(rt, x.E[0].T, x.B[0], r), nil
	case eval.OpMinimum, eval.OpMaximum:
		b, err := vs.order(eval.OpLt, x, y)
		if err != nil {
			return eval.Value{}, err
		}
		if o == eval.OpMaximum {
			b = vs.g.not(b)
		}
		return vs.choose(b, x, y)
	}
	a, err := vs.asWord(x)
	if err != nil {
		return eval.Value{}, err
	}
	b, err := vs.asWord(y)
	if err != nil {
		return eval.Value{}, err
	}
	w, err := vs.arith(o, a, b)
	if err != nil {
		return eval.Value{}, err
	}
	return vs.word(rt, vs.within(w, rt)), nil
}

func (vs *values) unary(o eval.Op, rt *eval.Type, x eval.Value,
) (eval.Value, error) {
	g := vs.g
	switch o {
	case eval.OpPlus:
		return x, nil
	case eval.OpNot:
		if b, ok := vs.oneBit(x); ok {
			return vs.boolean(rt, g.not(b)), nil
		}
		if bs, ok := vs.vecBits(x); ok && len(bs) > 0 {
			return vs.vector(rt, x.E[0].T, x.B[0], g.notv(bs)), nil
		}
	case eval.OpCondition:
		if b, ok := vs.oneBit(x); ok {
			return vs.boolean(rt, norm(b)), nil
		}
	case eval.OpAnd, eval.OpOr, eval.OpNand, eval.OpNor, eval.OpXor,
		eval.OpXnor:
		if bs, ok := vs.vecBits(x); ok {
			return vs.boolean(rt, vs.reduceOp(o, bs)), nil
		}
	case eval.OpNeg, eval.OpAbs:
		w, err := vs.asWord(x)
		if err != nil {
			return eval.Value{}, err
		}
		if o == eval.OpAbs && !w.signed() {
			return x, nil
		}
		n, err := vs.arith(eval.OpSub, number(0), w)
		if err != nil {
			return eval.Value{}, err
		}
		if o == eval.OpAbs {
			hi := max(w.hi, n.hi)
			k := rtl.IntWidth(0, hi)
			neg := w.bits[len(w.bits)-1]
			n = word{lo: 0, hi: hi, bits: g.muxv(neg,
				extend(n.bits, k, n.signed()), extend(w.bits, k, true))}
		}
		return vs.word(rt, vs.within(n, rt)), nil
	case eval.OpMinimum, eval.OpMaximum:
		if x.Kind() != eval.KindArray || x.F != 0 || len(x.E) == 0 {
			break
		}
		best := x.E[0]
		for _, e := range x.E[1:] {
			var err error
			if best, err = vs.Operation(nil, o, rt, best, e); err != nil {
				return best, err
			}
		}
		return best, nil
	}
	return eval.Value{}, errOperands
}

// number is the constant v as a word.
func number(v int64) word {
	return word{bits: constBits(uint64(v), rtl.IntWidth(v, v)), lo: v,
		hi: v, base: -1, off: v}
}

// boolean is a one-bit result of type rt.
func (vs *values) boolean(rt *eval.Type, b bit) eval.Value {
	return vs.leaf(rt, []bit{b})
}

func (vs *values) reduceOp(o eval.Op, bs []bit) bit {
	switch o {
	case eval.OpAnd:
		return vs.g.reduce(rtl.ReduceAnd, bs)
	case eval.OpNand:
		return vs.g.not(vs.g.reduce(rtl.ReduceAnd, bs))
	case eval.OpOr:
		return vs.g.reduce(rtl.ReduceOr, bs)
	case eval.OpNor:
		return vs.g.not(vs.g.reduce(rtl.ReduceOr, bs))
	case eval.OpXor:
		return vs.g.reduce(rtl.ReduceXor, bs)
	}
	return vs.g.not(vs.g.reduce(rtl.ReduceXor, bs))
}

// logicOp is a bitwise operator on two vectors.
func (vs *values) logicOp(o eval.Op, x, y []bit) []bit {
	switch o {
	case eval.OpAnd:
		return vs.g.bitwise(rtl.And, x, y)
	case eval.OpNand:
		return vs.g.notv(vs.g.bitwise(rtl.And, x, y))
	case eval.OpOr:
		return vs.g.bitwise(rtl.Or, x, y)
	case eval.OpNor:
		return vs.g.notv(vs.g.bitwise(rtl.Or, x, y))
	case eval.OpXor:
		return vs.g.bitwise(rtl.Xor, x, y)
	}
	return vs.g.notv(vs.g.bitwise(rtl.Xor, x, y))
}

func (vs *values) logic(o eval.Op, rt *eval.Type, x, y eval.Value,
) (eval.Value, error) {
	a, aok := vs.oneBit(x)
	b, bok := vs.oneBit(y)
	if aok && bok {
		return vs.boolean(rt, vs.logicOp(o, []bit{a}, []bit{b})[0]), nil
	}
	av, avok := vs.vecBits(x)
	bv, bvok := vs.vecBits(y)
	switch {
	case aok && bvok: // an array and a scalar (VHDL-2008)
		av, x = fill(a, len(bv)), y
	case avok && bok:
		bv = fill(b, len(av))
	case !avok || !bvok:
		return eval.Value{}, errOperands
	}
	if len(av) != len(bv) {
		return eval.Value{}, eval.LengthError(int64(len(av)),
			int64(len(bv)))
	}
	if len(av) == 0 {
		return x, nil
	}
	return vs.vector(rt, x.E[0].T, x.B[0], vs.logicOp(o, av, bv)), nil
}

// sameWidth returns the bits of two words in a common width and whether
// they are signed there.
func sameWidth(a, b word) ([]bit, []bit, bool) {
	w := rtl.IntWidth(min(a.lo, b.lo), max(a.hi, b.hi))
	return extend(a.bits, w, a.signed()), extend(b.bits, w, b.signed()),
		a.signed() || b.signed()
}

// eq is the predefined "=".
func (vs *values) eq(x, y eval.Value) (bit, error) {
	c := comparison{vs: vs}
	if err := c.add(x, y); err != nil {
		return bX, err
	}
	if c.differ {
		return b0, nil
	}
	return vs.g.eq(c.a, c.b), nil
}

// A comparison collects the bits that two equal values have in common.
type comparison struct {
	vs     *values
	a, b   []bit
	differ bool
}

func (c *comparison) add(x, y eval.Value) error {
	for _, v := range [2]eval.Value{x, y} {
		if v.Kind() == eval.KindArray && v.F != 0 {
			return errWholeMem(v)
		}
	}
	if composite(x) {
		if len(x.E) != len(y.E) {
			c.differ = true
			return nil
		}
		for i := range x.E {
			if err := c.add(x.E[i], y.E[i]); err != nil {
				return err
			}
		}
		return nil
	}
	xk, _ := x.Symbolic()
	yk, _ := y.Symbolic()
	if xk == 0 && yk == 0 {
		c.differ = c.differ || !x.Equal(y)
		return nil
	}
	p, pok := c.vs.oneBit(x)
	q, qok := c.vs.oneBit(y)
	if pok && qok {
		// A signal is never equal to a metavalue in hardware.
		if xk == 0 && !p.known() || yk == 0 && !q.known() {
			c.differ, c.vs.meta = true, true
		}
		c.a, c.b = append(c.a, p), append(c.b, q)
		return nil
	}
	v, err := c.vs.asWord(x)
	if err != nil {
		return err
	}
	w, err := c.vs.asWord(y)
	if err != nil {
		return err
	}
	if v.hi < w.lo || w.hi < v.lo {
		c.differ = true
		return nil
	}
	vb, wb, _ := sameWidth(v, w)
	c.a, c.b = append(c.a, vb...), append(c.b, wb...)
	return nil
}

// order is one of the predefined ordering operators: numbers by value,
// arrays lexicographically.
func (vs *values) order(o eval.Op, x, y eval.Value) (bit, error) {
	g := vs.g
	if o == eval.OpGt || o == eval.OpGe {
		x, y = y, x
		o = eval.OpLt + (o - eval.OpGt)
	}
	orEq := o == eval.OpLe
	if x.Kind() == eval.KindArray {
		a, aok := vs.vecBits(x)
		b, bok := vs.vecBits(y)
		if !aok || !bok {
			return bX, errOperands
		}
		// The arrays' common part, then the shorter one is less.
		n := min(len(a), len(b))
		tie := len(a) < len(b) || orEq && len(a) == len(b)
		if n == 0 {
			return boolBit(tie), nil
		}
		return g.less(a[len(a)-n:], b[len(b)-n:], false, tie), nil
	}
	a, err := vs.asWord(x)
	if err != nil {
		return bX, err
	}
	b, err := vs.asWord(y)
	if err != nil {
		return bX, err
	}
	return vs.lessWord(a, b, orEq), nil
}

func boolBit(v bool) bit {
	if v {
		return b1
	}
	return b0
}

func (vs *values) lessWord(a, b word, orEq bool) bit {
	switch {
	case a.hi < b.lo || orEq && a.hi == b.lo:
		return b1
	case a.lo > b.hi || !orEq && a.lo == b.hi:
		return b0
	}
	x, y, signed := sameWidth(a, b)
	return vs.g.less(x, y, signed, orEq)
}

// match is "?=" if both, where a '-' on either side matches, and else
// the choice match of case?, where only one in the choice y does.
func (vs *values) match(x, y eval.Value, both bool) (bit, error) {
	if !composite(x) {
		x = eval.Value{T: eval.BitVector, E: []eval.Value{x}}
		y = eval.Value{T: eval.BitVector, E: []eval.Value{y}}
	}
	if len(x.E) != len(y.E) {
		return b0, nil
	}
	dash := func(v eval.Value) bool {
		b, ok := vs.oneBit(v)
		return ok && b == bDash
	}
	c := comparison{vs: vs}
	for i := range x.E {
		if dash(y.E[i]) || both && dash(x.E[i]) {
			continue
		}
		if err := c.add(x.E[i], y.E[i]); err != nil {
			return bX, err
		}
	}
	if c.differ {
		return b0, nil
	}
	return vs.g.eq(c.a, c.b), nil
}

// The arithmetic of integers: intervals first, then the bits the
// result's interval needs.

func satAdd(a, b int64) int64 {
	s := a + b
	if a > 0 && b > 0 && s < 0 {
		return math.MaxInt64
	}
	if a < 0 && b < 0 && s >= 0 {
		return math.MinInt64
	}
	return s
}

func satNeg(a int64) int64 {
	if a == math.MinInt64 {
		return math.MaxInt64
	}
	return -a
}

func satMul(a, b int64) int64 {
	neg := (a < 0) != (b < 0)
	hi, lo := bits.Mul64(absU(a), absU(b))
	switch {
	case hi != 0 || lo > math.MaxInt64:
		if neg {
			return math.MinInt64
		}
		return math.MaxInt64
	case neg:
		return -int64(lo)
	}
	return int64(lo)
}

func absU(a int64) uint64 {
	if a < 0 {
		return uint64(-a)
	}
	return uint64(a)
}

// clip narrows w to the range of t: a value outside is an error of the
// simulation.
func clip(w word, t *eval.Type) word {
	if t == nil || t.Range == (eval.Range{}) || t.Range.Null() ||
		t.Range.Sym != 0 {
		return w
	}
	r := t.Range
	w.lo = min(max(w.lo, r.Low()), r.High())
	w.hi = max(min(w.hi, r.High()), w.lo)
	return w
}

// within is clip for a value that VHDL checks against the range of t.
func (vs *values) within(w word, t *eval.Type) word {
	c := clip(w, t)
	if c.lo != w.lo || c.hi != w.hi {
		vs.need(w, c.lo, c.hi, "a value", rangeName(t.Range))
	}
	return c
}

// need says that VHDL checks what, the value w, to be lo to hi, which
// the text calls in.
func (vs *values) need(w word, lo, hi int64, what, in string) {
	if vs.oblige == nil || lo <= w.lo && w.hi <= hi {
		return
	}
	ok := b1
	if w.lo < lo {
		ok = vs.g.not(vs.lessWord(w, number(lo), false))
	}
	if w.hi > hi {
		ok = vs.g.and(ok, vs.lessWord(w, number(hi), true))
	}
	vs.oblige(ok, what+" may be outside "+in)
}

func rangeName(r eval.Range) string {
	if r.Sym != 0 {
		return "a range that depends on a signal"
	}
	return r.String()
}

// Checking implements eval.Checked.
func (vs *values) Checking(v eval.Value, t *eval.Type) error {
	if vs.oblige == nil {
		return nil
	}
	if t.Kind == eval.KindEnum {
		vs.inEnum(v, t)
		return nil
	}
	w, err := vs.asWord(v)
	if err == nil {
		vs.within(w, t)
	}
	return err
}

// inEnum says that VHDL checks v to be in t, a part of an enumeration.
func (vs *values) inEnum(v eval.Value, t *eval.Type) {
	if vs.oblige == nil || t == nil || t.Kind != eval.KindEnum || isStd(t) ||
		v.Kind() != eval.KindEnum || t.Range == t.BaseType().Range {
		return
	}
	n, err := leafWidth(t)
	if err != nil {
		return
	}
	if bs, err := vs.leafBits(v, n); err == nil {
		most := int64(len(t.BaseType().Literals)) - 1
		vs.within(word{bits: bs, hi: most}, t)
	}
}

func (vs *values) arith(o eval.Op, a, b word) (word, error) {
	g := vs.g
	switch o {
	case eval.OpAdd, eval.OpSub:
		var r word
		if o == eval.OpAdd {
			r.lo, r.hi = satAdd(a.lo, b.lo), satAdd(a.hi, b.hi)
		} else {
			r.lo = satAdd(a.lo, satNeg(b.hi))
			r.hi = satAdd(a.hi, satNeg(b.lo))
		}
		w := rtl.IntWidth(r.lo, r.hi)
		r.bits = g.add(extend(a.bits, w, a.signed()),
			extend(b.bits, w, b.signed()), o == eval.OpSub)
		switch {
		case b.base == -1 && o == eval.OpAdd:
			r.base, r.mul, r.off = a.base, a.mul, satAdd(a.off, b.off)
		case b.base == -1:
			r.base, r.mul = a.base, a.mul
			r.off = satAdd(a.off, satNeg(b.off))
		case a.base == -1 && o == eval.OpAdd:
			r.base, r.mul, r.off = b.base, b.mul, satAdd(a.off, b.off)
		}
		return r, nil
	case eval.OpMul:
		r := word{lo: math.MaxInt64, hi: math.MinInt64}
		for _, x := range [2]int64{a.lo, a.hi} {
			for _, y := range [2]int64{b.lo, b.hi} {
				p := satMul(x, y)
				r.lo, r.hi = min(r.lo, p), max(r.hi, p)
			}
		}
		x, y := a.bits, b.bits
		signed := a.signed() || b.signed()
		if signed && !a.signed() {
			x = extend(x, len(x)+1, false)
		}
		if signed && !b.signed() {
			y = extend(y, len(y)+1, false)
		}
		r.bits = g.mul(rtl.IntWidth(r.lo, r.hi), x, y, signed)
		if a.base == -1 {
			a, b = b, a
		}
		if b.base == -1 && b.off != 0 {
			r.base, r.mul = a.base, satMul(a.mul, b.off)
			r.off = satMul(a.off, b.off)
		}
		return r, nil
	case eval.OpDiv, eval.OpMod, eval.OpRem:
		if vs.oblige != nil && b.lo <= 0 && b.hi >= 0 {
			vs.oblige(vs.g.reduce(rtl.ReduceOr, b.bits),
				"a divisor may be 0")
		}
		return vs.divide(o, a, b), nil
	case eval.OpPow:
		return vs.pow(a, b)
	}
	return word{}, errOperands
}

func (vs *values) divide(o eval.Op, a, b word) word {
	g := vs.g
	x, y, signed := sameWidth(a, b)
	if !signed {
		if o == eval.OpDiv {
			return word{hi: a.hi / max(b.lo, 1),
				bits: g.div(rtl.Div, x, y, false)}
		}
		return word{hi: min(a.hi, max(b.hi-1, 0)),
			bits: g.div(rtl.Mod, x, y, false)}
	}
	// One bit more, so that the quotient always fits.
	x, y = extend(x, len(x)+1, true), extend(y, len(y)+1, true)
	m := max(satNeg(a.lo), a.hi)        // the largest dividend
	n := max(satNeg(b.lo), b.hi, 1) - 1 // and remainder
	switch o {
	case eval.OpDiv:
		return word{lo: satNeg(m), hi: m, bits: g.div(rtl.Div, x, y, true)}
	case eval.OpRem:
		return word{lo: max(satNeg(n), min(a.lo, 0)),
			hi: min(n, max(a.hi, 0)), bits: g.div(rtl.Mod, x, y, true)}
	}
	r := word{lo: satNeg(n), hi: n, bits: g.div(rtl.ModFloor, x, y, true)}
	if b.lo >= 0 {
		r.lo = 0
	}
	if b.hi <= 0 {
		r.hi = 0
	}
	return r
}

func (vs *values) pow(a, b word) (word, error) {
	if a.base == -1 && a.off == 2 && b.lo >= 0 {
		// 2**n: a one at position n.
		n := int(min(b.hi, 61)) + 1
		bs := vs.g.shift(rtl.Shl, constBits(1, n), b.bits)
		return word{bits: bs, lo: 1, hi: 1 << (n - 1)}, nil
	}
	if b.base == -1 && b.off >= 0 && b.off <= 64 {
		r := number(1)
		for range b.off {
			var err error
			if r, err = vs.arith(eval.OpMul, r, a); err != nil {
				return r, err
			}
		}
		return r, nil
	}
	return word{}, errors.New("an exponentiation that is neither " +
		"2**x nor x**constant")
}

// reverseShift is the operator a negative amount stands for.
func reverseShift(o eval.Op) eval.Op {
	switch o {
	case eval.OpSll:
		return eval.OpSrl
	case eval.OpSrl:
		return eval.OpSll
	case eval.OpSla:
		return eval.OpSra
	case eval.OpSra:
		return eval.OpSla
	case eval.OpRol:
		return eval.OpRor
	}
	return eval.OpRol
}

// shiftOp is a shift or rotation of a vector by an integer.
func (vs *values) shiftOp(o eval.Op, x []bit, by eval.Value) ([]bit,
	error,
) {
	n, err := vs.asWord(by)
	if err != nil || len(x) == 0 {
		return x, err
	}
	return vs.shiftWord(o, reverseShift(o), x, n)
}

func (vs *values) shiftWord(o, rev eval.Op, x []bit, n word) ([]bit,
	error,
) {
	if !n.signed() {
		return vs.shiftBy(o, x, n.bits), nil
	}
	m, err := vs.arith(eval.OpSub, number(0), n)
	if err != nil {
		return nil, err
	}
	m = vs.fit(m, m.hi)
	r := vs.shiftBy(rev, x, m.bits)
	if n.hi < 0 {
		return r, nil
	}
	l := vs.shiftBy(o, x, extend(n.bits, rtl.IntWidth(0, n.hi), true))
	return vs.g.muxv(n.bits[len(n.bits)-1], r, l), nil
}

func reversed(a []bit) []bit {
	out := make([]bit, len(a))
	for i, b := range a {
		out[len(a)-1-i] = b
	}
	return out
}

func (vs *values) shiftBy(o eval.Op, x, by []bit) []bit {
	g := vs.g
	switch o {
	case eval.OpSll:
		return g.shift(rtl.Shl, x, by)
	case eval.OpSrl:
		return g.shift(rtl.Shr, x, by)
	case eval.OpSra:
		return g.shift(rtl.Sshr, x, by)
	case eval.OpSla: // fills with the rightmost element
		return reversed(g.shift(rtl.Sshr, reversed(x), by))
	}
	// Rotations by the powers of two in the amount add up.
	n := uint64(len(x))
	step := uint64(1) % n
	for _, s := range by {
		k := step
		if o == eval.OpRor {
			k = (n - step) % n
		}
		r := make([]bit, n)
		for i := range x {
			r[(uint64(i)+k)%n] = x[i]
		}
		x = g.muxv(s, r, x)
		step = step * 2 % n
	}
	return x
}

// choose is s ? x : y for values of one shape.
func (vs *values) choose(s bit, x, y eval.Value) (eval.Value, error) {
	if s = norm(s); s.isConst() {
		if s == b1 {
			return x, nil
		}
		return y, nil
	}
	if s.isEdge() {
		vs.g.bad = true
		return y, nil
	}
	return vs.merge([]bit{s}, []eval.Value{x}, y)
}

// Choose implements eval.Symbolic.
func (vs *values) Choose(_ *eval.Budget, cond, x, y eval.Value,
) (eval.Value, error) {
	b, ok := vs.oneBit(cond)
	if !ok {
		return eval.Value{}, errOperands
	}
	return vs.choose(b, x, y)
}

// Attr implements eval.Symbolic.
func (vs *values) Attr(_ *eval.Budget, k eval.AttrKind, t, rt *eval.Type,
	arg eval.Value,
) (eval.Value, error) {
	step := int64(0)
	switch k {
	case eval.AttrPos, eval.AttrVal:
	case eval.AttrSucc:
		step = 1
	case eval.AttrPred:
		step = -1
	case eval.AttrLeftof, eval.AttrRightof:
		step = 1
		if (k == eval.AttrLeftof) == (t.Range.Dir == eval.To) {
			step = -1
		}
	default:
		return eval.Value{}, errors.New("'" + k.String() +
			" of a value that is not a constant")
	}
	if arg.Kind() == eval.KindPhysical {
		return eval.Value{}, errTime
	}
	w, err := vs.asWord(arg)
	if err != nil {
		return eval.Value{}, err
	}
	if step != 0 {
		if w, err = vs.arith(eval.OpAdd, w, number(step)); err != nil {
			return eval.Value{}, err
		}
	}
	if rt.Kind == eval.KindEnum {
		return vs.enumOf(rt, w)
	}
	return vs.word(rt, vs.within(w, rt)), nil
}

// enumOf is the enumeration value at position w.
func (vs *values) enumOf(t *eval.Type, w word) (eval.Value, error) {
	if isStd(t) {
		if w.lo < 2 || w.hi > 3 {
			return eval.Value{}, errors.New("'val of std_ulogic")
		}
		return vs.leaf(t, w.bits[:1]), nil
	}
	n, err := leafWidth(t)
	if err != nil {
		return eval.Value{}, err
	}
	hi := int64(len(t.BaseType().Literals)) - 1
	vs.need(w, 0, hi, "a position", "the enumeration")
	w = vs.fit(w, hi)
	return vs.leaf(t, extend(w.bits, n, false)), nil
}

// romBits is the size from which a constant table is a memory.
const romBits = 256

// index is a(idx...) of an array that is no memory.
func (vs *values) index(a eval.Value, idx []eval.Value) (eval.Value,
	error,
) {
	n := len(a.E)
	if n == 0 {
		return eval.Value{}, errors.New("an index of a null array")
	}
	if len(a.B) == 1 && len(idx) == 1 {
		// A table over std_ulogic, as in the ieee packages: the signal
		// is '0' or '1'.
		if b, ok := vs.oneBit(idx[0]); ok && isStd(idx[0].T) &&
			a.B[0] == (eval.Range{Left: 0, Right: 8, Dir: eval.To}) {
			return vs.choose(b, a.E[3], a.E[2])
		}
	}
	off, err := vs.offset(a.B, idx)
	if err != nil {
		return eval.Value{}, err
	}
	if allKnown(off.bits) {
		if i := toUint(off.bits); i < uint64(n) {
			return a.E[i], nil
		}
		return eval.Value{}, errors.New("an index out of range")
	}
	shape := a.E[0]
	w, err := widthOf(shape)
	if err != nil {
		return eval.Value{}, err
	}
	if w == 0 {
		return shape, nil
	}
	if w*n > maxBits*8 {
		return eval.Value{}, errWide
	}
	flat := make([]bit, 0, n*w)
	for i := range a.E {
		bs, err := vs.flat(a.E[i], shape)
		if err != nil {
			return eval.Value{}, err
		}
		flat = append(flat, bs...)
	}
	if n*w >= romBits && n >= 8 && allConst(flat) {
		return vs.build(shape, vs.g.rom(w, flat, off.bits))
	}
	return vs.build(shape, vs.g.bmux(w, flat, off.bits))
}

// offset is the position from the left of an indexed element.
func (vs *values) offset(b []eval.Range, idx []eval.Value) (word, error) {
	off := number(0)
	total := int64(1)
	for d, v := range idx {
		if d >= len(b) {
			return off, errOperands
		}
		r := b[d]
		w, err := vs.asWord(v)
		if err != nil {
			return off, err
		}
		x := w
		y, err := vs.boundOf(r, r.Left)
		if err != nil {
			return off, err
		}
		if r.Dir == eval.Downto {
			x, y = y, x
		}
		if w, err = vs.minus(x, y); err != nil {
			return off, err
		}
		n := r.Len()
		vs.need(w, 0, n-1, "an index", rangeName(r))
		w = vs.fit(w, n-1)
		total = satMul(total, n)
		if d == 0 {
			off = w
			continue
		}
		if off, err = vs.arith(eval.OpMul, off, number(n)); err != nil {
			return off, err
		}
		if off, err = vs.arith(eval.OpAdd, off, w); err != nil {
			return off, err
		}
		off = vs.fit(off, total-1)
	}
	return off, nil
}

// fit narrows w to 0 to hi; other values are errors of the simulation.
func (vs *values) fit(w word, hi int64) word {
	signed := w.signed()
	w.lo = min(max(w.lo, 0), max(hi, 0))
	w.hi = max(min(w.hi, hi), w.lo)
	w.bits = extend(w.bits, rtl.IntWidth(w.lo, w.hi), signed)
	return w
}

// sliceAt returns the position from the right end of the array a of
// a(l dir r), and its length.
func (vs *values) sliceAt(a, l, r eval.Value, dir eval.Dir) (word, int,
	error,
) {
	if len(a.B) != 1 {
		return word{}, 0, errOperands
	}
	x, err := vs.asWord(l)
	if err != nil {
		return word{}, 0, err
	}
	y, err := vs.asWord(r)
	if err != nil {
		return word{}, 0, err
	}
	if x.base != y.base || x.mul != y.mul {
		return word{}, 0, errors.New("a slice whose length depends on " +
			"a signal")
	}
	n := x.off - y.off
	if dir == eval.To {
		n = -n
	}
	n++
	if n <= 0 {
		return word{}, 0, nil
	}
	ar := a.B[0]
	if dir != ar.Dir {
		return word{}, 0, errors.New("a slice of the wrong direction")
	}
	if n > ar.Len() {
		return word{}, 0, eval.LengthError(ar.Len(), n)
	}
	k, err := vs.boundOf(ar, ar.Right)
	if err != nil {
		return word{}, 0, err
	}
	if dir == eval.To {
		y, k = k, y
	}
	if y, err = vs.minus(y, k); err != nil {
		return word{}, 0, err
	}
	vs.need(y, 0, ar.Len()-n, "a slice", rangeName(ar))
	return vs.fit(y, ar.Len()-n), int(n), nil
}

// Slice implements eval.Symbolic.
func (vs *values) Slice(_ *eval.Budget, a eval.Value, l, r eval.Value,
	dir eval.Dir,
) (eval.Value, error) {
	if a.F != 0 {
		return eval.Value{}, errWholeMem(a)
	}
	pos, n, err := vs.sliceAt(a, l, r, dir)
	if err != nil {
		return eval.Value{}, err
	}
	out := a
	if out.T != nil && out.T.Bounds != nil {
		out.T = out.T.BaseType()
	}
	if out.B, err = vs.sliceBounds(l, r, dir, n); err != nil {
		return eval.Value{}, err
	}
	if n == 0 {
		out.E = nil
		return out, nil
	}
	if allKnown(pos.bits) {
		i := len(a.E) - n - int(toUint(pos.bits))
		out.E = a.E[i : i+n]
		return out, nil
	}
	bs, err := vs.flat(a, a)
	if err != nil {
		return eval.Value{}, err
	}
	w := len(bs) / len(a.E)
	if w == 0 {
		return out, nil
	}
	by, err := vs.arith(eval.OpMul, pos, number(int64(w)))
	if err != nil {
		return eval.Value{}, err
	}
	z := 0
	for z < len(by.bits) && by.bits[z] == b0 {
		z++
	}
	var y []bit
	if n*w == 1<<z {
		y = vs.g.bmux(n*w, bs, by.bits[z:])
	} else {
		y = vs.g.shiftx(n*w, bs, by.bits)
	}
	shape := a
	shape.E = a.E[:n]
	v, err := vs.build(shape, y)
	out.E = v.E
	return out, err
}
