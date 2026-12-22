package sim

import (
	"errors"
	"slices"
	"strconv"

	"github.com/connerohnesorge/gohard/v2/internal/eval"
)

// RangeCheck requires that the elements First .. First+N-1 of the signal
// Sig have values of the subtype Type (LRM 14.7.3.4, 9.3.6). A port
// shares its nets with its actual, so what one side may hold and the
// other may not has to be checked on the net. Elaboration makes a check
// only where that can happen; the net is checked when its value changes,
// and once at initialization.
type RangeCheck struct {
	Sig      SigID
	First, N int
	Type     *eval.Type // a scalar subtype
	// Of and To name the two sides in the error: "value 12 of n is out
	// of range 0 to 7 of port p". Elem says that To is Sig itself or a
	// conversion for it, whose element is named, as in "port p(1)".
	Of, To string
	Elem   bool
	Inst   string
	Src    SrcRef // the association
}

// netCheck is a RangeCheck of one net; next is 1 + the index of another
// one of the same net.
type netCheck struct {
	check, leaf, next int32
}

// buildChecks indexes Model.Ranges by net.
func (k *Kernel) buildChecks() error {
	for ci, c := range k.m.Ranges {
		lo, hi, err := k.span(Target{Sig: c.Sig, First: c.First, N: c.N})
		if err != nil {
			return err
		}
		if k.checked == nil {
			k.checked = make([]int32, len(k.nets))
		}
		for j := lo; j < hi; j++ {
			ni := k.sigs[c.Sig].nets[j]
			k.checks = append(k.checks, netCheck{check: int32(ci),
				leaf: int32(j), next: k.checked[ni]})
			k.checked[ni] = int32(len(k.checks))
		}
	}
	return nil
}

// checkNet ends the run with sim/runtime-error if v is no value for net
// ni, and reports whether it did.
func (k *Kernel) checkNet(ni int32, v eval.Value) bool {
	var bad *netCheck
	for i := k.checked[ni]; i != 0; i = k.checks[i-1].next {
		// The first of the model's checks counts: they are in the
		// order of the hierarchy.
		if c := &k.checks[i-1]; !within(v, k.m.Ranges[c.check].Type) {
			bad = c
		}
	}
	if bad == nil {
		return false
	}
	c := &k.m.Ranges[bad.check]
	v.T = c.Type
	to := c.To
	if c.Elem {
		to += leafName(k.m.Signals[c.Sig].Init, int(bad.leaf))
	}
	k.runtimeAt(c.Src, c.Inst, errors.New("value "+v.Image()+" of "+c.Of+
		" is out of range "+c.Type.RangeText()+" of "+to))
	return true
}

// checkInitial checks the initial values.
func (k *Kernel) checkInitial() {
	for ni, c := range k.checked {
		if c != 0 && k.checkNet(int32(ni), k.nets[ni].cur) {
			return
		}
	}
}

// within reports whether the scalar v is a value of the subtype t.
func within(v eval.Value, t *eval.Type) bool {
	if t == nil {
		return true
	}
	switch t.Kind {
	case eval.KindInteger, eval.KindEnum, eval.KindPhysical:
		return t.Range.Contains(v.I)
	case eval.KindFloating:
		return t.Real.Contains(v.F)
	}
	return true
}

// leafName is the suffix that names leaf i of a value of the shape v:
// "(3).f", or "" for a scalar.
func leafName(v eval.Value, i int) string {
	if isLeaf(v) {
		return ""
	}
	e := 0
	for ; e < len(v.E)-1 && i >= leaves(v.E[e]); e++ {
		i -= leaves(v.E[e])
	}
	if e >= len(v.E) {
		return ""
	}
	if v.T.Kind == eval.KindRecord {
		if fs := v.T.BaseType().Fields; e < len(fs) {
			return "." + fs[e].Name + leafName(v.E[e], i)
		}
		return leafName(v.E[e], i)
	}
	s, at := "", int64(e)
	for d, v0 := range slices.Backward(v.B) {
		n := v0.Len()
		x := v0.At(at % n)
		ix := strconv.FormatInt(x, 10)
		if ts := v.T.BaseType().Index; d < len(ts) &&
			ts[d].Kind == eval.KindEnum {
			ix = eval.Enum(ts[d], x).Image()
		}
		if s != "" {
			ix += ", "
		}
		s, at = ix+s, at/n
	}
	return "(" + s + ")" + leafName(v.E[e], i)
}

// scalarOf is the element type of an array type, and t itself otherwise.
func scalarOf(t *eval.Type) *eval.Type {
	if t != nil && t.Kind == eval.KindArray {
		return t.Elem
	}
	return t
}

// foreignValues reports whether the net of leaf j of signal s may hold a
// value that the type t of the leaf, or of the array that the leaf
// starts, has not: the value fits the signal that owns the net, whose
// type may be wider than that of a port, unless a resolution function
// made it. It decides once what traceValue would check for each value.
func (m *Model) foreignValues(s SigID, j int, t *eval.Type) bool {
	for range len(m.Signals) {
		sig := &m.Signals[s]
		if !sig.Collapsed {
			return sig.Resolve != nil || sig.LeafResolve != nil ||
				!scalarOf(t).Contains(LeafType(sig.Type, sig.Init, j))
		}
		if sig.Pieces != nil || int(sig.Of) < 0 ||
			int(sig.Of) >= len(m.Signals) {
			return true
		}
		s, j = sig.Of, j+sig.Offset
	}
	return true
}

// ownValue is the value of leaf j of signal s, whose type is t, for the
// trace when its net holds v, which t has not. A port of mode out or
// buffer has its driving value (LRM 14.7.3.3), which its actual need not
// have if the actual has other sources or none: what a process inside
// the port's instance drives, or the port's default value. On any other
// signal such a value has ended the run, or was there from the start.
func (k *Kernel) ownValue(s SigID, j int, t *eval.Type) eval.Value {
	sig := &k.m.Signals[s]
	for _, d := range k.nets[k.sigs[s].nets[j]].drivers {
		x := &k.drivers[d]
		if x.proc >= 0 && !x.null && within(x.cur, t) &&
			inside(k.m.Processes[x.proc].Path, sig.Path) {
			return x.cur
		}
	}
	v, _ := leafAt(sig.Init, j)
	if !within(v, t) {
		v = eval.Value{T: t, I: t.Range.Low(), F: t.Real.Low()}
	}
	return v
}

// inside reports whether the process is in the instance that the port is
// a port of.
func inside(process, port string) bool {
	n := len(port)
	for n > 0 && port[n-1] != '.' {
		n--
	}
	return n > 0 && len(process) > n && process[:n] == port[:n]
}
