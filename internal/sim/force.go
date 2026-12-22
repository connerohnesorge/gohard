package sim

import (
	"errors"

	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// ForceMode is the mode of a force or release (LRM 10.5.2.1).
type ForceMode uint8

// Force modes. ForceDefault picks the LRM default for the target
// (DefaultForceMode).
const (
	ForceDefault ForceMode = iota
	// ForceIn forces the effective value: what readers of the signal
	// see.
	ForceIn
	// ForceOut forces the driving value: the value the signal's
	// sources produce, which readers see unless a force of mode in is
	// also in effect.
	ForceOut
)

// String returns the VHDL keyword.
func (m ForceMode) String() string {
	switch m {
	case ForceIn:
		return "in"
	case ForceOut:
		return "out"
	}
	return "default"
}

// DefaultForceMode returns the force mode of a force or release
// without an explicit mode (LRM 10.5.2.1): in for a port of mode in and
// for a signal that is not a port, out for a port of mode out, inout or
// buffer.
func DefaultForceMode(s *Signal) ForceMode {
	switch s.Dir {
	case trace.Out, trace.Inout, trace.Buffer:
		return ForceOut
	}
	return ForceIn
}

// ForceMode forces t to v in mode m from the next delta on. A force of
// mode in replaces the effective value; one of mode out replaces the
// driving value (the resolved value of the drivers). Both apply to the
// net element the target shares with its actual: a collapsed port and
// its actual are one net, so a force on either reaches both. A force
// of mode in hides a force of mode out until it is released.
func (c *Ctx) ForceMode(t Target, v eval.Value, m ForceMode) error {
	return c.force(t, v, false, c.out(t, m))
}

// ReleaseMode releases a force of mode m on t. Releasing returns the
// signal to its driving value at the next delta; it does not schedule
// a transaction on any driver. Releasing a part that is not forced
// does nothing.
func (c *Ctx) ReleaseMode(t Target, m ForceMode) error {
	return c.force(t, eval.Value{}, true, c.out(t, m))
}

func (c *Ctx) out(t Target, m ForceMode) bool {
	if m == ForceDefault {
		if int(t.Sig) < 0 || int(t.Sig) >= len(c.k.m.Signals) {
			return false
		}
		m = DefaultForceMode(&c.k.m.Signals[t.Sig])
	}
	return m == ForceOut
}

// Forced reports whether any element of s is under a force of either
// mode.
func (c *Ctx) Forced(s SigID) bool {
	for _, ni := range c.k.sigs[s].nets {
		if f := c.k.nets[ni].forced; f != 0 {
			if nf := &c.k.forced[f-1]; nf.forced || nf.oforced {
				return true
			}
		}
	}
	return false
}

// ForceTraced forces from outside the run, between two cycles, trace
// signal ti (its index in the design the trace writer was given), or
// its element elem when elem is not -1, to v from the next delta on,
// with a force of mode in. The debugger's forks do this (#74): no
// process is named as its cause.
func (k *Kernel) ForceTraced(ti, elem int, v trace.Value) error {
	if len(k.traceSigs) == 0 {
		// A Clone of a kernel that had not started.
		_, k.traceSigs = k.m.traceDesign()
	}
	if ti < 0 || ti >= len(k.traceSigs) || k.current >= 0 {
		return errors.New("no such signal")
	}
	ts := &k.traceSigs[ti]
	vs, first := []trace.Value{v}, ts.first
	if ts.tmpl.T != nil && ts.tmpl.T.Kind == eval.KindArray {
		if elem < 0 {
			vs = v.Elems
			if len(vs) != ts.n {
				return eval.LengthError(int64(ts.n), int64(len(vs)))
			}
		} else {
			first += elem
		}
	}
	if elem >= ts.n {
		return errors.New("no such element")
	}
	ops := make([]forceOp, len(vs))
	for i, x := range vs {
		leaf, _ := leafAt(k.m.Signals[ts.sig].Init, first+i)
		e := eval.Value{T: leaf.T, I: x.Int}
		if ts.real {
			e = eval.Value{T: leaf.T, F: x.Real}
		}
		e, err := eval.Check(e, leafType(k.m.Signals[ts.sig].Type,
			k.m.Signals[ts.sig].Init, first+i))
		if err != nil {
			return err
		}
		ops[i] = forceOp{net: k.sigs[ts.sig].nets[first+i], v: e,
			proc: -1}
	}
	k.forces = append(k.forces, ops...)
	return nil
}

// leafType is the subtype of leaf i of a signal of type t with the shape
// v; the type of its value when t does not say.
func leafType(t *eval.Type, v eval.Value, i int) *eval.Type {
	for !isLeaf(v) && len(v.E) > 0 {
		e := 0
		for ; e < len(v.E)-1 && i >= leaves(v.E[e]); e++ {
			i -= leaves(v.E[e])
		}
		var f *eval.Type
		switch {
		case t == nil:
		case t.Kind == eval.KindArray:
			f = t.Elem
		case e < len(t.Fields):
			f = t.Fields[e].Type
		case e < len(t.BaseType().Fields):
			f = t.BaseType().Fields[e].Type
		}
		t, v = f, v.E[e]
	}
	if t == nil {
		return v.T
	}
	return t
}

// FailForce ends the run with sim/runtime-error: a force of a fork
// cannot be made.
func (k *Kernel) FailForce(err error) { k.runtime(-1, err) }
