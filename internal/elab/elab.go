// Package elab lowers an analyzed design (internal/sema) into the
// simulation model of internal/sim (#35): every signal and port of
// every instance of one testbench with its evaluated subtype, initial
// value and resolution, ports collapsed onto their actuals (mode-view
// ports with a mode per element, #17), and one process per process
// statement or concurrent statement, with instance paths such as
// tb.dut.u0 that match internal/elab/hier, the language server and the
// trace.
//
// The hierarchy comes from hier.Build; elab adds what the simulator
// needs. Process behaviour is not built here: Options.Code is the hook
// the sequential interpreter fills (Proc carries the instance, the
// statement and the instance's evaluator), so elaboration stays one
// pass over the hierarchy whatever executes the processes. Source
// references are file plus byte span (sim.SrcRef), never tree IDs.
//
// Every evaluation charges the run's step budget (Options.Budget,
// simulation.step_budget), hierarchy evaluation included, so an
// elaboration that does not fit gives sim/budget-exceeded before the
// first cycle. Elaborate is a pure function of the analysis and the
// options: signals and processes come in hierarchy (declaration)
// order, which is the kernel's process sequence for seed 0.
//
// Hooks for later work: Proc.Stmt kinds the interpreter does not run
// yet (PSL directives, concurrent procedure calls) simply get no code
// from Options.Code and are listed in Design.Missing; stand-in models
// (simulation.models) mark their processes sim.Process.Modeled; force
// and release are kernel operations (sim.Ctx.Force); external names
// resolve through Design.Lookup by path.
package elab

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/cst"
	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v3/internal/eval"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
	"github.com/connerohnesorge/gohard/v3/internal/sim"
	"github.com/connerohnesorge/gohard/v3/internal/token"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// Options configure Elaborate.
type Options struct {
	// Top names the testbench entity or configuration ("tb",
	// "work.tb").
	Top string
	// Budget is the run's step budget (simulation.step_budget); nil
	// means a fresh budget of StepBudget steps (0: unlimited).
	Budget     *eval.Budget
	StepBudget int64
	// Code builds the behaviour of a process; nil, or a nil Code,
	// leaves the process without code (Design.Missing lists them).
	Code func(d *Design, p *Proc) (sim.Code, error)
	// Env is the world the std.env functions called during
	// elaboration see (generics, signal initial values and design
	// constants that call TOOL_NAME, GETENV, FILE_LINE, ...): the
	// interpreter's InterpOptions.Env of the same run.
	Env EnvOptions
	// InterpretedBodies runs every ieee function from its source,
	// without the native Go bodies of internal/ieeenative (#59): the
	// reference the natives are checked against. Values and traces
	// are the same either way; step counts differ.
	InterpretedBodies bool
	// Constants, if set, computes the initial values that call impure
	// functions, and the constants Design.Constant is asked for, with
	// the interpreter in a world of these options. Nil leaves the
	// former unsupported.
	Constants *InterpOptions
	// Generics replace the defaults of the top's generics. A bad one
	// is cli/usage.
	Generics []hier.Override
}

// Proc is one elaborated process: a process statement or a concurrent
// statement (assignment, assertion, procedure call, PSL directive)
// that runs as one.
type Proc struct {
	// Index is the process's index in Model.Processes.
	Index int
	Path  string
	Inst  *hier.Instance
	Stmt  *sema.Stmt
	// Ev is the instance's evaluator: generics and generate parameters
	// bound.
	Ev   *sema.Evaluator
	File *sema.File
	// Actual, if set, makes the process the implicit one that assigns
	// the expression to Target, of the subtype Type: to a port, an
	// expression that is not static (VHDL-2008, LRM 6.5.6.3), or to the
	// actual of a port, the conversion of that port (LRM 6.5.7.1).
	// Stmt is the instance.
	Actual *sema.Expr
	Target sim.Target
	Type   *eval.Type
}

