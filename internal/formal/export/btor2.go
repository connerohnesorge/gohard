package export

import (
	"fmt"

	"github.com/connerohnesorge/gohard/v2/internal/formal/model"
	"github.com/connerohnesorge/gohard/v2/internal/formal/ts"
)

var btorOps = map[ts.Op]string{
	ts.Not: "not", ts.RedXor: "redxor", ts.And: "and", ts.Or: "or",
	ts.Xor: "xor", ts.Add: "add", ts.Mul: "mul", ts.UDiv: "udiv",
	ts.URem: "urem", ts.Shl: "sll", ts.Lshr: "srl", ts.Ashr: "sra",
	ts.Eq: "eq", ts.Ult: "ult", ts.Slt: "slt", ts.Concat: "concat",
}

type btor struct {
	*writer
	next  int
	sorts map[int]int
	ids   []int // by node
}

// put writes a line with the next number.
func (b *btor) put(format string, args ...any) int {
	b.next++
	b.linef("%d "+format, append([]any{b.next}, args...)...)
	return b.next
}

// sort returns the number of the bit vectors of width w.
func (b *btor) sort(w int) int {
	id, ok := b.sorts[w]
	if !ok {
		id = b.put("sort bitvec %d", w)
		b.sorts[w] = id
	}
	return id
}

// BTOR2 returns the model in BTOR2. Its bad states and constraints are
// numbered as the properties and assumptions of the model.
func BTOR2(m *model.Model, o Options) ([]byte, error) {
	w, err := newWriter(m, o)
	if err != nil {
		return nil, err
	}
	s := w.s
	b := &btor{
		writer: w, sorts: map[int]int{}, ids: make([]int, s.NumNodes()),
	}
	b.linef("; gohard 1")
	for _, v := range s.Inputs {
		at := b.sort(s.Width(v.Node))
		b.linef("; %s", b.symbol(v.Kind.String(), v.Name, v.Srcs))
		b.ids[v.Node] = b.put("input %d %s", at, escape(v.Name))
	}
	for _, v := range s.States {
		at := b.sort(s.Width(v.Node))
		// The operands of init come before the state.
		c := b.put("const %d %s", at, v.Init)
		b.linef("; %s", b.symbol("state", v.Name, v.Srcs))
		b.ids[v.Node] = b.put("state %d %s", at, escape(v.Name))
		b.put("init %d %d %d", at, b.ids[v.Node], c)
	}
	for _, n := range s.Reached() {
		if b.ids[n] == 0 {
			b.ids[n] = b.expr(s.Expr(n))
		}
	}
	for _, v := range s.States {
		b.put("next %d %d %d", b.sort(s.Width(v.Node)), b.ids[v.Node],
			b.ids[v.Next])
	}
	for _, x := range s.Constraints {
		b.linef("; %s", b.symbol("assume", x.Name, x.Srcs))
		b.put("constraint %d %s", b.ids[x.Node], escape(x.Name))
	}
	for i := range s.Props {
		p := &s.Props[i]
		b.linef("; %s", b.symbol(kind(p), p.Name, p.Srcs))
		b.put("bad %d %s", b.ids[p.Bad], escape(p.Name))
	}
	for _, x := range s.Fairness {
		b.linef("; %s", b.symbol("fair", x.Name, x.Srcs))
		b.put("fair %d %s", b.ids[x.Node], escape(x.Name))
	}
	for _, x := range s.Justice {
		b.linef("; %s", b.symbol("live", x.Name, x.Srcs))
		b.put("justice 1 %d %s", b.ids[x.Node], escape(x.Name))
	}
	return b.Bytes(), nil
}

func (b *btor) expr(e ts.Expr) int {
	at := b.sort(e.Width)
	x, y, z := b.ids[e.A], b.ids[e.B], b.ids[e.C]
	switch e.Op {
	case ts.Const:
		return b.put("const %d %s", at, e.Val)
	case ts.Slice:
		return b.put("slice %d %d %d %d", at, x, e.Lo+e.Width-1, e.Lo)
	case ts.Ite:
		return b.put("ite %d %d %d %d", at, z, x, y)
	}
	op := btorOps[e.Op]
	if op == "" {
		panic(fmt.Sprintf("export: no BTOR2 operator %d", e.Op))
	}
	if y == 0 {
		return b.put("%s %d %d", op, at, x)
	}
	return b.put("%s %d %d %d", op, at, x, y)
}
