package elab

import (
	"github.com/connerohnesorge/gohard/v3/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v3/internal/eval"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
)

// constant.go computes, without a run, the values of the design that
// only the interpreter can: a memory's contents read from a file by an
// impure function (Options.Constants). Synthesis needs them.

// Constant returns the value of the constant x of a design region as in
// sees it, if its value needs the interpreter; ok is false for every
// other declaration and without Options.Constants.
func (d *Design) Constant(in *hier.Instance, x *sema.Decl, b *eval.Budget,
) (v eval.Value, ok bool, err error) {
	if d.consts == nil || !d.consts.runtimeConst(in.Evaluator(), x) {
		return v, false, nil
	}
	err = d.interpret(in, b, func(m *machine) error {
		s, err := m.shared(m.sharedKeyOf(x))
		v = s.v
		return err
	})
	return v, true, err
}

// initial computes x's initial value, which the static evaluator cannot.
func (d *Design) initial(in *hier.Instance, x *sema.Decl,
) (v eval.Value, err error) {
	err = d.interpret(in, d.Budget, func(m *machine) error {
		v, err = m.ev.Eval(x.Value, m.b)
		return err
	})
	return v, err
}

// interpret runs f on a machine without a process in in.
func (d *Design) interpret(in *hier.Instance, b *eval.Budget,
	f func(m *machine) error,
) error {
	// Only what is asked for is elaborated: nothing else runs.
	d.consts.eager = true
	m := &machine{w: d.consts, idx: -1, b: b,
		prog:   &program{path: in.Path, inst: in},
		frames: []frame{{vars: map[*sema.Decl]slot{}}}}
	m.ev = in.Evaluator().WithDynamic(m)
	_, err := metered(b, func(sb *eval.Budget) (struct{}, error) {
		m.b = sb
		return struct{}{}, f(m)
	})
	return err
}
