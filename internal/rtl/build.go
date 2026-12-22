package rtl

import "strconv"

func itoa(n int) string { return strconv.Itoa(n) }

// A Builder adds nets and cells to a module. Scope, Hint and Srcs apply
// to everything added until they are changed. The operator methods do
// no checking and no simplification: one call is one cell, and Validate
// reports a wrong width.
//
// Names are deterministic. A generated name is "$", the cell kind, "$"
// and Hint (the VHDL object being computed), then "$2", "$3" and so on
// for the later ones of the same name. It depends only on what was
// built before for the same object, so an edit elsewhere in the module
// leaves it alone.
type Builder struct {
	D     *Design
	M     *Module
	Scope string
	Hint  string
	Srcs  []Span

	used map[string]bool
	last map[string]int
}

// NewBuilder returns a builder that adds to m.
func NewBuilder(d *Design, m *Module) *Builder {
	b := &Builder{
		D: d, M: m, used: map[string]bool{}, last: map[string]int{},
	}
	for _, n := range m.Nets[1:] {
		b.used[n.Name] = true
	}
	for i := range m.Cells[1:] {
		b.used[m.Cells[i+1].Name] = true
	}
	return b
}

// Name returns base if no net or cell has that name yet, else base with
// the first free suffix "$2", "$3", and reserves it.
func (b *Builder) Name(base string) string {
	name := base
	n := max(b.last[base], 1)
	for name == "" || b.used[name] {
		n++
		name = base + "$" + itoa(n)
	}
	b.last[base] = n
	b.used[name] = true
	return name
}

func (b *Builder) meta() Meta {
	return Meta{Srcs: append([]Span(nil), b.Srcs...)}
}

// Net adds a net named after a VHDL object (see Name).
func (b *Builder) Net(name string, width int) NetID {
	return b.M.AddNet(Net{
		Name: b.Name(name), Width: width, Meta: b.meta(),
	})
}

// Port adds a port and its net. An inout port's net is a tri net.
func (b *Builder) Port(name string, dir Dir, width int) NetID {
	id := b.Net(name, width)
	b.M.Nets[id].Tri = dir == InOut
	b.M.Ports = append(b.M.Ports, Port{Net: id, Dir: dir})
	return id
}

// Assign makes s the driver of net.
func (b *Builder) Assign(net NetID, s Sig) {
	b.M.Nets[net].Assign = s.Norm()
}

// Cell adds c with a generated name (or a unique form of c.Name) and
// the builder's scope and origins. If out is not 0 it is the net the
// cell drives, else a net of width w is added, named like the cell with "_y".
func (b *Builder) Cell(c Cell, out NetID, w int) (CellID, NetID) {
	if c.Name == "" {
		c.Name = "$" + c.Kind.String() + "$" + b.Hint
	}
	c.Name = b.Name(c.Name)
	if c.Scope == "" {
		c.Scope = b.Scope
	}
	if c.Srcs == nil {
		c.Meta.Srcs = b.meta().Srcs
	}
	if out == 0 && w > 0 {
		out = b.M.AddNet(Net{
			Name: b.Name(c.Name + "_y"), Width: w, Meta: b.meta(),
		})
	}
	c.Y = out
	return b.M.AddCell(c), out
}

func (b *Builder) op(c Cell, w int) Sig {
	_, y := b.Cell(c, 0, w)
	return b.M.Sig(y)
}

// Unary adds Not, Neg or a reduction.
func (b *Builder) Unary(k Kind, a Sig) Sig {
	w := a.Width()
	if k == ReduceAnd || k == ReduceOr || k == ReduceXor {
		w = 1
	}
	return b.op(Cell{Kind: k, A: a}, w)
}

// Binary adds an operator of two operands with a result as wide as the
// first (one bit for comparisons). For Mul of another width use MulTo.
func (b *Builder) Binary(k Kind, x, y Sig, signed bool) Sig {
	w := x.Width()
	if k >= Eq && k <= Ge {
		w = 1
	}
	return b.op(Cell{Kind: k, A: x, B: y, Signed: signed}, w)
}

// Not is Unary(Not, a).
func (b *Builder) Not(a Sig) Sig { return b.Unary(Not, a) }

// And adds the bitwise and of x and y.
func (b *Builder) And(x, y Sig) Sig { return b.Binary(And, x, y, false) }

// Or adds the bitwise or of x and y.
func (b *Builder) Or(x, y Sig) Sig { return b.Binary(Or, x, y, false) }

