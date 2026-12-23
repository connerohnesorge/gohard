package aig

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
)

// coverPrefix starts the symbol of a bad-state property that is a cover
// target: AIGER has no section for covers.
const coverPrefix = "cover "

// badPrefix marks a bad state whose own name looks like the mark of a
// cover target, or like this one.
const badPrefix = "bad "

// marked reports whether a name must not be a symbol as it is.
func marked(name string) bool {
	for {
		rest, ok := strings.CutPrefix(name, badPrefix)
		if !ok {
			return strings.HasPrefix(name, coverPrefix)
		}
		name = rest
	}
}

// DefaultMaxVars is the variable limit of Read.
const DefaultMaxVars = 1 << 24

// order returns the AIGER variable of every node: the inputs, the
// latches, then the AND nodes, each in index order.
func (g *Graph) order() []Lit {
	v := make([]Lit, len(g.nodes))
	n := Lit(1)
	for _, in := range g.Inputs {
		v[in.Node] = n
		n++
	}
	for _, l := range g.Latches {
		v[l.Node] = n
		n++
	}
	for i := range g.nodes {
		if g.IsAnd(i) {
			v[i] = n
			n++
		}
	}
	return v
}

// ASCII returns the graph as an ASCII AIGER 1.9 file ("aag"). The bytes
// are a function of the graph (P1).
func (g *Graph) ASCII() []byte { return g.encode(false) }

// Binary returns the graph as a binary AIGER 1.9 file ("aig").
func (g *Graph) Binary() []byte { return g.encode(true) }

func (g *Graph) encode(binary bool) []byte {
	v := g.order()
	lit := func(l Lit) string {
		return strconv.FormatUint(uint64(v[l>>1]<<1|l&1), 10)
	}
	var b bytes.Buffer
	b.WriteString("aag")
	if binary {
		b.Reset()
		b.WriteString("aig")
	}
	head := []int{len(g.nodes) - 1, len(g.Inputs), len(g.Latches),
		len(g.Outputs), g.NumAnds(), len(g.Props), len(g.Constraints),
		len(g.Justice), len(g.Fairness)}
	n := len(head)
	for n > 5 && head[n-1] == 0 {
		n--
	}
	for _, h := range head[:n] {
		fmt.Fprintf(&b, " %d", h)
	}
	b.WriteByte('\n')
	if !binary {
		for _, in := range g.Inputs {
			b.WriteString(lit(MkLit(in.Node, false)) + "\n")
		}
	}
	for _, l := range g.Latches {
		self := lit(MkLit(l.Node, false))
		if !binary {
			b.WriteString(self + " ")
		}
		b.WriteString(lit(l.Next))
		switch l.Init {
		case Init1:
			b.WriteString(" 1")
		case InitFree:
			b.WriteString(" " + self)
		}
		b.WriteByte('\n')
	}
	named := func(ls []Named) {
		for _, l := range ls {
			b.WriteString(lit(l.Lit) + "\n")
		}
	}
	named(g.Outputs)
	for _, p := range g.Props {
		b.WriteString(lit(p.Lit) + "\n")
	}
	named(g.Constraints)
	for _, j := range g.Justice {
		fmt.Fprintf(&b, "%d\n", len(j.Lits))
	}
	for _, j := range g.Justice {
		for _, l := range j.Lits {
			b.WriteString(lit(l) + "\n")
		}
	}
	named(g.Fairness)
	for i, nd := range g.nodes {
		if nd.a >= tagMin {
			continue
		}
		lhs := v[i] << 1
		x, y := v[nd.a>>1]<<1|nd.a&1, v[nd.b>>1]<<1|nd.b&1
		if x < y {
			x, y = y, x
		}
		if binary {
			delta(&b, uint32(lhs-x))
			delta(&b, uint32(x-y))
		} else {
			fmt.Fprintf(&b, "%d %d %d\n", lhs, x, y)
		}
	}
	g.symbols(&b)
	return b.Bytes()
}

func delta(b *bytes.Buffer, x uint32) {
	for ; x >= 0x80; x >>= 7 {
		b.WriteByte(byte(x) | 0x80)
	}
	b.WriteByte(byte(x))
}

// symbols writes the symbol table. A line break inside a name would end
// the symbol, so it becomes a space.
func (g *Graph) symbols(b *bytes.Buffer) {
	sym := func(kind byte, i int, name string) {
		if name != "" {
			fmt.Fprintf(b, "%c%d %s\n", kind, i,
				strings.ReplaceAll(name, "\n", " "))
		}
	}
	for i, x := range g.Inputs {
		sym('i', i, x.Name)
	}
	for i, x := range g.Latches {
		sym('l', i, x.Name)
	}
	for i, x := range g.Outputs {
		sym('o', i, x.Name)
	}
	for i, x := range g.Props {
		switch {
		case x.Kind == Cover:
			sym('b', i, coverPrefix+x.Name)
		case marked(x.Name):
			sym('b', i, badPrefix+x.Name)
		default:
			sym('b', i, x.Name)
		}
	}
	for i, x := range g.Constraints {
		sym('c', i, x.Name)
	}
	for i, x := range g.Justice {
		sym('j', i, x.Name)
	}
	for i, x := range g.Fairness {
		sym('f', i, x.Name)
	}
}

// Witness returns a trace of property p (or, with Loop >= 0, of justice
// property p) in the AIGER witness format, as aigsim reads it. The
// graph's own latch and input order is the order of the bits.
func (g *Graph) Witness(p int, t *Trace) []byte {
	var b bytes.Buffer
	kind := "b"
	if t.Loop >= 0 {
		kind = "j"
	}
	fmt.Fprintf(&b, "1\n%s%d\n", kind, p)
	bits := func(vs []bool) {
		for _, v := range vs {
			if v {
				b.WriteByte('1')
			} else {
				b.WriteByte('0')
			}
		}
		b.WriteByte('\n')
	}
	bits(t.Init)
	for _, in := range t.Inputs {
		bits(in)
	}
	b.WriteString(".\n")
	return b.Bytes()
}
