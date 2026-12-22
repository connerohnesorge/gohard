package elab

// state.go writes the state of a process and of the world the
// processes share in a canonical form (sim.StateAppender, #74): what
// machine.clone and world.fork copy. Handles are written as their
// numbers, which are given out in allocation order, and objects by
// where they are declared, so two sessions of one design that are at
// the same point give the same bytes.

import (
	"cmp"
	bin "encoding/binary"
	"maps"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/sim"
)

type stateEnc struct{ b []byte }

func (e *stateEnc) i(vs ...int64) {
	for _, v := range vs {
		e.b = bin.AppendVarint(e.b, v)
	}
}

func (e *stateEnc) t(vs ...bool) {
	for _, v := range vs {
		n := byte(0)
		if v {
			n = 1
		}
		e.b = append(e.b, n)
	}
}

func (e *stateEnc) s(v string) {
	e.i(int64(len(v)))
	e.b = append(e.b, v...)
}

func (e *stateEnc) v(v eval.Value) { e.b = v.AppendState(e.b) }

func (e *stateEnc) decl(d *sema.Decl) {
	if d == nil {
		e.i(-1)
		return
	}
	e.i(declUnit(d), int64(d.Span.Start))
	e.s(d.Text)
}

func declUnit(d *sema.Decl) int64 {
	if d.Unit == nil {
		return -2
	}
	return int64(d.Unit.Index)
}

func (e *stateEnc) slot(s slot) {
	e.v(s.v)
	if s.t != nil {
		e.s(s.t.Name)
	}
	if s.sig != nil {
		e.i(int64(s.sig.t.Sig), int64(s.sig.t.First), int64(s.sig.t.N))
	}
}

func (e *stateEnc) slots(m map[*sema.Decl]slot) {
	e.i(int64(len(m)))
	for _, d := range slices.SortedFunc(maps.Keys(m), compareDecl) {
		e.decl(d)
		e.slot(m[d])
	}
}

// node writes which statement n is.
func (e *stateEnc) node(n *node) {
	if n == nil {
		e.i(-1)
		return
	}
	e.i(int64(n.src.Start), int64(n.src.End))
	e.s(n.src.Path)
}

func (e *stateEnc) place(p place) {
	e.i(int64(p.kind), int64(p.frame), p.obj)
	if p.in != nil {
		e.s(p.in.Path)
	}
	e.decl(p.d)
	e.t(p.alias)
	for _, s := range p.path {
		e.t(s.slice)
		e.i(s.off, s.n, s.r.Left, s.r.Right, int64(s.r.Dir))
	}
}

// AppendState implements sim.StateAppender.
func (c *code) AppendState(b []byte) []byte {
	m := c.m
	e := &stateEnc{b: b}
	e.t(m.started, m.dead, m.lastReturned)
	e.i(int64(m.sync), int64(len(m.frames)))
	e.v(m.lastRet)
	for i := range m.frames {
		f := &m.frames[i]
		e.decl(f.sub)
		e.slots(f.vars)
		e.i(f.obj, int64(len(f.conts)))
		for _, c := range f.conts {
			if len(c.ss) > 0 {
				e.node(c.ss[0])
			}
			e.node(c.loop)
			e.i(int64(c.i), c.k, c.r.Left, c.r.Right, int64(c.r.Dir))
		}
		e.t(f.fn, f.returned)
		e.v(f.ret)
		e.i(int64(len(f.outs)))
		for _, o := range f.outs {
			e.decl(o.formal)
			e.place(o.dst)
		}
	}
	e.t(m.wait != nil)
	if w := m.wait; w != nil {
		e.i(int64(len(w.parts)))
		for _, p := range w.parts {
			e.i(int64(p.Sig), int64(p.First), int64(p.N))
		}
		e.t(w.cond != nil)
	}
	if m.first() {
		m.w.appendState(e)
	}
	return e.b
}

// first reports whether m is the first process of its world, which
// speaks for it.
func (m *machine) first() bool {
	for _, o := range m.w.gc.machines {
		if o != nil {
			return o == m
		}
	}
	return false
}

func (w *world) appendState(e *stateEnc) {
	e.t(w.eager, w.gc.reported)
	e.s(w.cwd)
	e.i(w.next, w.gc.since, w.gc.last, w.gc.peak, w.gc.collections)
	e.i(int64(len(w.shared)))
	for _, k := range slices.SortedFunc(maps.Keys(w.shared),
		compareShared) {
		if k.in != nil {
			e.s(k.in.Path)
		}
		e.decl(k.d)
		e.slot(w.shared[k])
	}
	e.i(int64(len(w.heap)))
	for _, h := range slices.Sorted(maps.Keys(w.heap)) {
		e.i(h)
		e.v(w.heap[h])
	}
	e.i(int64(len(w.objs)))
	for _, h := range slices.Sorted(maps.Keys(w.objs)) {
		e.i(h)
		e.slots(w.objs[h].vars)
	}
	e.i(int64(len(w.files)))
	for _, h := range slices.Sorted(maps.Keys(w.files)) {
		f := w.files[h]
		e.i(h, f.mode, int64(f.std), int64(f.pos))
		e.t(f.open)
		e.s(f.name)
		e.s(string(f.data))
	}
	e.i(int64(len(w.disk)))
	for _, p := range slices.Sorted(maps.Keys(w.disk)) {
		e.s(p)
		e.s(string(w.disk[p]))
	}
	w.mirrors.appendState(e)
}

