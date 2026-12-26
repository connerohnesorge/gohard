package elab

import (
	"github.com/connerohnesorge/gohard/v3/internal/cst"
	"github.com/connerohnesorge/gohard/v3/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v3/internal/eval"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
)

// stmts.go gives synthesis (internal/synth) the statements of the
// elaborated design in the form the interpreter runs them in.

// A SignalStmt is a signal assignment (LRM 10.5): one value per branch.
type SignalStmt struct {
	Target *sema.Expr
	Values []SignalValue
	// Selector is not nil for a selected assignment, Matching for
	// "with ... select?".
	Selector *sema.Expr
	Matching bool
	// Force marks a force or release.
	Force bool
}

// A SignalValue is a branch of a signal assignment.
type SignalValue struct {
	// Cond is the condition of a conditional assignment (nil: else).
	Cond *sema.Expr
	// Choices and Others are the alternative of a selected one.
	Choices []*sema.Expr
	Others  bool
	// Value is the first waveform element, nil for unaffected; Null
	// marks the null transaction.
	Value *sema.Expr
	Null  bool
	// Delayed is set if any element has an after clause or the
	// assignment a delay mechanism, Elements counts the elements.
	Delayed  bool
	Elements int
}

// Statements finds what the typed statement tree does not carry.
type Statements struct{ pc *progCache }

// Statements returns the statement finder of d.
func (d *Design) Statements() *Statements {
	return &Statements{newProgCache(d)}
}

// Signal returns the signal assignment st of file f, whose typed target
// is target (nil for a concurrent one).
func (s *Statements) Signal(f *sema.File, st cst.Node, target *sema.Expr,
) (*SignalStmt, error) {
	g, err := s.pc.sigStmt(f, st, target)
	if err != nil {
		return nil, err
	}
	out := &SignalStmt{Target: g.target, Selector: g.selector,
		Matching: g.matching,
		Force:    g.form == sigForce || g.form == sigRelease}
	for i, ws := range g.waves {
		v := SignalValue{Elements: len(ws), Delayed: g.delay.transport ||
			g.delay.reject != nil}
		if i < len(g.conds) {
			v.Cond = g.conds[i]
		}
		if i < len(g.choices) {
			v.Choices, v.Others = g.choices[i], g.others[i]
		}
		if len(ws) > 0 && !g.unaff[i] {
			v.Value, v.Null = ws[0].value, ws[0].null
		}
		for _, w := range ws {
			v.Delayed = v.Delayed || w.after != nil
		}
		out.Values = append(out.Values, v)
	}
	return out, nil
}

// Concurrent returns the statement of the process equivalent to the
// concurrent statement p; for a signal assignment, whose parts Signal
// gives, and nil for a statement that is no process.
func (s *Statements) Concurrent(p *Proc) (*sema.SeqStmt, error) {
	n, err := s.pc.concurrent(p)
	if err != nil || n == nil {
		return nil, err
	}
	return n.s, nil
}

// Sensitivity returns the names in the sensitivity list of the process
// p; listed is false if it has none, or one that says all.
func (s *Statements) Sensitivity(p *Proc) (names []*sema.Expr,
	listed bool, err error,
) {
	if p.Stmt.Kind != sema.StmtProcess {
		return nil, false, nil
	}
	l := cst.ProcessStmt{Node: p.Stmt.Node}.Sensitivity()
	if l.IsZero() || !l.All().IsZero() {
		return nil, false, nil
	}
	for n := range l.Names() {
		e, err := s.pc.mustExpr(p.File, n.Node)
		if err != nil {
			return nil, true, err
		}
		names = append(names, e)
	}
	return names, true, nil
}

// PortActual returns the actual of port x of the entity instance in:
// nil if there is none, or the subelement associations of x if it is
// associated in parts. They are names of in.Outer(), written in file.
func (d *Design) PortActual(in *hier.Instance, x *sema.Decl) (a *sema.Expr,
	parts []hier.PortAssoc, file *sema.File,
) {
	if parts := d.partsOf(in, x); parts != nil {
		return nil, parts, parts[0].File
	}
	as := d.assocOf(in, x)
	return as.Actual, nil, as.File
}

// SameValues returns the operand of a conversion that changes only the
// subtype (see sameValues), else e.
func SameValues(e *sema.Expr) *sema.Expr { return sameValues(e) }

// IsStandIn reports whether in runs stand-in code (simulation.models).
func (d *Design) IsStandIn(in *hier.Instance) bool {
	return d.modeled[in]
}

// Shape returns the subtype and the initial value of the signal or port
// x declared in the instance in.
func (d *Design) Shape(in *hier.Instance, x *sema.Decl) (*eval.Type,
	eval.Value, bool,
) {
	id, ok := d.sigs[sigKey{in, x}]
	if !ok {
		return nil, eval.Value{}, false
	}
	s := &d.Model.Signals[id]
	return s.Type, s.Init, true
}
