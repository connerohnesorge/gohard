package simrun

import (
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/coverage"
	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/elab"
	"github.com/connerohnesorge/gohard/v3/internal/elab/psl"
	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/eval"
	"github.com/connerohnesorge/gohard/v3/internal/sim"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// Running is one run in progress: Start elaborates, each Step runs a
// bounded number of kernel cycles, Outcome collects the result. Run is
// the same steps in a loop, so gohard check --sim, gohard lsp sim and
// the editor's sliced runs share one code path (#35).
type Running struct {
	out Outcome
	d   *elab.Design
	k   *sim.Kernel
	rec *trace.Recorder // nil when stream is set
	// stream is Options.Stream.
	stream *trace.StreamWriter
	// door is the file door of the design, files what this run has in
	// it while another run owns the door (own).
	door  *door
	files *env.Overlay
	cov   *coverage.Collector
	real  bool
	done  bool
	// forces are the forces still to come, decls the design that names
	// their signals.
	forces []Force
	decls  *decls
}

// door is the overlay the interpreter's file door is, which the runs
// resumed from checkpoints of one design share: it holds the files of
// owner.
type door struct {
	ov    *env.Overlay
	owner *Running
}

// own puts r's files into the door.
func (r *Running) own() {
	d := r.door
	if d == nil || d.owner == r {
		return
	}
	if o := d.owner; o != nil {
		f := *d.ov
		o.files = &f
	}
	*d.ov, d.owner, r.files = *r.files, r, nil
}

// overlay is what r's design wrote so far.
func (r *Running) overlay() *env.Overlay {
	if r.door.owner == r {
		return r.door.ov
	}
	return r.files
}

// Start elaborates o.Testbench and prepares the kernel. When
// elaboration fails the run is already done.
func Start(o Options) *Running {
	r := &Running{out: Outcome{Testbench: strings.ToLower(o.Testbench),
		Seed: o.Seed}}
	out := &r.out
	// Every run gets an overlay of its own: a race re-run or a rebuilt
	// editor run never sees, or returns, another run's writes.
	ov := env.NewOverlay(o.Env.FS, o.Env.Root)
	r.door = &door{ov: ov, owner: r}
	r.real = o.Env.Real
	io := interpOptions(o, ov)
	code := o.Code
	if code == nil && DefaultCode != nil {
		code = elab.Interpreter(io)
	}
	// Without an interpreter the design is still elaborated, so
	// elaboration errors (and elaboration-time evaluation over
	// simulation.step_budget) are reported; the run itself is then
	// cli/not-implemented, a tool error, never a pass.
	// PSL directives run in the PSL runner, the rest in code.
	elabCode := psl.Wrap(code)
	b := eval.NewBudget(o.Sim.StepBudget)
	d, ds := elab.Elaborate(o.Result, elab.Options{Top: o.Testbench,
		Budget: b, Code: elabCode, Env: io.Env, Generics: o.Generics})
	out.Diagnostics = append(out.Diagnostics, ds...)
	r.done = true
	if d == nil || len(ds) > 0 && failed(ds) {
		out.Status = sim.Failed
		if exceeded(ds) {
			out.Status = sim.Exceeded
		}
		return r
	}
	if code == nil {
		out.Status = sim.Failed
		out.Diagnostics = append(out.Diagnostics, diag.New(
			diag.CLINotImplemented, "check --sim"))
		return r
	}
	if len(d.Missing) > 0 {
		out.Status = sim.Failed
		dg := diag.New(diag.UnsupportedConstruct, "process "+
			d.Missing[0]+" (no interpreter code)")
		for _, p := range d.Model.Processes {
			if p.Path == d.Missing[0] && p.Src.Path != "" {
				dg = dg.At(p.Src.Path, p.Src.Line, p.Src.Col)
				break
			}
		}
		out.Diagnostics = append(out.Diagnostics, dg)
		return r
	}
	source, inputs := trace.Sim, []trace.Input(nil)
	if o.Replay != nil {
		plan, ds := o.Replay.Bind(d.Model)
		if len(ds) > 0 {
			out.Status = sim.Failed
			out.Diagnostics = append(out.Diagnostics, ds...)
			return r
		}
		out.Replay = plan
		source, inputs = trace.Replay, o.Replay.Inputs()
		if o.Replay.ToEnd {
			o.Sim.StopLevel = "failure"
		}
	}
	var w trace.Writer
	if r.stream = o.Stream; r.stream != nil {
		w = r.stream
	} else {
		r.rec = trace.NewRecorder(o.Sim.DumpScope)
		w = r.rec
	}
	if o.Tap != nil {
		w = o.Tap(w)
	}
	if len(o.Forces) > 0 {
		r.forces, r.decls = o.Forces, &decls{Writer: w}
		w = r.decls
	}
	r.d = d
	out.Model = d.Model
	so := sim.Options{Seed: o.Seed,
		Order: Order(o.Seed), TimeBudget: sim.Time(o.Sim.TimeBudget),
		DeltaBudget: o.Sim.DeltaBudget, Budget: b,
		StopLevel: StopLevel(o.Sim.StopLevel), Writer: w,
		NonReproducible: r.real, Source: source, Inputs: inputs,
		Cause:    o.Cause,
		Uncached: o.Coverage}
	if o.Coverage {
		// Installed after elaboration: coverage counts what the run
		// executes from the kernel's initialization on.
		r.cov = coverage.New(o.Result, d)
		d.SetStmtHook(r.cov)
		if r.stream != nil {
			so.Writer = &coverTap{Writer: w, cov: r.cov}
		}
	} else if o.Hook != nil {
		so.Uncached = true
		d.SetStmtHook(o.Hook)
	}
	if o.Orders != nil {
		so.Observe = o.Orders.Observe
	}
	k, err := sim.New(d.Model, so)
	if err != nil {
		out.Status = sim.Failed
		out.Diagnostics = append(out.Diagnostics, diag.New(
			diag.SimRuntimeError, err.Error(), d.Model.Testbench,
			"0 fs"))
		return r
	}
	r.k, r.done = k, false
	return r
}

// Done reports whether the run ended.
func (r *Running) Done() bool { return r.done }

// Now is the simulated time reached (0 before the kernel runs).
func (r *Running) Now() sim.Time {
	if r.k == nil {
		return 0
	}
	return r.k.Now()
}

// Step runs at most cycles kernel cycles and reports whether the run
// ended.
func (r *Running) Step(cycles int) bool {
	if r.done {
		return true
	}
	r.own()
	for ; len(r.forces) > 0 && cycles > 0 && !r.done; cycles-- {
		r.force()
		if r.k.Run(1).Done() {
			r.end()
		}
	}
	if r.done || cycles == 0 {
		return r.done
	}
	if st := r.k.Run(cycles); st.Done() {
		r.end()
	}
	return r.done
}

// Cancel stops the run between slices; the trace ends at the current
// time.
func (r *Running) Cancel() {
	if r.done {
		return
	}
	r.own()
	r.k.Cancel()
	r.end()
}

func (r *Running) end() {
	r.done = true
	r.out.Status = r.k.Status()
	r.out.Diagnostics = append(r.out.Diagnostics, r.k.Diagnostics()...)
	r.out.Asserts = r.k.Asserts()
	r.out.Unforced = len(r.forces)
	ov := r.overlay()
	r.out.Files, r.out.Dirs = ov.Files(), ov.Dirs()
	r.out.Inputs, r.out.Listings = ov.Inputs(), ov.Listings()
	if r.rec == nil && r.stream == nil {
		return // resumed from a checkpoint: no trace
	}
	if r.stream != nil {
		if _, err := r.stream.Root(); err == nil {
			r.out.Recorded, r.out.End = true, r.stream.Header().End
			r.out.Chunks = r.stream.Chunks()
		}
	} else if t, err := r.rec.Trace(); err == nil {
		r.out.Recorded, r.out.End, r.out.Trace = true, t.Header.End, t
	}
	if r.cov != nil {
		rep := r.cov.Report(r.out.Trace)
		r.out.Coverage, r.out.unmatched = &rep, r.cov.Unmatched()
	}
}

// coverTap counts the cover hits of a run that keeps no events in
// memory.
type coverTap struct {
	trace.Writer
	procs []trace.Process
	cov   *coverage.Collector
}

func (t *coverTap) Begin(h trace.Header, d trace.Design) error {
	t.procs = d.Processes
	return t.Writer.Begin(h, d)
}

func (t *coverTap) Event(e trace.Event) error {
	err := t.Writer.Event(e)
	if err == nil && e.Kind == trace.CoverHit && e.Process > 0 {
		t.cov.Cover(t.procs[e.Process-1].Path)
	}
	return err
}

// Asserts are the assertion violations counted so far.
func (r *Running) Asserts() sim.Asserts {
	if r.k == nil {
		return sim.Asserts{}
	}
	return r.k.Asserts()
}

// Outcome is the finished run; call it once Done.
func (r *Running) Outcome() Outcome { return r.out }

// Design is the elaborated design; nil when elaboration failed.
func (r *Running) Design() *elab.Design { return r.d }

// Kernel is the run's kernel, to read it between steps (sim.View,
// elab.Inspect); nil when elaboration failed.
func (r *Running) Kernel() *sim.Kernel { return r.k }

// AppendState appends the state of the run in a canonical form: its
// kernel (sim.Kernel.AppendState) and the files it wrote and read.
func (r *Running) AppendState(b []byte) []byte {
	return r.overlay().AppendState(r.k.AppendState(b))
}

// Checkpoint is a run frozen in progress (#68, #74): Resume continues
// it from where it was frozen, as often as needed, and every resumed
// run goes on exactly as the run it was taken of. It holds a copy of
// the kernel, the process variables, heap and protected objects
// included, and of the files written so far, but not the trace. The
// runs resumed from the checkpoints of one run, and that run itself,
// share the elaborated design (its statement hook included); they may
// be stepped in turns.
type Checkpoint struct {
	r *Running // never stepped; files is its overlay
}

// Checkpoint freezes a copy of r between two steps; r goes on. A run
// that is done or records coverage cannot be frozen (nil).
func (r *Running) Checkpoint() *Checkpoint {
	if r.done || r.cov != nil {
		return nil
	}
	return &Checkpoint{r: r.fork()}
}

// fork is an independent copy of r that records no trace.
func (r *Running) fork() *Running {
	c := *r
	c.k = r.k.Clone()
	c.rec, c.stream = nil, nil
	c.out.Diagnostics = slices.Clone(r.out.Diagnostics)
	c.files = r.overlay().Clone()
	return &c
}

// Resume returns a run that continues from c. It records no trace: the
// run c was taken of records it.
func (c *Checkpoint) Resume() *Running { return c.r.fork() }

// Frozen is the frozen run, to read only: it must not be stepped.
func (c *Checkpoint) Frozen() *Running { return c.r }

// Size estimates the bytes c holds, a function of the state alone
// (sim.Kernel.CloneSize).
func (c *Checkpoint) Size() int64 {
	return c.r.k.CloneSize() + c.r.files.CloneSize()
}
