package techmap

// A form builds a function of up to four variables from and nodes. The
// literals count 0 as the constant 0, 1 to 4 as the variables and from
// 5 on the steps.
type form struct {
	step [][2]lit
	out  lit
}

// A library finds forms of functions and remembers them.
type library struct {
	forms [1 << 16][]form
	cost  [1 << 16]uint8 // plus one
}

const (
	fAnd  = iota // v & x, with the signs of the operands
	fUp          // x | v & y, for x that implies y
	fMux         // v ? y : x
	fXor         // v ^ x
	fTwo         // x & y of two variables each
	fTwoX        // x ^ y of two variables each
)

// A plan is one way to take a function apart.
type plan struct {
	op   uint8
	v    uint8 // the variable
	inv  bool  // of the result
	neg  bool  // of the variable
	x, y table
}

// pairs lists the ways to split four variables in two pairs.
var pairs = [3][4]int{{0, 1, 2, 3}, {0, 2, 1, 3}, {0, 3, 1, 2}}

func plans(t table) []plan {
	var out []plan
	for v := range 4 {
		f0, f1 := t.cofactor(v, false), t.cofactor(v, true)
		if f0 == f1 {
			continue
		}
		p := plan{v: uint8(v)}
		add := func(op uint8, inv, neg bool, x, y table) {
			p.op, p.inv, p.neg, p.x, p.y = op, inv, neg, x, y
			out = append(out, p)
		}
		switch {
		case f0 == 0:
			add(fAnd, false, false, f1, 0)
		case f1 == 0:
			add(fAnd, false, true, f0, 0)
		case f0 == 0xffff:
			add(fAnd, true, false, ^f1, 0)
		case f1 == 0xffff:
			add(fAnd, true, true, ^f0, 0)
		case f0 == ^f1:
			add(fXor, false, false, f0, 0)
		default:
			if f0&^f1 == 0 {
				add(fUp, false, false, f0, f1)
				add(fUp, true, true, ^f1, ^f0)
			} else if f1&^f0 == 0 {
				add(fUp, false, true, f1, f0)
				add(fUp, true, false, ^f0, ^f1)
			}
			add(fMux, false, false, f0, f1)
		}
	}
	any2 := func(t table, a, b int) table {
		t = t.cofactor(a, false) | t.cofactor(a, true)
		return t.cofactor(b, false) | t.cofactor(b, true)
	}
	for _, p := range pairs {
		a, b, c, d := p[0], p[1], p[2], p[3]
		if !t.needs(a) || !t.needs(b) || !t.needs(c) || !t.needs(d) {
			break
		}
		for _, inv := range []bool{false, true} {
			f := t.notIf(inv)
			if x, y := any2(f, c, d), any2(f, a, b); x&y == f {
				out = append(out, plan{op: fTwo, inv: inv, x: x, y: y})
			}
		}
		x := t.cofactor(c, false).cofactor(d, false)
		y := t.cofactor(a, false).cofactor(b, false)
		y = y.notIf(x&1 != 0)
		if x^y == t {
			out = append(out, plan{op: fTwoX, x: x, y: y})
		}
	}
	return out
}

func (l *library) planCost(p plan) int {
	c := l.costOf(p.x)
	switch p.op {
	case fAnd:
		return c + 1
	case fXor:
		return c + 3
	case fUp, fTwo:
		c += l.costOf(p.y)
		if p.op == fUp {
			c++
		}
		return c + 1
	}
	return c + l.costOf(p.y) + 3
}

// costOf returns the and nodes that a form of t takes without sharing.
func (l *library) costOf(t table) int {
	if l.cost[t] != 0 {
		return int(l.cost[t]) - 1
	}
	best := 0
	if !isLiteral(t) {
		best = 200
		for _, p := range plans(t) {
			best = min(best, l.planCost(p))
		}
	}
	l.cost[t], l.cost[^t] = uint8(best+1), uint8(best+1)
	return best
}

func isLiteral(t table) bool {
	if t == 0 || ^t == 0 {
		return true
	}
	for _, v := range varTable {
		if t == v || t == ^v {
			return true
		}
	}
	return false
}

// of returns forms of t, the smallest first.
func (l *library) of(t table) []form {
	if l.forms[t] != nil {
		return l.forms[t]
	}
	var out []form
	if isLiteral(t) {
		b := builder{l: l}
		out = []form{{out: b.build(t)}}
	} else {
		best := l.costOf(t)
		for more := 0; more < 2 && len(out) < 5; more++ {
			for _, p := range plans(t) {
				if l.planCost(p) != best+more || len(out) == 5 {
					continue
				}
				b := builder{l: l}
				r := b.plan(p)
				out = append(out, form{b.step, r})
			}
		}
	}
	l.forms[t] = out
	return out
}

type builder struct {
	l    *library
	step [][2]lit
}

func (b *builder) and(x, y lit) lit {
	if x > y {
		x, y = y, x
	}
	switch {
	case x == lit0 || x == y.not():
		return lit0
	case x == lit1 || x == y:
		return y
	}
	for i, s := range b.step {
		if s == [2]lit{x, y} {
			return mk(uint32(i + 5))
		}
	}
	b.step = append(b.step, [2]lit{x, y})
	return mk(uint32(len(b.step) + 4))
}

func (b *builder) xor(x, y lit) lit {
	return b.and(b.and(x, y).not(), b.and(x.not(), y.not()).not())
}

// build adds the cheapest form of t.
func (b *builder) build(t table) lit {
	switch t {
	case 0:
		return lit0
	case 0xffff:
		return lit1
	}
	for i, v := range varTable {
		if t == v || t == ^v {
			return mk(uint32(i + 1)).notIf(t == ^v)
		}
	}
	best, cost := plan{}, 1<<30
	for _, p := range plans(t) {
		if c := b.l.planCost(p); c < cost {
			best, cost = p, c
		}
	}
	return b.plan(best)
}

func (b *builder) plan(p plan) lit {
	v := mk(uint32(p.v + 1)).notIf(p.neg)
	x := b.build(p.x)
	var r lit
	switch p.op {
	case fAnd:
		r = b.and(v, x)
	case fXor:
		r = b.xor(v, x)
	case fTwo:
		r = b.and(x, b.build(p.y))
	case fTwoX:
		r = b.xor(x, b.build(p.y))
	case fUp:
		r = b.and(x.not(), b.and(v, b.build(p.y)).not()).not()
	case fMux:
		y := b.build(p.y)
		r = b.and(b.and(v, y).not(), b.and(v.not(), x).not()).not()
	}
	return r.notIf(p.inv)
}
