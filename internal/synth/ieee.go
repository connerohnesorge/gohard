package synth

import (
	"math"

	"github.com/connerohnesorge/gohard/v3/internal/eval"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
)

// This file recognises the functions of ieee.std_logic_1164,
// numeric_std and numeric_bit that have a word-level cell. The others,
// and those of every other package, are executed like the user's own
// functions; the packages built on these (numeric_std_unsigned) reach
// the cells that way.

// An ieeeCall is a call of a recognised package.
type ieeeCall struct {
	vs   *values
	name string // operator symbols without quotes
	args []eval.Value
	rt   *eval.Type
	// kinds are the arguments': 'u' and 's' numbers of numeric_std, 'v'
	// another vector, 'b' a scalar of one bit, 'i' an integer.
	kinds string
}

// ieeePackage returns the package of a function of ieee this file
// knows, or "".
func ieeePackage(x *sema.Decl) string {
	u := x.Unit
	if u == nil || u.File == nil || !u.File.Bundled || u.Library != "ieee" {
		return ""
	}
	switch u.Name {
	case "std_logic_1164", "numeric_std", "numeric_bit":
		return string(u.Name)
	}
	return ""
}

func numberKind(t *sema.Type) byte {
	if t == nil || t.Unknown() {
		return '?'
	}
	switch b := t.Base(); b.Class {
	case sema.TypeInteger:
		return 'i'
	case sema.TypeEnum:
		return 'b'
	case sema.TypeArray:
		if b.Decl == nil {
			return 'v'
		}
		switch b.Decl.Name {
		case "unsigned", "unresolved_unsigned":
			return 'u'
		case "signed", "unresolved_signed":
			return 's'
		}
		return 'v'
	}
	return '?'
}

// ieee returns the result of the call of x, or ok false for a function
// without a cell of its own.
func (vs *values) ieee(x *sema.Decl, args []eval.Value, rt *eval.Type,
) (v eval.Value, ok bool, err error) {
	pkg := ieeePackage(x)
	if pkg == "" || rt == nil || len(args) != len(x.Params) {
		return v, false, nil
	}
	c := &ieeeCall{vs: vs, name: string(x.Name), args: args, rt: rt}
	if n := len(c.name); n > 2 && c.name[0] == '"' {
		c.name = c.name[1 : n-1]
	}
	ks := make([]byte, len(args))
	for i, p := range x.Params {
		ks[i] = numberKind(p.Type)
		if args[i].Kind() == eval.KindArray && len(args[i].E) == 0 {
			return v, false, nil // null arguments have rules of their own
		}
		if args[i].Kind() == eval.KindArray && args[i].F != 0 {
			return v, false, errWholeMem(args[i])
		}
	}
	c.kinds = string(ks)
	if pkg == "std_logic_1164" {
		return c.logic1164()
	}
	return c.numeric()
}

func (c *ieeeCall) bits(i int) []bit {
	bs, _ := c.vs.vecBits(c.args[i])
	if bs == nil {
		b, _ := c.vs.oneBit(c.args[i])
		bs = []bit{b}
	}
	return bs
}

// vec is the result bs with the index range r.
func (c *ieeeCall) vec(bs []bit, r eval.Range) (eval.Value, bool, error) {
	return c.vs.vector(c.rt, c.rt.BaseType().Elem, r, bs), true, nil
}

func (c *ieeeCall) one(b bit) (eval.Value, bool, error) {
	return c.vs.boolean(c.rt, b), true, nil
}

// logicOps are the functions named like the logical operators.
func logicOp(name string) (eval.Op, bool) {
	switch name {
	case "and":
		return eval.OpAnd, true
	case "or":
		return eval.OpOr, true
	case "nand":
		return eval.OpNand, true
	case "nor":
		return eval.OpNor, true
	case "xor":
		return eval.OpXor, true
	case "xnor":
		return eval.OpXnor, true
	}
	return 0, false
}

// logic is a logical operator of either package; rng is the index
// range its results have for a length.
func (c *ieeeCall) logic(rng func(int) eval.Range) (eval.Value, bool,
	error,
) {
	vs := c.vs
	if c.name == "not" {
		x := c.bits(0)
		if c.kinds == "b" {
			return c.one(vs.g.not(x[0]))
		}
		return c.vec(vs.g.notv(x), rng(len(x)))
	}
	o, ok := logicOp(c.name)
	if !ok {
		return eval.Value{}, false, nil
	}
	x := c.bits(0)
	if len(c.args) == 1 {
		return c.one(vs.reduceOp(o, x))
	}
	y := c.bits(1)
	switch {
	case c.kinds == "bb":
		return c.one(vs.logicOp(o, x, y)[0])
	case c.kinds[0] == 'b':
		x = fill(x[0], len(y))
	case c.kinds[1] == 'b':
		y = fill(y[0], len(x))
	}
	if len(x) != len(y) {
		return eval.Value{}, false, nil
	}
	return c.vec(vs.logicOp(o, x, y), rng(len(x)))
}

