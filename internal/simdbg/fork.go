package simdbg

import (
	"errors"
	"fmt"

	"github.com/connerohnesorge/gohard/v3/internal/simrun"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// Force is the force of a fork from the current stop (#74): signal,
// named as in Signal, gets value, a literal as in a condition, after
// the delta cycle of the stop, to the end of the run. Nothing is
// forced here: a fork is a run of its own (simrun.Options.Forces), so
// this session and its trace stay as they are.
func (s *Session) Force(signal, value string, scopes []string) (
	simrun.Force, error,
) {
	s.initialize()
	return s.hist.force(s.stop, signal, value, scopes)
}

// Force is Session.Force.
func (p *Post) Force(signal, value string, scopes []string) (
	simrun.Force, error,
) {
	if p.live != nil {
		return p.live.Force(signal, value, scopes)
	}
	return p.hist.force(p.stop, signal, value, scopes)
}

func (h *history) force(at *Stop, signal, value string,
	scopes []string,
) (simrun.Force, error) {
	none := simrun.Force{}
	if at == nil {
		return none, errors.New("the run is not stopped")
	}
	r, err := h.find(signal, scopes)
	if err != nil {
		return none, err
	}
	toks, err := condTokens(value)
	if err != nil {
		return none, err
	}
	p := &condParser{h: h, toks: toks, c: &cond{},
		names: func(string) (int, int, error) {
			return 0, 0, errors.New("no names here")
		}}
	o, err := p.operand()
	if err != nil {
		return none, err
	}
	if p.i < len(toks) {
		return none, fmt.Errorf("unexpected %s after the value",
			toks[p.i])
	}
	to := signalOperand(h, r.sig, r.elem)
	if err := o.convert(&to); err != nil {
		return none, err
	}
	if o.num != nil {
		if o.num.BitLen() > to.n {
			return none, fmt.Errorf("%s does not fit %d bits", o.lit,
				to.n)
		}
		for i := to.n - 1; i >= 0; i-- {
			c := byte('0' + o.num.Bit(i))
			o.v.Elems = append(o.v.Elems, trace.LogicValue(c))
		}
	}
	return simrun.Force{At: at.Time, Delta: at.Delta, Signal: r.Path,
		Value: trace.ValueText(to.ty, to.et, o.v)}, nil
}