// Design is an elaborated testbench.
type Design struct {
	Model *sim.Model
	Top   *hier.Instance
	Procs []*Proc
	// Missing lists the processes Options.Code gave no code, by path.
	Missing []string
	Budget  *eval.Budget

	r       *sema.Result
	sigs    map[sigKey]sim.SigID        // lookup only
	byPath  map[string]sim.SigID        // lookup only
	drives  map[*sema.Stmt][]*sema.Expr // hier.Result.Drives
	parent  map[*hier.Instance]*hier.Instance
	res     []resolverEntry
	modeled map[*hier.Instance]bool // lookup only
	checked []*sema.Decl            // stand-ins whose ports were checked
	// modeledInsts are the entity instances running stand-in code.
	modeledInsts []*hier.Instance
	diags        []diag.Diagnostic
	stopped      bool
	// interp is the world Interpret's processes share.
	interp *world
	// consts is the world of Options.Constants.
	consts *world
	// varPorts binds each variable port (VHDL-2019 shared-variable
	// ports of protected type) of an entity instance to the shared
	// object it denotes; lookup only. ownPorts are the ports that are
	// objects of their own (open, or of the top), in elaboration
	// order.
	varPorts map[sigKey]sharedKey
	ownPorts []sharedKey
	// native runs the ieee functions with a native body natively
	// (not Options.InterpretedBodies).
	native bool
	// hook observes the statements the processes run (SetStmtHook);
	// debug is the same hook when it is a DebugHook (#68).
	hook  sema.StmtHook
	debug DebugHook
}

// SetStmtHook makes every statement the design's processes run from
// now on, and every decision they take, known to h (nil: none): the
// statements of process and concurrent statements, of the subprograms
// they call (pure functions included) and of the resolution functions
// the kernel calls (#62 coverage, #68). Install it after Elaborate and
// before the kernel runs, so the evaluations of elaboration are not
// reported, and run the kernel with sim.Options.Uncached so the
// kernel calls every resolution it would make without its cache. The
// hook observes only: values, the trace and step counts stay the
// same. A DebugHook is told where the interpreter's statements run
// instead (ProcStmt), and may halt the run.
func (d *Design) SetStmtHook(h sema.StmtHook) {
	d.hook = h
	d.debug, _ = h.(DebugHook)
	if d.Top != nil {
		// Every instance's evaluator shares the design state of the
		// hierarchy's (hier.Instance.Evaluator).
		d.Top.Evaluator().SetStmtHook(h)
	}
	for _, e := range d.res {
		if fr, ok := e.r.(*FuncResolver); ok {
			fr.ev.SetStmtHook(h)
		}
	}
}

type sigKey struct {
	in *hier.Instance
	d  *sema.Decl
}

// Elaborate builds the design of the testbench o.Top. The diagnostics
// are elaboration-time simulation diagnostics (sim/budget-exceeded,
// sim/runtime-error, unsupported/construct); static design errors are
// sema's and hier's and are not repeated.
func Elaborate(r *sema.Result, o Options) (*Design, []diag.Diagnostic) {
	b := o.Budget
	if b == nil {
		b = eval.NewBudget(o.StepBudget)
	}
	d := &Design{Model: &sim.Model{}, Budget: b, r: r,
		sigs: map[sigKey]sim.SigID{}, byPath: map[string]sim.SigID{},
		parent:   map[*hier.Instance]*hier.Instance{},
		modeled:  map[*hier.Instance]bool{},
		varPorts: map[sigKey]sharedKey{}, native: !o.InterpretedBodies}
	if o.Constants != nil {
		d.consts = newWorld(d, *o.Constants)
	}
	steps := b.Limit()
	if steps <= 0 {
		steps = eval.EditorSteps
	}
	h := hier.Build(r, hier.Options{Tops: []string{o.Top}, Steps: steps,
		TotalSteps: steps, Natives: d.natives(o.Env),
		Reporter: elabReporter{d: d}, NativeBodies: d.native,
		Generics: o.Generics})
	if d.charge(h.Steps, sim.SrcRef{}) {
		return d, d.diags
	}
	d.drives = h.Drives
	if len(h.Tops) == 0 {
		return nil, []diag.Diagnostic{diag.New(diag.SimUnknownTestbench,
			o.Top, "none")}
	}
	for _, bad := range h.BadGenerics {
		d.diags = append(d.diags, diag.New(diag.CLIUsage, bad))
	}
	for _, dg := range h.Diagnostics {
		// gohard check finds it in the entities nothing instantiates.
		// Another top, such as a configuration, is elaborated here only.
		if dg.Code == diag.SemaMultipleSources {
			d.diags = append(d.diags, dg)
		}
	}
	for _, dg := range h.Unmatched {
		// gohard check does not report it for an entity that has a
		// configuration declaration.
		if dg.Severity == diag.Error {
			d.diags = append(d.diags, dg)
		}
	}
	if len(d.diags) > 0 {
		return d, d.diags
	}
	top := h.Tops[0]
	d.Top = top
	d.Model.Testbench = top.Path
	d.Model.Src = d.declSrc(top.Entity)
	if g := unboundGeneric(top); g != nil {
		// No actual can bind it: the entity is not a testbench as it
		// stands (the design's error, as NVC's "missing value for
		// generic").
		d.runtime(d.declSrc(g), top.Path, errors.New("the generic "+
			g.Text+" of the testbench "+top.Path+" has no default"))
		return d, d.diags
	}
	d.instance(top)
	if d.stopped {
		return d, d.diags
	}
	d.markModeled()
	for _, p := range d.Procs {
		var code sim.Code
		if o.Code != nil {
			c, err := o.Code(d, p)
			if err != nil {
				d.runtime(d.Model.Processes[p.Index].Src, p.Path, err)
				continue
			}
			code = c
		}
		if code == nil {
			d.Missing = append(d.Missing, p.Path)
			continue
		}
		d.Model.Processes[p.Index].Code = code
	}
	return d, d.diags
}