// clean maps weak values to strong ones and reports whether a constant
// element of bs is a metavalue.
func clean(bs []bit) ([]bit, bool) {
	out := make([]bit, len(bs))
	meta := false
	for i, b := range bs {
		out[i] = norm(b)
		meta = meta || b.isConst() && !out[i].known()
	}
	return out, meta
}

func (c *ieeeCall) logic1164() (eval.Value, bool, error) {
	if v, ok, err := c.logic(oneTo); ok || err != nil {
		return v, ok, err
	}
	x := c.bits(0)
	n := len(x)
	switch c.name {
	case "sll", "srl", "rol", "ror":
		r, err := c.vs.shiftOp(shiftOps[c.name], x, c.args[1])
		if err != nil {
			return eval.Value{}, false, err
		}
		return c.vec(r, oneTo(n))
	case "to_bit", "to_bitvector", "to_01":
		if len(c.args) != 2 || c.args[1].HasSymbolic() {
			break
		}
		xmap := c.bits(1)[0]
		y, _ := clean(x)
		for i := range y {
			if y[i] == bX {
				if c.name == "to_01" && c.kinds[0] == 'v' {
					return eval.Value{}, false, nil
				}
				y[i] = xmap
			}
		}
		if c.kinds[0] == 'b' {
			return c.one(y[0])
		}
		return c.vec(y, downto(n))
	case "to_stdulogic":
		return c.one(x[0])
	case "to_stdlogicvector", "to_stdulogicvector":
		return c.vec(x, downto(n))
	case "to_x01", "to_x01z", "to_ux01":
		if c.kinds == "b" {
			return c.one(norm(x[0]))
		}
		y, meta := clean(x)
		if meta {
			break
		}
		return c.vec(y, oneTo(n))
	case "is_x":
		_, meta := clean(x)
		c.vs.meta = c.vs.meta || !meta
		return c.one(boolBit(meta))
	case "??":
		return c.one(norm(x[0]))
	}
	return eval.Value{}, false, nil
}

var shiftOps = map[string]eval.Op{
	"sll": eval.OpSll, "srl": eval.OpSrl, "sla": eval.OpSla,
	"sra": eval.OpSra, "rol": eval.OpRol, "ror": eval.OpRor,
	"shift_left": eval.OpSll, "shift_right": eval.OpSrl,
	"rotate_left": eval.OpRol, "rotate_right": eval.OpRor,
}

// vecWord is the number a vector stands for, as a word that may leave
// the integer type t.
func vecWord(bs []bit, signed bool, t *eval.Type) word {
	n := len(bs)
	w := word{bits: bs}
	switch {
	case signed && n < 64:
		w.lo, w.hi = -1<<(n-1), 1<<(n-1)-1
	case !signed && n < 63:
		w.hi = 1<<n - 1
	default:
		w.lo, w.hi = t.Range.Low(), t.Range.High()
	}
	return w
}

// wide says that the number of the vector bs is in the integer type t
// if vecWord cannot tell: a word has 64 bits.
func (vs *values) wide(bs []bit, signed bool, t *eval.Type) {
	n := rtl.IntWidth(t.Range.Low(), t.Range.High())
	if vs.oblige == nil || n > 32 || len(bs) < 63 {
		return
	}
	at := n // of the first bit that must be like the sign
	sign := b0
	if t.Range.Low() < 0 {
		at--
	}
	if signed {
		sign = bs[len(bs)-1]
	}
	vs.oblige(vs.g.eq(bs[at:], fill(sign, len(bs)-at)),
		"a value may be outside "+rangeName(t.Range))
}

// truncated tells of a conversion from x to fewer bits r that may
// change the number. from and to say which of them is signed.
func (vs *values) truncated(name string, x, r []bit, from, to bool) {
	n := max(len(x), len(r)) + 1
	ok := vs.g.eq(extend(x, n, from), extend(r, n, to))
	if len(r) < len(x) && ok != b1 {
		vs.lost(ok, name, len(x), len(r))
	}
}

func resizeBits(bs []bit, n int, signed bool) []bit {
	if signed && n < len(bs) && n > 0 {
		// numeric_std keeps the sign of a truncated number.
		return append(append([]bit(nil), bs[:n-1]...), bs[len(bs)-1])
	}
	return extend(bs, n, signed)
}