// Xor adds the bitwise exclusive or of x and y.
func (b *Builder) Xor(x, y Sig) Sig { return b.Binary(Xor, x, y, false) }

// Add adds the unsigned sum of x and y.
func (b *Builder) Add(x, y Sig) Sig { return b.Binary(Add, x, y, false) }

// Sub adds the unsigned difference of x and y.
func (b *Builder) Sub(x, y Sig) Sig { return b.Binary(Sub, x, y, false) }

// Eq adds one bit, whether they are equal of x and y.
func (b *Builder) Eq(x, y Sig) Sig { return b.Binary(Eq, x, y, false) }

// MulTo adds a multiplication with a result of w bits.
func (b *Builder) MulTo(w int, x, y Sig, signed bool) Sig {
	return b.op(Cell{Kind: Mul, A: x, B: y, Signed: signed}, w)
}

// Macc adds x*y + z, or z - x*y if sub, in w bits.
func (b *Builder) Macc(w int, x, y, z Sig, signed, sub bool) Sig {
	return b.op(Cell{
		Kind: Macc, A: x, B: y, C: z, Signed: signed, Sub: sub,
	}, w)
}

// Shiftx adds the variable slice a[by+w-1:by].
func (b *Builder) Shiftx(w int, a, by Sig) Sig {
	return b.op(Cell{Kind: Shiftx, A: a, B: by}, w)
}

// Mux adds a two-way multiplexer: one if s is 1, zero if s is 0.
func (b *Builder) Mux(s, one, zero Sig) Sig {
	return b.op(Cell{Kind: Mux, A: zero, B: one, S: s}, zero.Width())
}

// Pmux adds a parallel multiplexer: cases[i] if only sel[i] is 1, def
// if none is.
func (b *Builder) Pmux(def Sig, sel, cases []Sig) Sig {
	c := Cell{Kind: Pmux, A: def}
	for i := range sel {
		c.S = Cat(sel[i], c.S)
		c.B = Cat(cases[i], c.B)
	}
	return b.op(c, def.Width())
}

// Bmux adds an indexed read: word number s of a, words w bits wide.
func (b *Builder) Bmux(w int, a, s Sig) Sig {
	return b.op(Cell{Kind: Bmux, A: a, S: s}, w)
}

// Demux adds an indexed write mask: a in word number s, 0 elsewhere.
func (b *Builder) Demux(a, s Sig) Sig {
	return b.op(Cell{Kind: Demux, A: a, S: s}, a.Width()<<s.Width())
}

// Tribuf drives a onto bus, slices of tri nets, while en is 1.
func (b *Builder) Tribuf(bus, a, en Sig) CellID {
	id, _ := b.Cell(Cell{Kind: Tribuf, A: a, S: en, Bus: bus}, 0, 0)
	return id
}

// Dff adds a register that drives q.
func (b *Builder) Dff(q NetID, r Reg) CellID {
	id, _ := b.Cell(Cell{
		Kind: Dff, Name: "$dff$" + b.M.Nets[q].Name, Reg: &r,
	}, q, 0)
	return id
}

// Latch adds a latch that drives q.
func (b *Builder) Latch(q NetID, r Reg) CellID {
	id, _ := b.Cell(Cell{
		Kind: Latch, Name: "$latch$" + b.M.Nets[q].Name, Reg: &r,
	}, q, 0)
	return id
}

// Memory adds a memory named after its VHDL object.
func (b *Builder) Memory(name string, m Memory) CellID {
	id, _ := b.Cell(Cell{Kind: Mem, Name: name, Mem: &m}, 0, 0)
	return id
}

// Instance places another module under its VHDL label.
func (b *Builder) Instance(label string, n Instance) CellID {
	id, _ := b.Cell(Cell{Kind: Inst, Name: label, Inst: &n}, 0, 0)
	return id
}

// Property adds an Assert, Assume or Cover of a, checked while en is 1.
func (b *Builder) Property(k Kind, name string, a, en Sig) CellID {
	id, _ := b.Cell(Cell{Kind: k, Name: name, A: a, S: en}, 0, 0)
	return id
}

// ModuleName returns the name of an entity's specialisation: "lib.ent"
// with "(arch)", and if there are generics "#" with eight hex digits of
// a hash of their values.
func ModuleName(lib, entity, arch string, generics []Param) string {
	name := lib + "." + entity + "(" + arch + ")"
	if len(generics) == 0 {
		return name
	}
	var e encoder
	for _, p := range generics {
		e.param("generic", p)
	}
	return name + "#" + shortHash(e.b.Bytes())
}