// unboundGeneric returns a generic constant of the top instance top
// that has neither a default nor an override, nil if there is none.
func unboundGeneric(top *hier.Instance) *sema.Decl {
	for _, g := range top.Generics {
		if x := g.Decl; x.Kind == sema.DeclGeneric && x.Value == nil &&
			!g.Known {
			return x
		}
	}
	return nil
}

// Lookup returns the signal with the hierarchical path p (external
// names, the language server's value lookup).
func (d *Design) Lookup(p string) (sim.SigID, bool) {
	id, ok := d.byPath[strings.ToLower(p)]
	return id, ok
}

// Signal returns the signal of the declaration x (a signal or port)
// as seen from instance in: in's own, else an enclosing instance's
// (blocks and generates see their architecture's signals).
func (d *Design) Signal(in *hier.Instance, x *sema.Decl) (sim.SigID,
	bool,
) {
	for ; in != nil; in = d.parent[in] {
		if id, ok := d.sigs[sigKey{in, x}]; ok {
			return id, true
		}
		if in.Kind == hier.KindEntity {
			// Names inside an entity never reach the instantiating
			// architecture.
			break
		}
	}
	return 0, false
}

// VarPort returns the object that the variable port x (a VHDL-2019
// shared-variable port of protected type, LRM 6.5.2) denotes as seen
// from instance in (the entity instance declaring x, or a block or
// generate inside it): the shared variable of its actual, named by
// its declaring instance (nil for a package) and declaration. A port
// whose actual is a variable port of the enclosing entity is followed
// to that port's object; an open port, or a port of the top, is an
// object of its own: (the entity instance, x).
func (d *Design) VarPort(in *hier.Instance, x *sema.Decl) (*hier.Instance,
	*sema.Decl, bool,
) {
	k, ok := d.varPortKey(in, x)
	return k.in, k.d, ok
}

// varPortKey is VarPort's shared object key.
func (d *Design) varPortKey(in *hier.Instance, x *sema.Decl) (sharedKey,
	bool,
) {
	for ; in != nil; in = d.parent[in] {
		if k, ok := d.varPorts[sigKey{in, x}]; ok ||
			in.Kind == hier.KindEntity {
			return k, ok
		}
	}
	return sharedKey{}, false
}

// Parent returns the instance enclosing in (nil for the top).
func (d *Design) Parent(in *hier.Instance) *hier.Instance {
	return d.parent[in]
}

// charge counts n elaboration steps; it reports whether the budget ran
// out (sim/budget-exceeded at time 0).
func (d *Design) charge(n int64, src sim.SrcRef) bool {
	if d.stopped {
		return true
	}
	if err := d.Budget.Step(n); err != nil {
		d.stopped = true
		dg := diag.New(diag.SimBudgetExceeded, "step",
			strconv.FormatInt(d.Budget.Limit(), 10)+" steps", "0 fs")
		if src.Path != "" {
			dg = dg.At(src.Path, src.Line, src.Col)
		}
		d.diags = append(d.diags, dg)
		return true
	}
	return false
}

