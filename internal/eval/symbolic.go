package eval

import "slices"

// symbolic.go lets synthesis (internal/synth) evaluate expressions over
// values that are only known in hardware. A symbolic scalar is an
// ordinary leaf of a Value whose number is a handle: everything that
// only moves leaves around (names, slices, concatenations, aggregates,
// bounds, conversions between array types) is evaluated by the one
// evaluator, and an operation that needs the number of a symbolic
// scalar goes to the machine's Symbolic. Static evaluation and
// simulation have no Symbolic and never see such a value.

// Symbolic evaluates the operations that depend on a symbolic value.
// At least one operand or index is, or holds, a symbolic scalar.
type Symbolic interface {
	// Operation is a predefined operation; a concatenation only if an
	// operand is an opaque array.
	Operation(b *Budget, o Op, rt *Type, args ...Value) (Value, error)
	// Index is a[idx...] where a is an opaque array or an index is
	// symbolic; a may hold no symbolic scalar.
	Index(b *Budget, a Value, idx []Value) (Value, error)
	// Slice is a(left dir right) where a is opaque or a bound is
	// symbolic.
	Slice(b *Budget, a Value, left, right Value, dir Dir) (Value, error)
	// Attr is 'POS, 'VAL, 'SUCC, 'PRED, 'LEFTOF or 'RIGHTOF of type t
	// with result type rt.
	Attr(b *Budget, k AttrKind, t, rt *Type, arg Value) (Value, error)
	// Choose is x if cond is true and y if it is false.
	Choose(b *Budget, cond, x, y Value) (Value, error)
}

// Guarded is a Symbolic that wants to know which operands an execution
// would not evaluate: with a symbolic condition the machine evaluates
// both sides of a short-circuit operator and of a conditional.
type Guarded interface {
	// Under says that what comes next, until done is called, is
	// evaluated only if the condition has the value holds.
	Under(cond Value, holds bool) (done func())
}

// Bounded is a Symbolic that makes ranges with a Sym.
type Bounded interface {
	// Bound is the bound i of r, r.Left or r.Right, as a value of type t.
	Bound(t *Type, r Range, i int64) (Value, error)
	// Between is the range l dir h, of which one is symbolic.
	Between(l, h Value, dir Dir) (Range, error)
}

// Checked is a Symbolic that wants to know which subtype a symbolic
// scalar has to be in, by a qualified expression or a conversion.
type Checked interface {
	Checking(v Value, t *Type) error
}

// bound returns a bound i of r.
func (m *Machine) bound(t *Type, r Range, i int64) (Value, error) {
	if r.Sym != 0 {
		if s, ok := m.Sym.(Bounded); ok {
			return s.Bound(t, r, i)
		}
		return Value{}, NotStatic("a range whose bounds are signals")
	}
	return Value{T: t, I: i}, nil
}

// under tells the Symbolic that the next expression is only evaluated
// if cond is holds.
func (m *Machine) under(cond Value, holds bool) (done func()) {
	if cond.F != 0 {
		if g, ok := m.Sym.(Guarded); ok {
			return g.Under(cond, holds)
		}
	}
	return nothing
}

func nothing() {}

// SymbolicScalar returns the scalar of type t whose value is the
// symbolic handle id of kind kind (not 0; the owner's own). With an
// array type and bounds it is an opaque array, whose elements only
// Symbolic.Index can reach.
func SymbolicScalar(t *Type, kind int, id int64) Value {
	return Value{T: t, I: id, F: float64(kind)}
}

// Symbolic returns the handle and its kind if v is a symbolic scalar;
// the kind is 0 for every other value.
func (v Value) Symbolic() (kind int, id int64) {
	if v.F == 0 || v.T == nil || v.T.Kind == KindFloating {
		return 0, 0
	}
	return int(v.F), v.I
}

// HasSymbolic reports whether v is or holds a symbolic scalar.
func (v Value) HasSymbolic() bool {
	if v.E == nil {
		return v.F != 0 && v.T != nil && v.T.Kind != KindFloating
	}
	for i := range v.E {
		if v.E[i].HasSymbolic() {
			return true
		}
	}
	return false
}

func opaque(v Value) bool {
	return v.F != 0 && v.E == nil && v.Kind() == KindArray
}

func anySymbolic(vs []Value) bool {
	for i := range vs {
		if vs[i].HasSymbolic() {
			return true
		}
	}
	return false
}

// apply is Apply for operands that may be symbolic. A concatenation
// moves its operands' elements only,
// unless one of them is opaque and has none.
func (m *Machine) apply(o Op, rt *Type, args ...Value) (Value, error) {
	if m.Sym != nil && (o != OpConcat && anySymbolic(args) ||
		o == OpConcat && slices.ContainsFunc(args, opaque)) {
		if err := m.Budget.Step(1); err != nil {
			return Value{}, err
		}
		return m.Sym.Operation(m.Budget, o, rt, args...)
	}
	return Apply(m.Budget, o, rt, args...)
}
