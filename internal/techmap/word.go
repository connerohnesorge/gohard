package techmap

import (
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// A word is a vector of literals, least significant first. Its bits may
// be litX: the operators below then take the value that costs least,
// which the agreement law allows (docs/semantics.md, Q6).
type word []lit

// ops builds word operators in a graph.
type ops struct {
	g *graph
	// chain is the length from which an adder uses the carry chain.
	chain int
}

func isX(l lit) bool { return l&^1 == litX }

// known replaces an unknown bit by 0.
func known(l lit) lit {
	if isX(l) {
		return lit0
	}
	return l
}

func (o ops) not(a lit) lit {
	if isX(a) {
		return litX
	}
	return a.not()
}

func (o ops) and(a, b lit) lit {
	if isX(a) || isX(b) {
		if isX(a) && isX(b) {
			return litX
		}
		return lit0
	}
	return o.g.and(a, b)
}

func (o ops) or(a, b lit) lit { return o.not(o.and(o.not(a), o.not(b))) }

func (o ops) xor(a, b lit) lit {
	if isX(a) || isX(b) {
		return litX
	}
	return o.g.xor(a, b)
}

// mux is b if s is 1 and a if it is 0.
func (o ops) mux(s, a, b lit) lit {
	switch {
	case isX(a) || s == lit1:
		return b
	case isX(b) || isX(s):
		return a
	}
	return o.g.mux(s, a, b)
}

func (o ops) muxes(s lit, a, b word) word {
	out := make(word, len(a))
	for i := range a {
		out[i] = o.mux(s, a[i], b[i])
	}
	return out
}

func (o ops) nots(a word) word {
	out := make(word, len(a))
	for i := range a {
		out[i] = o.not(a[i])
	}
	return out
}

func fill(n int, l lit) word { return slices.Repeat(word{l}, n) }

// tree joins the bits with f in a balanced tree.
func tree(a word, f func(a, b lit) lit, empty lit) lit {
	if len(a) == 0 {
		return empty
	}
	a = slices.Clone(a)
	for len(a) > 1 {
		n := 0
		for i := 0; i < len(a); i += 2 {
			if a[n] = a[i]; i+1 < len(a) {
				a[n] = f(a[i], a[i+1])
			}
			n++
		}
		a = a[:n]
	}
	return a[0]
}

func (o ops) all(a word) lit { return tree(a, o.and, lit1) }
func (o ops) any(a word) lit { return tree(a, o.or, lit0) }

// carries returns the carry into every bit of a + b + c, and the one
// out of the last.
func (o ops) carries(a, b word, c lit) (into word, out lit) {
	// The chain pays off for the bits after those where an operand and
	// the carry are constant.
	first := 0
	for first < len(a) && c.constant() &&
		(a[first] == c || b[first] == c) {
		first++
	}
	hard := len(a)-first >= o.chain
	into = make(word, len(a))
	for i := range a {
		into[i] = c
		// The last carry ends in ordinary logic, which can do it.
		if hard && i < len(a)-1 {
			c = o.g.carry(a[i], b[i], c)
		} else {
			c = o.g.maj(a[i], b[i], c)
		}
	}
	return into, c
}

func (o ops) known(a word) word {
	out := make(word, len(a))
	for i := range a {
		out[i] = known(a[i])
	}
	return out
}

// add returns a + b + c.
func (o ops) add(a, b word, c lit) word {
	a, b = o.known(a), o.known(b)
	into, _ := o.carries(a, b, known(c))
	out := make(word, len(a))
	for i := range a {
		out[i] = o.g.xor(o.g.xor(a[i], b[i]), into[i])
	}
	return out
}

func (o ops) sub(a, b word) word { return o.add(a, o.nots(o.known(b)), lit1) }

// less is a < b.
func (o ops) less(a, b word, signed bool) lit {
	a, b = o.known(a), o.nots(o.known(b))
	if n := len(a) - 1; signed && n >= 0 {
		a[n], b[n] = b[n].not(), a[n].not()
	}
	_, c := o.carries(a, b, lit1)
	return c.not()
}

func (o ops) negIf(s lit, a word) word {
	x := make(word, len(a))
	for i := range a {
		x[i] = o.xor(known(a[i]), s)
	}
	return o.add(x, fill(len(a), lit0), s)
}

// columns adds up bits by weight: carry-save adders first, a carry
// chain at the end.
func (o ops) columns(col []word, w int) word {
	for {
		most := 0
		for _, c := range col[:w] {
			most = max(most, len(c))
		}
		if most <= 2 {
			break
		}
		next := make([]word, w+1)
		for i, c := range col[:w] {
			for len(c) >= 3 {
				x, y, z := c[0], c[1], c[2]
				c = c[3:]
				next[i] = append(next[i], o.g.xor(o.g.xor(x, y), z))
				next[i+1] = append(next[i+1], o.g.maj(x, y, z))
			}
			next[i] = append(next[i], c...)
		}
		for i := range next {
			next[i] = slices.DeleteFunc(next[i],
				func(l lit) bool { return l == lit0 })
		}
		col = next
	}
	a, b := fill(w, lit0), fill(w, lit0)
	for i, c := range col[:w] {
		if len(c) > 0 {
			a[i] = c[0]
		}
		if len(c) > 1 {
			b[i] = c[1]
		}
	}
	return o.add(a, b, lit0)
}

// product returns a*b in w bits. It multiplies in no more bits than the
// operands need: sign bits above that only cost.
func (o ops) product(a, b word, w int, signed bool) word {
	n := min(w, len(a)+len(b))
	a, b = o.known(extend(a, n, signed)), o.known(extend(b, n, signed))
	col := make([]word, n+1)
	for i := range n {
		for j := 0; i+j < n; j++ {
			if p := o.g.and(a[j], b[i]); p != lit0 {
				col[i+j] = append(col[i+j], p)
			}
		}
	}
	return extend(o.columns(col, n), w, signed)
}

// divide returns quotient and remainder of unsigned numbers.
func (o ops) divide(a, b word) (q, r word) {
	w := len(a)
	a, b = o.known(a), append(o.known(b), lit0)
	q, r = make(word, w), fill(w, lit0)
	nb := o.nots(b)
	for i := w - 1; i >= 0; i-- {
		x := append(word{a[i]}, r...)
		into, c := o.carries(x, nb, lit1)
		diff := make(word, w)
		for k := range diff {
			diff[k] = o.g.xor(o.g.xor(x[k], nb[k]), into[k])
		}
		q[i] = c
		r = o.muxes(c, x[:w], diff)
	}
	return q, r
}

func (o ops) division(k rtl.Kind, a, b word, signed bool) word {
	w := len(a)
	if !signed {
		q, r := o.divide(a, b)
		if k == rtl.Div {
			return q
		}
		return r
	}
	a, b = o.known(a), o.known(b)
	sa, sb := a[w-1], b[w-1]
	q, r := o.divide(o.negIf(sa, a), o.negIf(sb, b))
	differ := o.xor(sa, sb)
	if k == rtl.Div {
		return o.negIf(differ, q)
	}
	r = o.negIf(sa, r)
	if k == rtl.Mod {
		return r
	}
	fix := o.add(r, b, lit0)
	return o.muxes(o.and(differ, o.any(r)), r, fix)
}

// shift moves a towards bit 0 by the number b and fills with f.
func (o ops) shift(a, b word, f lit) word {
	w := len(a)
	var far word
	for i, x := range b {
		if i >= 30 || 1<<i >= w {
			far = append(far, x)
			continue
		}
		moved := make(word, w)
		for k := range moved {
			if moved[k] = f; k+1<<i < w {
				moved[k] = a[k+1<<i]
			}
		}
		a = o.muxes(x, a, moved)
	}
	return o.muxes(o.any(far), a, fill(w, f))
}

func reversed(a word) word {
	out := slices.Clone(a)
	slices.Reverse(out)
	return out
}

func extend(a word, w int, signed bool) word {
	if len(a) >= w {
		return a[:w]
	}
	f := lit0
	if signed && len(a) > 0 {
		f = a[len(a)-1]
	}
	return append(slices.Clone(a), fill(w-len(a), f)...)
}

// pmux returns a if no select is 1 and the case of the only select that
// is 1. The cases with the same data share it.
func (o ops) pmux(a word, sel word, cases word) word {
	w := len(a)
	sel = o.known(sel) // the same choice wherever a select is read
	if len(sel) == 1 {
		return o.muxes(sel[0], a, cases)
	}
	out := make(word, w)
	for i := range out {
		var data word
		var by []word
		for k, s := range sel {
			d := cases[k*w+i]
			if isX(d) || s == lit0 {
				continue
			}
			if j := slices.Index(data, d); j >= 0 {
				by[j] = append(by[j], s)
				continue
			}
			data, by = append(data, d), append(by, word{s})
		}
		switch {
		case len(data) == 0:
			out[i] = a[i]
			continue
		case len(data) == 1 && isX(a[i]):
			out[i] = data[0]
			continue
		}
		var terms word
		for k, d := range data {
			terms = append(terms, o.and(o.any(by[k]), d))
		}
		if d := a[i]; !isX(d) && d != lit0 {
			terms = append(terms, o.and(o.not(o.any(sel)), d))
		}
		out[i] = o.any(terms)
	}
	return out
}

// apply computes the combinational cell c from its operands.
func (o ops) apply(c *rtl.Cell, a, b, z, sel word, w int) word {
	each := func(f func(a, b lit) lit) word {
		out := make(word, w)
		for i := range out {
			out[i] = f(a[i], b[i])
		}
		return out
	}
	sx := c.Signed
	switch c.Kind {
	case rtl.Not:
		return o.nots(a)
	case rtl.Neg:
		return o.sub(fill(w, lit0), a)
	case rtl.ReduceAnd:
		return word{o.all(a)}
	case rtl.ReduceOr:
		return word{o.any(a)}
	case rtl.ReduceXor:
		return word{tree(a, o.xor, lit0)}
	case rtl.And:
		return each(o.and)
	case rtl.Or:
		return each(o.or)
	case rtl.Xor:
		return each(o.xor)
	case rtl.Xnor:
		return o.nots(each(o.xor))
	case rtl.Add:
		return o.add(a, b, lit0)
	case rtl.Sub:
		return o.sub(a, b)
	case rtl.Mul:
		return o.product(a, b, w, sx)
	case rtl.Macc:
		// The addend gets an adder of its own: a row more in the product
		// costs more than a carry chain.
		p := o.product(a, b, w, sx)
		if z = extend(z, w, sx); c.Sub {
			return o.sub(z, p)
		}
		return o.add(z, p, lit0)
	case rtl.Div, rtl.Mod, rtl.ModFloor:
		return o.division(c.Kind, a, b, sx)
	case rtl.Shl:
		return reversed(o.shift(reversed(a), b, lit0))
	case rtl.Shr:
		return o.shift(a, b, lit0)
	case rtl.Sshr:
		return o.shift(a, b, a[w-1])
	case rtl.Shiftx:
		if len(a) < w {
			a = append(slices.Clone(a), fill(w-len(a), litX)...)
		}
		return o.shift(a, b, litX)[:w]
	case rtl.Eq, rtl.Ne:
		d := make(word, len(a))
		for i := range a {
			d[i] = o.not(o.xor(a[i], b[i]))
		}
		y := o.all(d)
		if c.Kind == rtl.Ne {
			y = o.not(y)
		}
		return word{y}
	case rtl.Lt:
		return word{o.less(a, b, sx)}
	case rtl.Ge:
		return word{o.less(a, b, sx).not()}
	case rtl.Gt:
		return word{o.less(b, a, sx)}
	case rtl.Le:
		return word{o.less(b, a, sx).not()}
	case rtl.Mux:
		return o.muxes(sel[0], a, b)
	case rtl.Pmux:
		return o.pmux(a, sel, b)
	case rtl.Bmux:
		for _, x := range sel {
			n := len(a) / 2 / w
			next := make(word, 0, n*w)
			for k := range n {
				next = append(next, o.muxes(x, a[2*k*w:(2*k+1)*w],
					a[(2*k+1)*w:(2*k+2)*w])...)
			}
			a = next
		}
		return a
	case rtl.Demux:
		n := len(a)
		out := make(word, 0, w)
		for k := range w / n {
			en := make(word, len(sel))
			for i, x := range sel {
				if en[i] = x; k>>i&1 == 0 {
					en[i] = o.not(x)
				}
			}
			on := o.all(en)
			for i := range a {
				out = append(out, o.and(on, a[i]))
			}
		}
		return out
	}
	return fill(w, litX)
}