// runtime reports an error of elaboration as sim/runtime-error, or,
// when it is a legal construct GoHard does not evaluate yet
// (*sema.UnsupportedError anywhere in its chain), as
// unsupported/construct (please report, exit 2).
func (d *Design) runtime(src sim.SrcRef, inst string, err error) {
	if what, ok := sema.UnsupportedWhat(err); ok {
		d.unsupported(src, what)
		return
	}
	dg := diag.New(diag.SimRuntimeError, err.Error(), inst, "0 fs")
	if src.Path != "" {
		dg = dg.At(src.Path, src.Line, src.Col)
	}
	d.diags = append(d.diags, dg)
}

func (d *Design) unsupported(src sim.SrcRef, what string) {
	dg := diag.New(diag.UnsupportedConstruct, what)
	if src.Path != "" {
		dg = dg.At(src.Path, src.Line, src.Col)
	}
	d.diags = append(d.diags, dg)
}

func srcOf(f *sema.File, sp cst.Range) sim.SrcRef {
	if f == nil {
		return sim.SrcRef{}
	}
	l, c := f.Lines.LineCol(sp.Start)
	el, ec := f.Lines.LineCol(sp.End)
	return sim.SrcRef{Path: f.Path, Start: sp.Start, End: sp.End, Line: l,
		Col: c, EndLine: el, EndCol: ec}
}

func (d *Design) declSrc(x *sema.Decl) sim.SrcRef {
	if x == nil {
		return sim.SrcRef{}
	}
	return srcOf(x.File, x.Span)
}

// instance elaborates in and everything below it.
func (d *Design) instance(in *hier.Instance) {
	if d.stopped {
		return
	}
	d.standIn(in)
	switch in.Kind {
	case hier.KindEntity:
		unit := in.Entity.Text
		if in.Arch != nil {
			unit += "(" + string(in.Arch.Name) + ")"
		}
		d.Model.Scopes = append(d.Model.Scopes, trace.Scope{
			Path: in.Path, Kind: trace.Instance,
			Unit: strings.ToLower(unit)})
		eu := in.Entity.Unit
		d.ports(in, false)
		d.declarations(in, in.Entity.Region, in.Path)
		d.body(in, eu.Body, eu.File, in.Path)
		if in.Arch != nil {
			d.declarations(in, in.Arch.Region, in.Path)
			d.body(in, in.Arch.Body, in.Arch.File, in.Path)
		}
		for _, v := range in.Vunits {
			d.vunit(in, v)
		}
	case hier.KindUnbound:
		if in.Stub != nil {
			d.parent[in.Stub] = d.parent[in]
			d.ports(in.Stub, true)
		}
	case hier.KindBlock:
		d.Model.Scopes = append(d.Model.Scopes, trace.Scope{
			Path: in.Path, Kind: trace.Block})
		d.ports(in, false)
		d.declarations(in, in.Stmt.Region, in.Path)
		d.body(in, in.Stmt.Body, d.fileOf(in), in.Path)
	case hier.KindGenerate:
		kind := trace.ForGenerate
		switch in.Stmt.Kind {
		case sema.StmtIfGenerate:
			kind = trace.IfGenerate
		case sema.StmtCaseGenerate:
			kind = trace.CaseGenerate
		}
		d.Model.Scopes = append(d.Model.Scopes, trace.Scope{
			Path: in.Path, Kind: kind})
		if in.Alt != nil {
			d.declarations(in, in.Alt.Region, in.Path)
			d.body(in, in.Alt.Body, d.fileOf(in), in.Path)
		} else {
			d.declarations(in, in.Stmt.Region, in.Path)
			d.body(in, in.Stmt.Body, d.fileOf(in), in.Path)
		}
	}
}

