package ts

import (
	"errors"
	"fmt"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// Node is an expression of a System. The zero Node is none.
type Node int32

// Op is the operator of a node.
type Op uint8

// The operators. Two operands of a bitwise or arithmetic operator have
// the width of the result; a shift amount too.
const (
	None Op = iota
	Const
	Input
	State
	Not
	RedXor
	And
	Or
	Xor
	Add
	Mul
	UDiv // the result of a division by zero must not matter
	URem
	Shl
	Lshr
	Ashr
	Eq
	Ult
	Slt
	Concat // A above B
	Slice  // bits Lo to Lo+width-1 of A
	Ite    // C ? A : B
)

// Expr is the definition of a node.
type Expr struct {
	Op      Op
	Width   int
	A, B, C Node
	Lo      int       // Slice; the index of an Input or State
	Val     rtl.Const // Const, of 0 and 1
}

// InputKind says where a free value comes from.
type InputKind uint8

const (
	// Port is a top-level input, or the outside driver of an inout.
	Port InputKind = iota
	// Unknown is an x of the design: a constant, an undriven net, an
	// operator without a result.
	Unknown
	// Box is an output of a unit without a body.
	Box
	// Pulse is the level of an asynchronous reset between two edges.
	Pulse
	// Power is the free first value of a state; see Determined.
	Power
	// Start is the value of a port at time 0, before that of step 0.
	Start
)

func (k InputKind) String() string {
	return [...]string{"port", "unknown", "box", "pulse", "power",
		"start"}[k]
}

// Var is an input or a state.
type Var struct {
	Name string
	Node Node
	Srcs []rtl.Span

	Kind InputKind // of an input

	// Init of a state has the digits 0, 1 and x, which is free. Next is
	// its next state.
	Init rtl.Const
	Next Node
}

// Prop is a property over one-bit nodes. An assertion fails, and a
// cover target is hit, where Bad is 1.
type Prop struct {
	Name  string
	Cover bool
	Bad   Node
	Srcs  []rtl.Span
}

// Named is a one-bit node with a name.
type Named struct {
	Name string
	Node Node
	Srcs []rtl.Span
}

// System is a transition system.
type System struct {
	Inputs      []Var
	States      []Var
	Props       []Prop
	Constraints []Named // 1 in every step
	Outputs     []Named // of any width; they take no part in checking
	// Justice are liveness properties: a counterexample is a run on
	// which the node, and every node of Fairness, is 1 again and again.
	Justice  []Named
	Fairness []Named

	exprs []Expr
	index map[Expr]Node
	limit int
	bits  map[Node][]Node // see Bits
}

// ErrLimit is the panic value of a constructor when the system grows
// past its limit; Guard turns it into an error.
var ErrLimit = errors.New("the model is too large")

// New returns an empty system of at most limit nodes.
func New(limit int) *System {
	return &System{
		exprs: make([]Expr, 1), index: map[Expr]Node{}, limit: limit,
		bits: map[Node][]Node{},
	}
}

// Guard runs f and returns ErrLimit if f made the system too large.
func Guard(f func() error) (err error) {
	defer func() {
		switch r := recover(); r {
		case nil:
		case ErrLimit:
			err = ErrLimit
		default:
			panic(r)
		}
	}()
	return f()
}

// Expr returns the definition of n.
func (s *System) Expr(n Node) Expr { return s.exprs[n] }

// Width returns the number of bits of n.
func (s *System) Width(n Node) int { return s.exprs[n].Width }

// NumNodes returns the number of nodes; the largest Node is one less.
func (s *System) NumNodes() int { return len(s.exprs) }

func (s *System) push(e Expr) Node {
	if len(s.exprs) >= s.limit {
		panic(ErrLimit)
	}
	s.exprs = append(s.exprs, e)
	return Node(len(s.exprs) - 1)
}

func (s *System) node(e Expr) Node {
	if n, ok := s.index[e]; ok {
		return n
	}
	n := s.push(e)
	s.index[e] = n
	return n
}

// AddInput adds a free value.
func (s *System) AddInput(name string, width int, k InputKind,
	srcs []rtl.Span,
) Node {
	n := s.push(Expr{Op: Input, Width: width, Lo: len(s.Inputs)})
	s.Inputs = append(s.Inputs,
		Var{Name: name, Node: n, Kind: k, Srcs: srcs})
	return n
}

// AddState adds a state that starts in init and keeps its value until
// SetNext.
func (s *System) AddState(name string, init rtl.Const,
	srcs []rtl.Span,
) Node {
	n := s.push(Expr{Op: State, Width: len(init), Lo: len(s.States)})
	s.States = append(s.States,
		Var{Name: name, Node: n, Init: init, Next: n, Srcs: srcs})
	return n
}

// SetInit sets the first value of a state.
func (s *System) SetInit(state Node, init rtl.Const) {
	e := s.exprs[state]
	if e.Op != State || e.Width != len(init) {
		panic("ts: SetInit does not fit")
	}
	s.States[e.Lo].Init = init
}

// SetNext sets the next state of a state.
func (s *System) SetNext(state, next Node) {
	e := s.exprs[state]
	if e.Op != State || e.Width != s.exprs[next].Width {
		panic("ts: SetNext does not fit")
	}
	s.States[e.Lo].Next = next
}

// Const returns the constant c, which must be of 0 and 1.
func (s *System) Const(c rtl.Const) Node {
	return s.node(Expr{Op: Const, Width: len(c), Val: c})
}

// Uint returns v as a constant of w bits.
func (s *System) Uint(w int, v uint64) Node {
	return s.Const(rtl.Uint(w, v))
}

// Bool returns a constant of one bit.
func (s *System) Bool(b bool) Node {
	if b {
		return s.Const("1")
	}
	return s.Const("0")
}

func (s *System) fill(w int, b rtl.Bit) Node {
	return s.Const(rtl.Fill(w, b))
}

// Value returns the value of a constant node.
func (s *System) Value(n Node) (rtl.Const, bool) {
	e := &s.exprs[n]
	return e.Val, e.Op == Const
}

// is reports whether n is a constant with all bits c.
func (s *System) is(n Node, c byte) bool {
	e := &s.exprs[n]
	return e.Op == Const && strings.IndexByte(string(e.Val), c^1) < 0
}

// True and False report whether the bit n is that constant.
func (s *System) True(n Node) bool { return s.is(n, '1') }

// False is the other half of True.
func (s *System) False(n Node) bool { return s.is(n, '0') }

func (s *System) same(op string, a, b Node) int {
	w := s.exprs[a].Width
	if w != s.exprs[b].Width {
		panic(fmt.Sprintf("ts: %s of %d and %d bits", op, w,
			s.exprs[b].Width))
	}
	return w
}

// Not returns the complement of a.
func (s *System) Not(a Node) Node {
	e := s.exprs[a]
	switch e.Op {
	case Not:
		return e.A
	case Const:
		b := []byte(e.Val)
		for i := range b {
			b[i] ^= 1
		}
		return s.Const(rtl.Const(b))
	}
	return s.node(Expr{Op: Not, Width: e.Width, A: a})
}

// comm returns the node of a commutative operator.
func (s *System) comm(op Op, w int, a, b Node) Node {
	if a > b {
		a, b = b, a
	}
	return s.node(Expr{Op: op, Width: w, A: a, B: b})
}

// fold applies f to the digits of two constants.
func (s *System) fold(a, b Node, f func(x, y byte) byte) (Node, bool) {
	x, y := s.exprs[a], s.exprs[b]
	if x.Op != Const || y.Op != Const {
		return 0, false
	}
	out := make([]byte, len(x.Val))
	for i := range out {
		out[i] = '0' + f(x.Val[i]&1, y.Val[i]&1)
	}
	return s.Const(rtl.Const(out)), true
}

// And returns the bitwise conjunction.
func (s *System) And(a, b Node) Node {
	w := s.same("and", a, b)
	switch {
	case s.is(a, '0') || s.is(b, '1') || a == b:
		return a
	case s.is(b, '0') || s.is(a, '1'):
		return b
	case s.Not(a) == b:
		return s.fill(w, rtl.Zero)
	}
	if n, ok := s.fold(a, b, func(x, y byte) byte {
		return x & y
	}); ok {
		return n
	}
	if n, ok := s.absorb(And, a, b); ok {
		return n
	}
	return s.comm(And, w, a, b)
}

// absorb applies x op (x op y) = x op y.
func (s *System) absorb(op Op, a, b Node) (Node, bool) {
	for range 2 {
		if e := &s.exprs[b]; e.Op == op && (e.A == a || e.B == a) {
			return b, true
		}
		a, b = b, a
	}
	return 0, false
}

// Or returns the bitwise disjunction.
func (s *System) Or(a, b Node) Node {
	w := s.same("or", a, b)
	switch {
	case s.is(a, '1') || s.is(b, '0') || a == b:
		return a
	case s.is(b, '1') || s.is(a, '0'):
		return b
	case s.Not(a) == b:
		return s.fill(w, rtl.One)
	}
	if n, ok := s.fold(a, b, func(x, y byte) byte {
		return x | y
	}); ok {
		return n
	}
	if n, ok := s.absorb(Or, a, b); ok {
		return n
	}
	return s.comm(Or, w, a, b)
}

// Xor returns the bitwise exclusive or.
func (s *System) Xor(a, b Node) Node {
	w := s.same("xor", a, b)
	switch {
	case a == b:
		return s.fill(w, rtl.Zero)
	case s.is(a, '0'):
		return b
	case s.is(b, '0'):
		return a
	case s.is(a, '1'):
		return s.Not(b)
	case s.is(b, '1'):
		return s.Not(a)
	}
	if n, ok := s.fold(a, b, func(x, y byte) byte {
		return x ^ y
	}); ok {
		return n
	}
	return s.comm(Xor, w, a, b)
}

// RedAnd is the and of the bits of a.
func (s *System) RedAnd(a Node) Node {
	return s.Eq(a, s.fill(s.Width(a), rtl.One))
}

// RedOr is the or of the bits of a.
func (s *System) RedOr(a Node) Node {
	return s.Not(s.Eq(a, s.fill(s.Width(a), rtl.Zero)))
}

// RedXor is the xor of the bits of a.
func (s *System) RedXor(a Node) Node {
	e := s.exprs[a]
	switch {
	case e.Width == 1:
		return a
	case e.Op == Const:
		return s.Bool(strings.Count(string(e.Val), "1")%2 == 1)
	}
	return s.node(Expr{Op: RedXor, Width: 1, A: a})
}

// Add returns the sum.
func (s *System) Add(a, b Node) Node {
	w := s.same("add", a, b)
	switch {
	case s.is(a, '0'):
		return b
	case s.is(b, '0'):
		return a
	}
	return s.comm(Add, w, a, b)
}

// Neg returns -a, and Sub a - b.
func (s *System) Neg(a Node) Node {
	return s.Add(s.Not(a), s.Uint(s.Width(a), 1))
}

// Sub is a - b.
func (s *System) Sub(a, b Node) Node {
	if a == b {
		return s.fill(s.Width(a), rtl.Zero)
	}
	return s.Add(a, s.Neg(b))
}

// Mul returns the low bits of the product.
func (s *System) Mul(a, b Node) Node {
	w := s.same("mul", a, b)
	switch {
	case s.is(a, '0'):
		return a
	case s.is(b, '0'):
		return b
	}
	return s.comm(Mul, w, a, b)
}

// UDiv returns the unsigned quotient, and URem the remainder.
func (s *System) UDiv(a, b Node) Node {
	return s.node(Expr{Op: UDiv, Width: s.same("div", a, b), A: a, B: b})
}

// URem is the remainder of UDiv.
func (s *System) URem(a, b Node) Node {
	return s.node(Expr{Op: URem, Width: s.same("rem", a, b), A: a, B: b})
}

// Shift returns a shifted by the unsigned number b, for Shl, Lshr and
// Ashr.
func (s *System) Shift(op Op, a, b Node) Node {
	w := s.same("shift", a, b)
	if s.is(b, '0') {
		return a
	}
	return s.node(Expr{Op: op, Width: w, A: a, B: b})
}

// Eq returns whether a and b are the same.
func (s *System) Eq(a, b Node) Node {
	w := s.same("eq", a, b)
	x, y := s.exprs[a], s.exprs[b]
	switch {
	case a == b:
		return s.Bool(true)
	case x.Op == Const && y.Op == Const:
		return s.Bool(false)
	case w == 1:
		return s.Not(s.Xor(a, b))
	}
	return s.comm(Eq, 1, a, b)
}

// Ult returns whether a is less than b, unsigned.
func (s *System) Ult(a, b Node) Node {
	w := s.same("ult", a, b)
	switch {
	case a == b || s.is(b, '0'):
		return s.Bool(false)
	case w == 1:
		return s.And(s.Not(a), b)
	}
	return s.node(Expr{Op: Ult, Width: 1, A: a, B: b})
}

// Slt returns whether a is less than b, in two's complement.
func (s *System) Slt(a, b Node) Node {
	w := s.same("slt", a, b)
	switch {
	case a == b:
		return s.Bool(false)
	case w == 1:
		return s.And(a, s.Not(b))
	}
	return s.node(Expr{Op: Slt, Width: 1, A: a, B: b})
}

// Concat returns hi above lo.
func (s *System) Concat(hi, lo Node) Node {
	x, y := s.exprs[hi], s.exprs[lo]
	switch {
	case x.Op == Const && y.Op == Const:
		return s.Const(x.Val + y.Val)
	case x.Op == Slice && y.Op == Slice && x.A == y.A &&
		x.Lo == y.Lo+y.Width:
		return s.Slice(x.A, y.Lo, x.Width+y.Width)
	}
	return s.node(Expr{
		Op: Concat, Width: x.Width + y.Width, A: hi, B: lo,
	})
}

// Cat concatenates parts, the most significant first. It builds a
// balanced tree, so that a wide word stays shallow.
func (s *System) Cat(parts ...Node) Node {
	if len(parts) == 1 {
		return parts[0]
	}
	m := len(parts) / 2
	return s.Concat(s.Cat(parts[:m]...), s.Cat(parts[m:]...))
}

// Slice returns w bits of a from bit lo.
func (s *System) Slice(a Node, lo, w int) Node {
	for {
		e := s.exprs[a]
		if lo < 0 || w < 1 || lo+w > e.Width {
			panic("ts: slice out of range")
		}
		if w == e.Width {
			return a
		}
		switch e.Op {
		case Const:
			return s.Const(e.Val.Slice(lo, w))
		case Slice:
			a, lo = e.A, e.Lo+lo
			continue
		case Concat:
			n := s.exprs[e.B].Width
			switch {
			case lo+w <= n:
				a = e.B
				continue
			case lo >= n:
				a, lo = e.A, lo-n
				continue
			}
			return s.Concat(s.Slice(e.A, 0, lo+w-n),
				s.Slice(e.B, lo, n-lo))
		}
		return s.node(Expr{Op: Slice, Width: w, A: a, Lo: lo})
	}
}

// Extend returns a in w bits: cut, or filled with zeros or, if signed,
// with the sign.
func (s *System) Extend(a Node, w int, signed bool) Node {
	n := s.Width(a)
	switch {
	case w <= n:
		return s.Slice(a, 0, w)
	case !signed:
		return s.Concat(s.fill(w-n, rtl.Zero), a)
	}
	return s.Concat(s.Repeat(s.Slice(a, n-1, 1), w-n), a)
}

// Repeat returns n copies of the bit a.
func (s *System) Repeat(a Node, n int) Node {
	parts := make([]Node, n)
	for i := range parts {
		parts[i] = a
	}
	return s.Cat(parts...)
}

// Ite returns a if the bit c is 1, else b.
func (s *System) Ite(c, a, b Node) Node {
	w := s.same("ite", a, b)
	for s.exprs[c].Op == Not {
		c, a, b = s.exprs[c].A, b, a
	}
	// Below c the other arm of an inner choice by c cannot be taken.
	if e := s.exprs[a]; e.Op == Ite && e.C == c {
		a = e.A
	}
	if e := s.exprs[b]; e.Op == Ite && e.C == c {
		b = e.B
	}
	switch {
	case s.True(c) || a == b:
		return a
	case s.False(c):
		return b
	case w > 1:
		return s.node(Expr{Op: Ite, Width: w, A: a, B: b, C: c})
	case s.True(a) || a == c:
		return s.Or(c, b)
	case s.False(a):
		return s.And(s.Not(c), b)
	case s.False(b) || b == c:
		return s.And(c, a)
	case s.True(b):
		return s.Or(s.Not(c), a)
	case s.Not(a) == b:
		return s.Xor(c, b)
	}
	return s.node(Expr{Op: Ite, Width: w, A: a, B: b, C: c})
}

// AndAll and OrAll join bits; without any they are 1 and 0.
func (s *System) AndAll(ns ...Node) Node {
	out := s.Bool(true)
	for _, n := range ns {
		out = s.And(out, n)
	}
	return out
}

// OrAll is the or of all of ns.
func (s *System) OrAll(ns ...Node) Node {
	out := s.Bool(false)
	for _, n := range ns {
		out = s.Or(out, n)
	}
	return out
}

// BitName is the name of bit i of a variable of w bits, "q[3]"; one of
// a single bit has the name of the variable.
func BitName(name string, i, w int) string {
	if w == 1 {
		return name
	}
	return fmt.Sprintf("%s[%d]", name, i)
}
