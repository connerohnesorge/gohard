package synth

import (
	"encoding/binary"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// This file is about arrays that stay arrays: an array of words that
// the design reads and writes one word at a time, at addresses that are
// signals, is a memory. Any other use of the array (wholeMemError) makes the
// module start over with the array as registers.

type memory struct {
	cell  rtl.CellID
	depth int
	width int
	elem  eval.Value
	reads map[string][]bit
}

// A memWrite is an assignment of parts of a word. en has a bit for each
// bit of the word.
type memWrite struct {
	obj, dom int
	addr     []bit
	data, en []bit
	cond     bit
	srcs     []rtl.Span
}

// wholeMemError is the error of a use of a memory object that is no read or
// write of a word.
type wholeMemError struct{ obj int }

func (wholeMemError) Error() string { return "a use of a whole memory" }

func errWholeMem(v eval.Value) error {
	if v.F != symMem || v.Kind() != eval.KindArray {
		return errOperands
	}
	return wholeMemError{int(v.I)}
}

// maxPorts bounds the write ports of a memory.
const maxPorts = 2

// memoryFor makes o a memory if its shape allows one.
func (m *lowering) memoryFor(o *object) {
	v := o.shape
	if v.Kind() != eval.KindArray || len(v.B) != 1 || len(v.E) < 2 ||
		m.registers[o.name] {
		return
	}
	el := v.E[0]
	w, err := widthOf(el)
	if err != nil || w == 0 || w > rtl.MaxWidth ||
		!composite(el) && len(v.E) < 1024 {
		return
	}
	mem := &memory{depth: len(v.E), width: w, elem: el,
		reads: map[string][]bit{}}
	c := rtl.Memory{Depth: mem.depth, Width: w}
	for i, e := range v.E {
		bs, err := m.vs.flat(e, el)
		if err != nil {
			return
		}
		if d := constOf(bs); !unknown(d) {
			c.InitFrom = rtl.InitDecl
			c.Init = append(c.Init, rtl.Word{Addr: i, Data: d})
		}
	}
	m.g.Srcs = m.declSpan(o)
	mem.cell = m.g.Memory(o.name, c)
	if m.d.o.Properties && !o.given {
		m.g.M.Cell(mem.cell).SetAttr(rtl.AttrImplied, "1")
	}
	m.g.Srcs = nil
	o.mem = mem
}

func unknown(c rtl.Const) bool {
	for i := range len(c) {
		if c[i] != 'x' {
			return false
		}
	}
	return true
}

func bitsKey(bs []bit) string {
	var k []byte
	for _, b := range bs {
		k = binary.AppendVarint(k, int64(b))
	}
	return string(k)
}

// readMem is a combinational read of word off.
func (p *proc) readMem(id int, off word) (eval.Value, error) {
	o := p.m.objs[id]
	mem := o.mem
	if allKnown(off.bits) {
		return eval.Value{}, wholeMemError{id}
	}
	k := bitsKey(off.bits)
	if o.shared && p.dom == 0 {
		return eval.Value{}, errShared
	}
	data, ok := mem.reads[k]
	if !ok {
		n := p.g.Net(o.name+"$rd", mem.width)
		data = netBits(n, mem.width)
		c := p.g.M.Cell(mem.cell).Mem
		c.Reads = append(c.Reads, rtl.ReadPort{Addr: p.g.sig(off.bits),
			Data: n, Srcs: slices.Clone(p.g.Srcs)})
		mem.reads[k] = data
	}
	if !o.signal {
		// A variable has its new value at once.
		var ws []memWrite
		for s := p.st; s != nil; s = s.up {
			for _, w := range slices.Backward(s.writes) {
				if w.obj == id {
					if w.dom != p.dom {
						return eval.Value{}, wholeMemError{id}
					}
					ws = append(ws, w)
				}
			}
		}
		for _, w := range slices.Backward(ws) {
			hit := p.g.and(w.cond, p.g.eq(p.sameLen(w.addr, off.bits)))
			next := slices.Clone(data)
			for i := 0; i < len(data); {
				j := i + 1
				for j < len(data) && w.en[j] == w.en[i] {
					j++
				}
				copy(next[i:j], p.g.muxv(p.g.and(hit, w.en[i]),
					w.data[i:j], data[i:j]))
				i = j
			}
			data = next
		}
	}
	return p.build(mem.elem, data)
}

// sameLen extends two addresses to one width.
func (p *proc) sameLen(a, b []bit) ([]bit, []bit) {
	n := max(len(a), len(b))
	return extend(a, n, false), extend(b, n, false)
}

func (p *proc) writeMem(pl place, v eval.Value) error {
	o := p.m.objs[pl.obj]
	if len(pl.path) == 0 || pl.path[0].slice || pl.path[0].static() ||
		p.dom == 0 {
		return wholeMemError{pl.obj}
	}
	mem := o.mem
	nv, err := p.setAt(holdAll(mem.elem), pl.path[1:], v)
	if err != nil {
		return err
	}
	b, err := p.bitsOf(nv, mem.elem)
	if err != nil {
		return err
	}
	for i := range b.oe {
		if b.oe[i] != b1 {
			return wholeMemError{pl.obj}
		}
	}
	p.st.writes = append(p.st.writes, memWrite{obj: pl.obj, dom: p.dom,
		addr: pl.path[0].at.bits, data: b.val, en: b.en, cond: b1,
		srcs: slices.Clone(p.g.Srcs)})
	return nil
}

// finishMems adds the write ports of a finished process.
func (p *proc) finishMems() error {
	var ports []memWrite
	for _, w := range p.st.writes {
		for i := range w.en {
			w.en[i] = p.g.and(w.cond, w.en[i])
		}
		i := len(ports) - 1
		for i >= 0 && ports[i].obj != w.obj {
			i--
		}
		if i >= 0 && ports[i].dom == w.dom {
			a, b := p.sameLen(ports[i].addr, w.addr)
			same := slices.Equal(a, b)
			if same || p.g.never(ports[i].cond, w.cond) {
				ports[i] = p.mergeWrites(ports[i], w, a, b, same)
				continue
			}
		}
		ports = append(ports, w)
	}
	for _, w := range ports {
		o := p.m.objs[w.obj]
		c := p.g.M.Cell(o.mem.cell).Mem
		d := p.m.domains[w.dom-1]
		c.Writes = append(c.Writes, rtl.WritePort{
			Addr: p.g.sig(w.addr), Data: p.g.sig(w.data),
			En: p.g.sig(w.en), Clock: p.g.sig([]bit{d.clk}),
			ClockNeg: d.neg, Srcs: w.srcs})
		if len(c.Writes) > maxPorts {
			return wholeMemError{w.obj}
		}
	}
	return nil
}

// mergeWrites is the port that does v after w: at one address, or v and
// w exclude each other.
func (p *proc) mergeWrites(w, v memWrite, a, b []bit, same bool,
) memWrite {
	out := w
	out.addr = a
	if !same {
		out.addr = p.g.muxv(v.cond, b, a)
	}
	out.en = make([]bit, len(w.en))
	out.data = make([]bit, len(w.en))
	for i := 0; i < len(w.en); {
		j := i + 1
		for j < len(w.en) && w.en[j] == w.en[i] && v.en[j] == v.en[i] {
			j++
		}
		e := p.g.or(w.en[i], v.en[i])
		sel := v.en[i]
		if w.en[i] == b0 {
			sel = b1
		}
		copy(out.data[i:j], p.g.muxv(sel, v.data[i:j], w.data[i:j]))
		for k := i; k < j; k++ {
			out.en[k] = e
		}
		i = j
	}
	out.cond = p.g.or(w.cond, v.cond)
	out.srcs = rtl.MergeSrcs(w.srcs, v.srcs)
	return out
}

// leafSet is what a state says about each bit of an object, least
// significant first.
type leafSet struct{ en, oe, val []bit }

// newLeafSet is a set of n unassigned bits.
func newLeafSet(n int) leafSet {
	return leafSet{en: make([]bit, n), oe: fill(b1, n),
		val: make([]bit, n)}
}

// bitsOf splits v, shaped like shape, into bits.
func (vs *values) bitsOf(v, shape eval.Value) (leafSet, error) {
	n, err := widthOf(shape)
	if err != nil {
		return leafSet{}, err
	}
	s := newLeafSet(n)
	_, err = vs.eachLeaf(v, shape, eval.Value{}, n,
		func(p part, lo, w int) error { return vs.split1(s, p, lo, w) })
	return s, err
}

// split1 writes a leaf to the w bits from lo of s.
func (vs *values) split1(s leafSet, p part, lo, w int) error {
	bs, err := vs.leafBits(p.val, w)
	if err != nil {
		return err
	}
	copy(s.val[lo:lo+w], extend(bs, w, false))
	for i := lo; i < lo+w; i++ {
		s.en[i], s.oe[i] = p.en, p.oe
	}
	return nil
}

// eachLeaf calls f with every leaf of v, shaped like shape and ending
// below bit end, and its bits. It skips the parts that are the same as
// in hold.
func (vs *values) eachLeaf(v, shape, hold eval.Value, end int,
	f func(p part, lo, w int) error,
) (int, error) {
	if !composite(shape) {
		w, err := leafWidth(shape.T)
		if err != nil {
			return end, err
		}
		p := vs.split(v)
		if hold.T != nil && p.en == b0 {
			return end - w, nil
		}
		return end - w, f(p, end-w, w)
	}
	if len(v.E) != len(shape.E) {
		return end, eval.LengthError(int64(len(shape.E)),
			int64(len(v.E)))
	}
	if hold.T != nil && same(v, hold) {
		w, err := widthOf(shape)
		return end - w, err
	}
	var (
		w   int
		err error
	)
	for i := range shape.E {
		var h eval.Value
		if hold.T != nil {
			h = hold.E[i]
			if composite(h) && same(v.E[i], h) {
				if w == 0 || shape.Kind() != eval.KindArray {
					if w, err = widthOf(shape.E[i]); err != nil {
						return end, err
					}
				}
				end -= w
				continue
			}
		}
		if end, err = vs.eachLeaf(v.E[i], shape.E[i], h, end,
			f); err != nil {
			return end, err
		}
	}
	return end, nil
}