// vunit elaborates the PSL verification unit v bound to the entity
// instance in (#66): its items belong to in's design entity (IEEE 1850
// 7.2, LRM 7.3.4), so its directives and processes run in in and read
// in's signals. They are named under vunitPath (a block scope in the
// trace): tb.dut.v@work.a1, unlabeled ones _p0, _p1 within v.
// A unit sema analyzed against another design entity (one unbound unit
// bound to two), a structural statement in v and an inherit of other
// units stop the run with unsupported/construct.
func (d *Design) vunit(in *hier.Instance, v *sema.Unit) {
	if d.stopped || v.Decl == nil {
		return
	}
	stop := func(n cst.Node, what string) {
		d.unsupported(srcOf(v.File, n.Span()), what)
		d.stopped = true
	}
	if !v.Binds(in.Entity.Unit, in.Arch) {
		stop(v.Decl.Node, cVunitTwice)
		return
	}
	for c := range v.Lib.Nodes() {
		if c.Kind() == cst.KindPSLInheritSpec {
			stop(c, cVunitInherit)
			return
		}
	}
	for _, s := range v.Body {
		if s.Kind != sema.StmtOther && s.Kind != sema.StmtProcess {
			stop(s.Node, cVunitStructure)
			return
		}
	}
	path := vunitPath(in, v)
	d.Model.Scopes = append(d.Model.Scopes, trace.Scope{Path: path,
		Kind: trace.Block})
	d.declarations(in, v.Region, path)
	d.body(in, v.Body, v.File, path)
}

// vunitPath is the path of the scope of the PSL verification unit v
// bound to the instance in: in's path, then v's name and library
// joined by @ (tb.dut.v@work). No label of in's design entity and no
// other unit bound to in has that name, as no VHDL identifier holds @
// outside an extended identifier's backslashes.
func vunitPath(in *hier.Instance, v *sema.Unit) string {
	return in.Path + "." + string(v.Name) + "@" + string(v.Library)
}

// The PSL verification unit constructs the simulator does not run.
const (
	cVunitTwice = "a PSL verification unit bound to more than one " +
		"design entity"
	cVunitInherit   = "inherit in a PSL verification unit"
	cVunitStructure = "instances, blocks and generate statements in a " +
		"PSL verification unit"
)

// fileOf returns the source file of a block or generate instance.
func (d *Design) fileOf(in *hier.Instance) *sema.File {
	for p := in; p != nil; p = d.parent[p] {
		if p.Kind == hier.KindEntity {
			if p.Arch != nil {
				return p.Arch.File
			}
			return p.Entity.File
		}
	}
	return nil
}

// body elaborates the concurrent statements ss of in: processes in
// order, named under prefix, and the child instances each structural
// statement created.
func (d *Design) body(in *hier.Instance, ss []*sema.Stmt, f *sema.File,
	prefix string,
) {
	unlabeled := in.FirstUnlabeled(ss)
	for _, s := range ss {
		if d.stopped {
			return
		}
		switch {
		case pslDecl(s.Node):
			// A `-- psl` declaration in the statement part
			// (psl.comments) declares, it does not run: no process and
			// no _pN number, as NVC numbers them.
		case s.Kind == sema.StmtProcess, s.Kind == sema.StmtOther:
			var name string
			if s.Label != nil {
				name = string(s.Label.Name)
			} else {
				// GHDL-style names for unlabeled statements: _p0, _p1
				// in statement order within the region.
				name = "_p" + strconv.Itoa(unlabeled)
				unlabeled++
			}
			d.process(in, s, f, prefix+"."+name)
		default:
			if s.Label == nil {
				unlabeled++
			}
			for _, c := range in.Children {
				if c.Stmt == s {
					d.parent[c] = in
					d.instance(c)
				}
			}
		}
	}
}

// pslDecl reports whether n is a PSL default clock, property, sequence
// or endpoint declaration.
func pslDecl(n cst.Node) bool {
	switch n.Kind() {
	case cst.KindPSLDefaultClock, cst.KindPSLPropertyDecl,
		cst.KindPSLSequenceDecl, cst.KindPSLEndpointDecl:
		return true
	}
	return false
}

func (d *Design) process(in *hier.Instance, s *sema.Stmt, f *sema.File,
	path string,
) {
	p := sim.Process{Path: path, Src: srcOf(f, s.Node.Span()),
		Postponed: !s.Node.Token(token.KwPostponed, 0).IsZero(),
		Modeled:   d.standIn(in)}
	ev := in.Evaluator()
	names := d.drives[s]
	if s.Kind == sema.StmtOther && !isCall(s.Node) {
		names = nil // the interpreter adds the targets it assigns
	}
	for _, t := range names {
		if tg, ok := d.staticTarget(in, t, ev); ok &&
			!slices.Contains(p.Drivers, tg) {
			p.Drivers = append(p.Drivers, tg)
		}
	}
	idx := len(d.Model.Processes)
	d.Model.Processes = append(d.Model.Processes, p)
	d.Procs = append(d.Procs, &Proc{Index: idx, Path: path, Inst: in,
		Stmt: s, Ev: ev, File: f})
}