func (c *ieeeCall) numeric() (eval.Value, bool, error) {
	no := eval.Value{}
	if v, ok, err := c.logic(downto); ok || err != nil {
		return v, ok, err
	}
	vs, g := c.vs, c.vs.g
	signed := false
	n := 0 // the length of the vector operands
	xs := make([][]bit, len(c.args))
	for i, k := range []byte(c.kinds) {
		switch k {
		case 'u', 's', 'v':
			var meta bool
			raw := c.bits(i)
			xs[i], meta = clean(raw)
			if meta && c.name != "std_match" && c.name != "?=" &&
				c.name != "is_x" && c.name != "?/=" {
				return no, false, nil // the body decides
			}
			signed = signed || k == 's'
			n = max(n, len(raw))
		case '?':
			return no, false, nil
		}
	}
	count := func(i int) (int, bool) { // a size argument
		if k := c.kinds[i]; k == 'u' || k == 's' || k == 'v' {
			return len(xs[i]), true
		}
		v := c.args[i]
		return int(v.I), !v.HasSymbolic() && v.I > 0 && v.I <= maxBits
	}
	switch c.name {
	case "to_integer":
		vs.wide(xs[0], signed, c.rt)
		return vs.word(c.rt,
			vs.within(vecWord(xs[0], signed, c.rt), c.rt)), true, nil
	case "to_unsigned", "to_signed":
		size, ok := count(1)
		w, err := vs.asWord(c.args[0])
		if !ok || err != nil {
			return no, false, err
		}
		if r := extend(w.bits, size, w.signed()); vs.lost != nil {
			vs.truncated(c.name, w.bits, r, w.signed(), signed)
		}
		return c.vec(extend(w.bits, size, w.signed()), downto(size))
	case "resize":
		size, ok := count(1)
		if !ok {
			return no, false, nil
		}
		r := resizeBits(xs[0], size, signed)
		if vs.lost != nil {
			vs.truncated(c.name, xs[0], r, signed, signed)
		}
		return c.vec(r, downto(size))
	case "shift_left", "shift_right", "rotate_left", "rotate_right",
		"sll", "srl", "sla", "sra", "rol", "ror":
		o := shiftOps[c.name]
		rev := reverseShift(o)
		// A signed number shifts right with its sign, except by srl;
		// sla and sra of the packages fill like sll and srl.
		right := eval.OpSrl
		if signed && c.name != "srl" && c.name != "sll" {
			right = eval.OpSra
		}
		if c.name == "sll" && signed {
			right = eval.OpSrl
		}
		switch o {
		case eval.OpSla, eval.OpSll:
			o, rev = eval.OpSll, right
		case eval.OpSra, eval.OpSrl:
			o, rev = right, eval.OpSll
		}
		w, err := vs.asWord(c.args[1])
		if err != nil {
			return no, false, err
		}
		r, err := vs.shiftWord(o, rev, xs[0], w)
		if err != nil {
			return no, false, err
		}
		return c.vec(r, downto(len(r)))
	case "to_01", "to_x01", "to_x01z", "to_ux01":
		return no, false, nil // of the std_logic_1164 function
	case "is_x":
		_, meta := clean(c.bits(0))
		c.vs.meta = c.vs.meta || !meta
		return c.one(boolBit(meta))
	case "std_match", "?=", "?/=":
		if c.kinds != "uu" && c.kinds != "ss" && c.kinds != "vv" &&
			c.kinds != "bb" {
			break
		}
		x, y := c.bits(0), c.bits(1)
		if len(x) != len(y) {
			if c.name == "std_match" {
				return c.one(b0)
			}
			break
		}
		r, ok := matchBits(g, x, y)
		if !ok {
			return no, false, nil
		}
		if c.name == "?/=" {
			r = g.not(r)
		}
		return c.one(r)
	}
	if len(c.args) == 1 {
		x := xs[0]
		switch c.name {
		case "-":
			return c.vec(g.add(fill(b0, n), x, true), downto(n))
		case "abs":
			return c.vec(g.muxv(x[n-1], g.add(fill(b0, n), x, true), x),
				downto(n))
		}
		return no, false, nil
	}
	if len(c.args) != 2 {
		return no, false, nil
	}
	// A two-operand operator. An integer or a bit joins the vector.
	var ns [2]word
	for i := range ns {
		switch c.kinds[i] {
		case 'i':
			var err error
			if ns[i], err = vs.asWord(c.args[i]); err != nil {
				return no, false, err
			}
		case 'b':
			b := norm(c.bits(i)[0])
			if b == bX {
				return no, false, nil
			}
			ns[i] = word{bits: []bit{b}, hi: 1}
		default:
			ns[i].bits = xs[i]
			if signed {
				ns[i].lo = -1
			}
		}
	}
	at := func(i, w int) []bit {
		return extend(ns[i].bits, w, ns[i].signed())
	}
	// wide holds both operands exactly.
	wide := 0
	for _, x := range ns {
		w := len(x.bits)
		if signed && !x.signed() {
			w++
		}
		wide = max(wide, w)
	}
	switch c.name {
	case "+", "-":
		return c.vec(g.add(at(0, n), at(1, n), c.name == "-"), downto(n))
	case "*":
		w := len(xs[0]) + len(xs[1])
		x, y := ns[0].bits, ns[1].bits
		if xs[0] == nil {
			w, x = 2*n, at(0, n)
		}
		if xs[1] == nil {
			w, y = 2*n, at(1, n)
		}
		return c.vec(g.mul(w, x, y, signed), downto(w))
	case "/", "rem", "mod":
		if vs.oblige != nil {
			vs.oblige(g.reduce(rtl.ReduceOr, ns[1].bits),
				"a divisor may be 0")
		}
		k, w := rtl.Div, len(xs[0])
		switch c.name {
		case "rem":
			k, w = rtl.Mod, len(xs[1])
		case "mod":
			k, w = rtl.Mod, len(xs[1])
			if signed {
				k = rtl.ModFloor
			}
		}
		if w == 0 {
			w = n
		}
		r := g.div(k, at(0, wide), at(1, wide), signed)
		if k != rtl.Div || c.kinds[0] == 'i' {
			r = resizeBits(r, w, signed)
		}
		r = extend(r, w, signed)
		if k == rtl.Div && signed && len(c.kinds) == 2 {
			r = c.intQuotient(r, ns)
		}
		return c.vec(r, downto(w))
	case "=", "/=", "<", "<=", ">", ">=", "?<", "?<=", "?>", "?>=",
		"minimum", "maximum":
		if c.name[0] == '?' {
			wide = n // these cut the integer to the vector's length
		}
		x, y := at(0, wide), at(1, wide)
		var r bit
		switch c.name {
		case "=":
			r = g.eq(x, y)
		case "/=":
			r = g.not(g.eq(x, y))
		case "<", "?<":
			r = g.less(x, y, signed, false)
		case "<=", "?<=":
			r = g.less(x, y, signed, true)
		case ">", "?>":
			r = g.less(y, x, signed, false)
		case ">=", "?>=":
			r = g.less(y, x, signed, true)
		default:
			if c.kinds[0] != c.kinds[1] {
				return no, false, nil
			}
			r = g.less(x, y, signed, false)
			if c.name == "maximum" {
				x, y = y, x
			}
			return c.vec(g.muxv(r, x, y), downto(wide))
		}
		return c.one(r)
	}
	return no, false, nil
}

