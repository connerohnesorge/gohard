package sim

import (
	"encoding/binary"

	"github.com/connerohnesorge/gohard/v2/internal/eval"
)

// state.go is what the debugger (#74) reads of a kernel between
// cycles: its cycle count, the size of a Clone, a canonical encoding
// of its state, and a view of its signals.

// StateAppender is implemented by Code that can write its state (the
// variables, the call stack, the objects it shares with other
// processes) in a canonical form: equal states give equal bytes, in
// any session of the same design. What processes share, one of them
// writes.
type StateAppender interface {
	AppendState(b []byte) []byte
}

// Sizer is implemented by Code that can count the bytes its Clone
// copies; what processes share, one of them counts.
type Sizer interface {
	CloneSize() int64
}

// Cycles is the number of cycles Run has executed, the
// initialization, which is the first, and the last, which finds
// nothing to do, included. It is the debugger's position in a run.
func (k *Kernel) Cycles() int64 { return k.run }

// LastRun is the cycle (Cycles) process p last ran in, 0 when it never
// ran.
func (k *Kernel) LastRun(p int) int64 {
	if p < 0 || p >= len(k.procs) {
		return 0
	}
	return k.procs[p].lastRun
}

// ProcessCode is the code of process p.
func (k *Kernel) ProcessCode(p int) Code { return k.procs[p].code }

// View returns a Ctx to read the kernel's signals through between
// cycles. Nothing may be assigned, forced or reported through it.
func (k *Kernel) View() *Ctx { return &k.ctx }

// SetSteps sets the evaluation steps used so far. The evaluator's
// caches belong to the design, which a Clone shares: computing a
// layout or a constant for the first time costs steps that a clone
// running the same cycle again does not pay. The debugger sets the
// count the first run had, so a replay ends each cycle in the state
// the first run ended it in.
func (k *Kernel) SetSteps(n int64) {
	b := eval.NewBudget(k.budget.Limit())
	b.SetObserver(k.budget.Observer())
	_ = b.Step(n)
	*k.budget = *b
}

// SetSite names the place the running process executes: the
// assignments, forces and releases it makes until the next SetSite or
// the end of its Resume carry n, and Options.Cause is told it when the
// value takes effect. It changes nothing else; AppendState leaves it
// out.
func (c *Ctx) SetSite(n int64) { c.k.site = n }

// The sizes, in bytes on a 64-bit machine, CloneSize counts with.
// They are constants, not unsafe.Sizeof, so the checkpoints a session
// keeps do not depend on the machine (P1); TestSizes checks them.
const (
	sizeNet     = 280
	sizeDriver  = 120
	sizeTxn     = 96
	sizeWaiter  = 16
	sizeSig     = 240
	sizeProc    = 104
	sizeItem    = 32
	sizeForce   = 264
	sizeForceOp = 96
	sizeDiag    = 112
	sizeTrace   = 104
	// SizeValue is the size of an eval.Value.
	SizeValue = 72
)

// CloneSize is an estimate of the bytes a Clone of k allocates: the
// lengths of what it copies times fixed sizes, so it is a function of
// the state alone (P7).
func (k *Kernel) CloneSize() int64 {
	n := int64(len(k.nets))*sizeNet + int64(len(k.drivers))*sizeDriver +
		int64(len(k.sigs))*sizeSig + int64(len(k.procs))*sizeProc +
		int64(len(k.queue))*sizeItem + int64(len(k.forced))*sizeForce +
		int64(len(k.forces))*sizeForceOp +
		int64(len(k.diags))*sizeDiag +
		int64(len(k.traceSigs))*sizeTrace +
		4*int64(len(k.post)+len(k.multi)+len(k.traceSigs))
	for i := range k.nets {
		n += int64(len(k.nets[i].waiters)) * sizeWaiter
	}
	for i := range k.drivers {
		n += int64(len(k.drivers[i].wave)) * sizeTxn
	}
	for i := range k.procs {
		n += 4 * int64(len(k.procs[i].wait.On))
		if s, ok := k.procs[i].code.(Sizer); ok {
			n += s.CloneSize()
		}
	}
	return n
}

// enc appends canonical fields.
type enc struct{ b []byte }

func (e *enc) u(vs ...uint64) {
	for _, v := range vs {
		e.b = binary.AppendUvarint(e.b, v)
	}
}

func (e *enc) i(vs ...int64) {
	for _, v := range vs {
		e.b = binary.AppendVarint(e.b, v)
	}
}