// isCall reports whether the concurrent statement n calls a procedure.
func isCall(n cst.Node) bool {
	return n.Kind() == cst.KindConcurrentProcedureCallStmt ||
		n.Kind() == cst.KindComponentInstantiationStmt
}

// declarations declares the signals of region r in instance in, named
// under prefix.
func (d *Design) declarations(in *hier.Instance, r *sema.Region,
	prefix string,
) {
	if r == nil {
		return
	}
	for _, x := range r.Decls {
		if d.stopped {
			return
		}
		if x.Kind != sema.DeclSignal {
			continue
		}
		t, init, ok := d.layout(in, x, nil)
		if !ok {
			continue
		}
		sig := sim.Signal{Path: prefix + "." + string(x.Name), Type: t,
			Init: init, Dir: trace.Internal, Src: d.declSrc(x)}
		d.resolution(&sig, x.Type)
		d.add(in, x, sig)
	}
}

func (d *Design) add(in *hier.Instance, x *sema.Decl, s sim.Signal,
) sim.SigID {
	s.Hidden = in.Kind == hier.KindComponent
	id := d.Model.AddSignal(s)
	d.sigs[sigKey{in, x}] = id
	if !s.Hidden {
		d.byPath[strings.ToLower(s.Path)] = id
	}
	d.resolvedValues(id)
	return id
}

// layout evaluates the subtype and initial value of the object x in
// instance in. shape, if valid, constrains an unconstrained port.
func (d *Design) layout(in *hier.Instance, x *sema.Decl,
	shape *eval.Value,
) (*eval.Type, eval.Value, bool) {
	ev := in.Evaluator()
	src := d.declSrc(x)
	t, err := ev.Layout(x.Type)
	if d.charge(ev.Used(), src) {
		return nil, eval.Value{}, false
	}
	if err != nil {
		d.runtime(src, in.Path, fmt.Errorf("the subtype of %s: %w",
			x.Text, err))
		return nil, eval.Value{}, false
	}
	if !t.Constrained() && shape != nil && len(shape.B) > 0 {
		t = t.ArraySubtype(shape.B...)
	}
	var v eval.Value
	if x.Value != nil {
		vev := hier.Named(ev, in, x.Value) // 'PATH_NAME and co.
		v, err = vev.Value(x.Value)
		if d.charge(vev.Used(), src) {
			return nil, eval.Value{}, false
		}
		if _, no := sema.UnsupportedWhat(err); no && d.consts != nil {
			v, err = d.initial(in, x)
		}
		if err == nil && d.infers(x, shape) {
			// VHDL-2019 inferred constraints (LRM 6.4.2.1): the
			// value supplies the open index ranges.
			t = eval.InferSubtype(t, v)
		}
		if err == nil {
			v, err = eval.Check(v, t)
		}
	} else {
		v, err = eval.Default(d.Budget, t)
		if d.Budget.Exhausted() {
			d.charge(0, src)
			return nil, eval.Value{}, false
		}
	}
	if err != nil {
		if shape != nil && !t.Constrained() {
			return t, *shape, true
		}
		if what, ok := notStatic(err); ok && x.Value == nil &&
			t.Constrained() {
			// Only the element type is open: the shape of the
			// actual could constrain it (a GoHard gap).
			d.unsupported(src, "elaborating "+x.Text+" with "+what)
			return nil, eval.Value{}, false
		}
		d.runtime(src, in.Path, fmt.Errorf("the initial value of %s: %w",
			x.Text, err))
		return nil, eval.Value{}, false
	}
	return t, v, true
}

// infers reports whether the signal or port x takes the open
// constraints of its subtype from its initial value (VHDL-2019
// inferred constraints): a signal always (sema rejects an
// unconstrained signal before 2019), a port only under 2019 and only
// when no actual gives it a shape.
func (d *Design) infers(x *sema.Decl, shape *eval.Value) bool {
	if x.Kind == sema.DeclSignal {
		return true
	}
	return shape == nil && d.r != nil && d.r.Standard >= token.Std2019
}