// intQuotient corrects r, the quotient of a signed vector and an
// integer, where numeric_std computes in fewer bits than the exact
// quotient takes: only the most negative number has such cases.
func (c *ieeeCall) intQuotient(r []bit, ns [2]word) []bit {
	vs, g, w := c.vs, c.vs.g, len(r)
	if w > 32 {
		return r // the vector holds every integer
	}
	least := int64(-1) << (w - 1)
	switch {
	case c.kinds[1] == 'i':
		// A divisor that takes more bits than the vector gives 0, also
		// for -8 / 8 in four bits.
		return g.muxv(vs.lessWord(ns[1], number(-least), false), r,
			fill(b0, w))
	case c.kinds[0] == 'i':
		// -2**k / -1 is -2**k in the bits of the dividend.
		wraps := b0
		for p := least; p >= ns[0].lo && p >= math.MinInt32; p *= 2 {
			x, y, _ := sameWidth(ns[0], number(p))
			wraps = g.or(wraps, g.eq(x, y))
		}
		wraps = g.and(wraps, g.reduce(rtl.ReduceAnd, ns[1].bits))
		return g.muxv(wraps, constBits(uint64(least), w), r)
	}
	return r
}

// matchBits is the equality of two vectors in which '-' matches
// everything; ok is false if another metavalue takes part.
func matchBits(g *gates, x, y []bit) (bit, bool) {
	var a, b []bit
	for i := range x {
		p, q := x[i], y[i]
		if p == bDash || q == bDash {
			continue
		}
		p, q = norm(p), norm(q)
		if p == bX || q == bX {
			return b0, false
		}
		a, b = append(a, p), append(b, q)
	}
	return g.eq(a, b), true
}
