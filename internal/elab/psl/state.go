package psl

import (
	bin "encoding/binary"

	"github.com/connerohnesorge/gohard/v3/internal/sim"
)

// sizeState is the size CloneSize counts an obligation, a sequence
// state or a sample with.
const sizeState = 80

// CloneSize implements sim.Sizer.
func (r *runner) CloneSize() int64 {
	n := 256 + 8*int64(len(r.obls)+len(r.ss)+len(r.as))
	for _, h := range r.hist {
		n += sizeState * int64(len(h.v)+1)
	}
	return n
}

// AppendState implements sim.StateAppender: an obligation or sequence
// state is its canonical key.
func (r *runner) AppendState(b []byte) []byte {
	flag := func(v bool) {
		if v {
			b = append(b, 1)
		} else {
			b = append(b, 0)
		}
	}
	num := func(v int) { b = bin.AppendVarint(b, int64(v)) }
	str := func(s string) {
		num(len(s))
		b = append(b, s...)
	}
	flag(r.started)
	flag(r.ticked)
	flag(r.covered)
	num(r.hits)
	b = bin.AppendUvarint(b, r.epoch)
	num(len(r.obls))
	for _, p := range r.obls {
		str(p.key)
	}
	for _, ss := range [][]*sere{r.ss, r.as} {
		num(len(ss))
		for _, s := range ss {
			str(s.key)
		}
	}
	num(len(r.hist))
	for _, h := range r.hist {
		num(h.next)
		num(len(h.v))
		for _, v := range h.v {
			b = v.AppendState(b)
		}
	}
	return b
}

var (
	_ sim.StateAppender = (*runner)(nil)
	_ sim.Sizer         = (*runner)(nil)
)