func (e *enc) t(vs ...bool) {
	for _, v := range vs {
		n := byte(0)
		if v {
			n = 1
		}
		e.b = append(e.b, n)
	}
}

func (e *enc) s(v string) {
	e.u(uint64(len(v)))
	e.b = append(e.b, v...)
}

func (e *enc) v(v eval.Value) { e.b = v.AppendState(e.b) }

func (e *enc) list(vs []int32) {
	e.u(uint64(len(vs)))
	for _, v := range vs {
		e.i(int64(v))
	}
}

// AppendState appends the complete state of k in a canonical form:
// two kernels of the same model and options with equal bytes continue
// identically. It holds every field Clone copies but the caches of
// signal values, the declarations of the trace, the sites of SetSite
// and the scheduling state of a cycle in progress that its position in
// the run determines. TestStateFields fails for a field that is in
// neither list.
func (k *Kernel) AppendState(b []byte) []byte {
	e := &enc{b: b}
	e.u(uint64(k.now), uint64(k.delta), k.cyc, k.stepNo, k.seq)
	e.i(k.run, int64(k.status), int64(k.current))
	e.t(k.inited)
	if k.err != nil {
		e.s(k.err.Error())
	} else {
		e.s("")
	}
	e.u(uint64(len(k.nets)))
	for i := range k.nets {
		n := &k.nets[i]
		e.v(n.cur)
		e.v(n.last)
		e.i(n.lastEvent, n.lastActive, int64(n.actProc),
			int64(n.forced), int64(n.compactAt))
		e.u(n.eventCyc, n.activeCyc, uint64(len(n.waiters)))
		for _, w := range n.waiters {
			e.i(int64(w.proc))
			e.u(w.gen)
		}
		e.list(n.drivers)
	}
	e.u(uint64(len(k.drivers)))
	for i := range k.drivers {
		d := &k.drivers[i]
		e.i(int64(d.proc), int64(d.net))
		e.v(d.cur)
		e.t(d.null)
		e.u(uint64(len(d.wave)))
		for _, x := range d.wave {
			e.u(uint64(x.at))
			e.v(x.v)
			e.t(x.null)
		}
	}
	for i := range k.sigs {
		s := &k.sigs[i]
		e.u(s.eventCyc, s.activeCyc, s.stepNo)
		e.v(s.stepStart)
		e.i(int64(s.stepEvents))
		e.t(s.glitched)
	}
	k.appendQueues(e)
	e.i(int64(k.stopReq), k.stopCode, k.budget.Used(),
		int64(k.readSev))
	e.u(uint64(len(k.diags)))
	for _, d := range k.diags {
		e.s(string(d.Code))
		e.s(d.Message)
		e.s(d.Path)
		e.i(int64(d.Line), int64(d.Col), int64(d.Severity))
	}
	for i := range nSeverity {
		e.u(k.asserts[i])
		e.t(k.assertOff[i])
		e.s(k.formats[i])
	}
	e.u(k.psl.epoch)
	e.t(k.psl.failed, k.psl.coverAssert)
	e.i(int64(k.psl.covers), int64(k.psl.asserts))
	for i := range k.procs {
		p := &k.procs[i]
		e.u(p.gen, p.readyCyc)
		e.t(p.waiting, p.done, p.postReady, p.wait.Until, p.wait.HasFor)
		e.i(p.wait.For, p.lastRun)
		e.u(uint64(len(p.wait.On)))
		for _, s := range p.wait.On {
			e.i(int64(s))
		}
		if a, ok := p.code.(StateAppender); ok {
			e.b = a.AppendState(e.b)
		}
	}
	return e.b
}

func (k *Kernel) appendQueues(e *enc) {
	e.i(int64(k.compactAt))
	e.u(uint64(len(k.queue)))
	for _, q := range k.queue {
		e.u(uint64(q.at), q.seq, q.gen)
		e.i(int64(q.drv), int64(q.proc))
	}
	e.u(uint64(len(k.forces)))
	for _, f := range k.forces {
		e.i(int64(f.net))
		e.t(f.release, f.out)
		e.v(f.v)
	}
	e.u(uint64(len(k.forced)))
	for i := range k.forced {
		f := &k.forced[i]
		e.t(f.forced, f.oforced)
		e.v(f.force)
		e.v(f.oforce)
		e.v(f.init)
		e.u(f.at)
		e.i(int64(f.over))
		e.t(f.deposit)
	}
	e.list(k.post)
	e.list(k.multi)
}
