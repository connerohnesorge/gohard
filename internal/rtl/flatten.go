package rtl

import "fmt"

// Flatten returns a design whose top module contains every instance of
// a module with a body, recursively; instances of black boxes and
// primitives stay. Names become hierarchical paths: net q of instance
// u0 is "u0.q". limit bounds the number of nets and cells of the
// result (P7). d must be valid; it is not changed.
func Flatten(d *Design, top string, limit int) (*Design, error) {
	mods := map[string]*Module{}
	for _, m := range d.Modules {
		mods[m.Name] = m
	}
	m := mods[top]
	if m == nil || m.Kind != Logic {
		return nil, fmt.Errorf("no module %q with a body", top)
	}
	out := NewModule(m.Name)
	out.Library, out.Entity, out.Arch = m.Library, m.Entity, m.Arch
	out.Generics, out.Meta = m.Generics, cloneMeta(m.Meta)
	f := flattener{
		mods: mods, left: limit, active: map[*Module]bool{},
		used: map[string]bool{},
	}
	f.b = NewBuilder(d, out)
	nets, err := f.inline(m, "", nil)
	if err != nil {
		return nil, err
	}
	for _, p := range m.Ports {
		out.Ports = append(out.Ports, Port{nets[p.Net][0].Net, p.Dir})
	}
	res := &Design{
		Top: top, Files: d.Files, Types: d.Types, Modules: []*Module{out},
	}
	for _, x := range d.Modules {
		if f.used[x.Name] {
			res.Modules = append(res.Modules, x)
		}
	}
	return res, nil
}

type flattener struct {
	mods   map[string]*Module
	b      *Builder
	left   int
	active map[*Module]bool
	used   map[string]bool
}

func cloneMeta(m Meta) Meta {
	return Meta{
		Srcs:  append([]Span(nil), m.Srcs...),
		Attrs: append([]Attr(nil), m.Attrs...),
	}
}

func join(prefix, name string) string {
	switch {
	case prefix == "":
		return name
	case name == "":
		return prefix
	}
	return prefix + "." + name
}

// inline copies m into the output. bind gives the outer signal of inner
// inout ports, whose net disappears. It returns the signal each net of
// m became.
func (f *flattener) inline(
	m *Module, prefix string, bind map[NetID]Sig,
) ([]Sig, error) {
	f.left -= len(m.Nets) + len(m.Cells)
	if f.left < 0 {
		return nil, fmt.Errorf("%s: the flat design is too large", prefix)
	}
	if f.active[m] {
		return nil, fmt.Errorf("%s: %s instantiates itself", prefix, m.Name)
	}
	f.active[m] = true
	defer delete(f.active, m)
	out := f.b.M
	nets := make([]Sig, len(m.Nets))
	for i := 1; i < len(m.Nets); i++ {
		n := m.Nets[i]
		if n.Name == "" {
			continue
		}
		if s, ok := bind[NetID(i)]; ok {
			nets[i] = s
			out.Aliases = append(out.Aliases, Alias{
				Path: join(prefix, n.Name), Sig: s, Type: n.Type,
				Meta: cloneMeta(n.Meta),
			})
			continue
		}
		n.Name = f.b.Name(join(prefix, n.Name))
		n.Meta = cloneMeta(n.Meta)
		nets[i] = out.Sig(out.AddNet(n))
	}
	move := func(s Sig) Sig {
		var t Sig
		for _, c := range s {
			if c.Net == 0 {
				t = append(t, c)
				continue
			}
			t = append(t, nets[c.Net].Slice(c.Lo, c.Width)...)
		}
		return t.Norm()
	}
	for i := 1; i < len(m.Nets); i++ {
		if len(m.Nets[i].Assign) > 0 {
			out.Nets[nets[i][0].Net].Assign = move(m.Nets[i].Assign)
		}
	}
	for _, a := range m.Aliases {
		a.Path, a.Sig = join(prefix, a.Path), move(a.Sig)
		a.Meta = cloneMeta(a.Meta)
		out.Aliases = append(out.Aliases, a)
	}
	for _, n := range m.Notes {
		n.Subject, n.Meta = join(prefix, n.Subject), cloneMeta(n.Meta)
		out.Notes = append(out.Notes, n)
	}
	for i := 1; i < len(m.Cells); i++ {
		c := &m.Cells[i]
		if c.Kind == NoKind {
			continue
		}
		if c.Inst != nil {
			of := f.mods[c.Inst.Of]
			if of == nil {
				return nil, fmt.Errorf("no module %q", c.Inst.Of)
			}
			if of.Kind == Logic {
				err := f.instance(c, of, join(prefix, c.Name), move)
				if err != nil {
					return nil, err
				}
				continue
			}
			f.used[of.Name] = true
		}
		n := cloneCell(c)
		n.Name = f.b.Name(join(prefix, c.Name))
		n.Scope = join(prefix, c.Scope)
		n.Inputs(func(_ string, s *Sig) { *s = move(*s) })
		n.Buses(func(_ string, s *Sig) { *s = move(*s) })
		one := func(id *NetID) {
			if *id != 0 {
				*id = nets[*id][0].Net
			}
		}
		one(&n.Y)
		if n.Mem != nil {
			for j := range n.Mem.Reads {
				one(&n.Mem.Reads[j].Data)
			}
		}
		if n.Inst != nil {
			for j := range n.Inst.Conns {
				if x := &n.Inst.Conns[j]; x.Dir == Out {
					x.Sig = move(x.Sig)
				}
			}
		}
		out.AddCell(n)
	}
	return nets, nil
}

func (f *flattener) instance(
	c *Cell, of *Module, path string, move func(Sig) Sig,
) error {
	bind := map[NetID]Sig{}
	for _, x := range c.Inst.Conns {
		if p, ok := of.Port(x.Port); ok && x.Dir == InOut {
			bind[p.Net] = move(x.Sig)
		}
	}
	nets, err := f.inline(of, path, bind)
	if err != nil {
		return err
	}
	for _, x := range c.Inst.Conns {
		p, ok := of.Port(x.Port)
		if !ok {
			return fmt.Errorf("%s has no port %q", of.Name, x.Port)
		}
		switch x.Dir {
		case In:
			f.b.M.Nets[nets[p.Net][0].Net].Assign = move(x.Sig)
		case Out:
			f.b.M.Nets[move(x.Sig)[0].Net].Assign = nets[p.Net]
		}
	}
	return nil
}

// cloneCell copies c so that no slice or operand block is shared.
func cloneCell(c *Cell) Cell {
	n := *c
	n.Meta = cloneMeta(c.Meta)
	if c.Reg != nil {
		r := *c.Reg
		n.Reg = &r
	}
	if c.Mem != nil {
		m := *c.Mem
		m.Reads = append([]ReadPort(nil), m.Reads...)
		m.Writes = append([]WritePort(nil), m.Writes...)
		n.Mem = &m
	}
	if c.Inst != nil {
		x := *c.Inst
		x.Conns = append([]Conn(nil), x.Conns...)
		n.Inst = &x
	}
	return n
}