// appendState numbers the mirror nodes in the order of the handles
// that show them, then of the links that lead to them.
func (s *mirrorState) appendState(e *stateEnc) {
	ids := map[*mnode]int64{}
	id := func(n *mnode) {
		if _, ok := ids[n]; ok {
			return
		}
		ids[n] = int64(len(ids))
		e.t(n.sub, n.deref != nil)
		e.i(int64(n.class), n.fmode)
		e.v(n.v)
		if n.deref != nil {
			e.v(*n.deref)
		}
		if n.et != nil {
			e.s(n.et.Name)
		}
		e.s(n.fname)
	}
	e.i(int64(len(s.objs)), int64(len(s.faces)), int64(len(s.links)))
	for _, h := range slices.Sorted(maps.Keys(s.objs)) {
		f := s.objs[h]
		id(f.n)
		e.i(h, ids[f.n])
		e.t(f.generic)
	}
	done := map[mlink]bool{}
	for more := true; more; {
		more = false
		// The links of nodes with no number yet come in any order and
		// are left out.
		ls := slices.SortedFunc(maps.Keys(s.links),
			func(a, b mlink) int {
				return cmp.Or(cmp.Compare(ids[a.n], ids[b.n]),
					cmp.Compare(a.what, b.what), cmp.Compare(a.i, b.i))
			})
		ls = slices.DeleteFunc(ls, func(l mlink) bool {
			_, ok := ids[l.n]
			return !ok || done[l]
		})
		for _, l := range ls {
			done[l], more = true, true
			id(s.links[l])
			e.i(ids[l.n], int64(l.what), l.i, ids[s.links[l]])
		}
	}
	type face struct{ node, generic, handle int64 }
	var fs []face
	for k, v := range s.faces {
		n, ok := ids[k.n]
		if !ok {
			n = -1
		}
		g := int64(0)
		if k.generic {
			g = 1
		}
		fs = append(fs, face{n, g, v.I})
	}
	slices.SortFunc(fs, func(a, b face) int {
		return cmp.Or(cmp.Compare(a.node, b.node),
			cmp.Compare(a.generic, b.generic),
			cmp.Compare(a.handle, b.handle))
	})
	for _, f := range fs {
		e.i(f.node, f.generic, f.handle)
	}
}

// The sizes CloneSize counts with (sim.Kernel.CloneSize): a map entry
// of a slot, a frame, a cursor and a machine, with the map's own room.
const (
	sizeSlotEntry = 160
	sizeFrame     = 320
	sizeCont      = 80
	sizeMachine   = 400
	sizeFile      = 160
	sizeMirror    = 200
)

// CloneSize implements sim.Sizer. The elements of a composite value
// are shared by the copies until one assigns the object, so a
// variable counts its elements too: the most a checkpoint can come to
// hold alone.
func (c *code) CloneSize() int64 {
	m := c.m
	n := int64(sizeMachine)
	value := func(v eval.Value) {
		n += sizeSlotEntry + (v.Count()-1)*sim.SizeValue
	}
	slots := func(vs map[*sema.Decl]slot) {
		for _, d := range slices.SortedFunc(maps.Keys(vs), compareDecl) {
			value(vs[d].v)
		}
	}
	for i := range m.frames {
		f := &m.frames[i]
		n += sizeFrame + int64(len(f.conts))*sizeCont
		slots(f.vars)
	}
	if !m.first() {
		return n
	}
	w := m.w
	for _, k := range slices.SortedFunc(maps.Keys(w.shared),
		compareShared) {
		value(w.shared[k].v)
	}
	for _, h := range slices.Sorted(maps.Keys(w.heap)) {
		value(w.heap[h])
	}
	for _, h := range slices.Sorted(maps.Keys(w.objs)) {
		n += sizeFrame
		slots(w.objs[h].vars)
	}
	for _, f := range w.files {
		n += sizeFile + int64(len(f.data))
	}
	ms := &w.mirrors
	return n + int64(len(w.disk))*sizeFile +
		int64(len(ms.objs)+len(ms.faces)+len(ms.links))*sizeMirror
}

var (
	_ sim.StateAppender = (*code)(nil)
	_ sim.Sizer         = (*code)(nil)
)
