package export

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// ReadOptions says what a netlist is read against.
type ReadOptions struct {
	// Files and Texts turn src attributes back into origins. A location
	// in no file of the list is dropped.
	Files []rtl.File
	Texts rtl.Texts
	// Root is the Options.Root of the export.
	Root string
	// Lib has modules the netlist uses but does not define, for example
	// technology primitives.
	Lib []*rtl.Module
}

// Design converts n to a valid rtl.Design. top is the identifier or
// name of the top module; if it is empty, the module with the attribute
// top, the only one with a body, or the one no other uses is taken.
//
// It takes the output of FromDesign, for which it is the inverse up to
// Normalize, and most of what Yosys makes of it: operators whose
// operands are narrower than the result, the logic operators, and the
// single-bit gates that techmap and BLIF use. Other cells, such as $fsm
// or $dffsr, are errors that name the cell. A wire without a driver is
// x.
func (n *Netlist) Design(top string, o ReadOptions) (*rtl.Design, error) {
	d := &rtl.Design{Files: slices.Clone(o.Files)}
	r := raiser{n: n, o: o, d: d, mods: map[string]*rtl.Module{}}
	id, err := n.top(top)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, m := range n.Modules {
		x := rtl.NewModule(irName(m.ID))
		if s, ok := prop(m.Attrs, `\gohard.module`); ok && s.Text != "" {
			x.Name = unescape(s.Text)
		}
		if names[x.Name] {
			return nil, fmt.Errorf("two modules are %q", x.Name)
		}
		names[x.Name] = true
		r.mods[m.ID] = x
		d.Modules = append(d.Modules, x)
	}
	d.Top = r.mods[id].Name
	for i := range n.Modules {
		if err := r.head(n.Modules[i]); err != nil {
			return nil, fmt.Errorf("%s: %w", n.Modules[i].ID, err)
		}
	}
	for _, m := range o.Lib {
		if r.mods[ID(m.Name)] == nil && !names[m.Name] {
			r.mods[ID(m.Name)] = m
			r.lib = append(r.lib, m)
		}
	}
	for _, m := range n.Modules {
		if err := r.body(m); err != nil {
			return nil, fmt.Errorf("%s: %w", m.ID, err)
		}
	}
	for _, m := range r.lib {
		if r.used[m] {
			d.Modules = append(d.Modules, m)
		}
	}
	if err := rtl.Validate(d); err != nil {
		return nil, err
	}
	return d, nil
}

func (n *Netlist) top(name string) (string, error) {
	if name != "" {
		for _, m := range n.Modules {
			if m.ID == name || plain(m.ID) == name {
				return m.ID, nil
			}
		}
		return "", fmt.Errorf("no module %q", name)
	}
	used := map[string]bool{}
	var free []string
	for _, m := range n.Modules {
		if v, ok := prop(m.Attrs, `\top`); ok && v.int(0) != 0 {
			return m.ID, nil
		}
		for i := range m.Cells {
			used[m.Cells[i].Type] = true
		}
	}
	for _, m := range n.Modules {
		if !used[m.ID] && !blackbox(m) {
			free = append(free, m.ID)
		}
	}
	if len(free) != 1 {
		return "", errors.New("which module is the top one is not clear")
	}
	return free[0], nil
}

func blackbox(m *Module) bool {
	v, ok := prop(m.Attrs, `\blackbox`)
	if !ok {
		v, ok = prop(m.Attrs, `\whitebox`)
	}
	return ok && (v.IsText || v.int(1) != 0)
}

// irName returns a valid IR name for any identifier.
func irName(id string) string {
	name, ok := Name(id)
	if !ok {
		name = plain(id)
	}
	for _, c := range name {
		if c < ' ' || c == 0x7f || c == utf8.RuneError {
			return escape(plain(id))
		}
	}
	return name
}

type raiser struct {
	n    *Netlist
	o    ReadOptions
	d    *rtl.Design
	mods map[string]*rtl.Module // by identifier
	lib  []*rtl.Module
	used map[*rtl.Module]bool
	*rmod
}

// rmod is the state of one module.
type rmod struct {
	in *Module
	m  *rtl.Module
	b  *rtl.Builder
	// net is the net of each wire. drive holds what drives the bits of
	// the wires that no single cell drives.
	net    []rtl.NetID
	drive  map[rtl.NetID][]rtl.SigBit
	driven map[rtl.NetID][]bool
	whole  map[rtl.NetID]bool // driven by one cell
	init   map[rtl.SigBit]rtl.Bit
	by     map[rtl.SigBit]rtl.SigBit // the connects, L to R
}

// head makes the nets and ports, which other modules may refer to.
func (r *raiser) head(in *Module) error {
	m := r.mods[in.ID]
	m.Kind = rtl.Logic
	if blackbox(in) {
		m.Kind = rtl.BlackBox
		if v, _ := prop(in.Attrs, `\gohard.kind`); v.Text == "primitive" {
			m.Kind = rtl.Primitive
		}
	}
	m.Meta = r.meta(in.Attrs)
	if v, ok := prop(in.Attrs, `\gohard.unit`); ok {
		f := strings.Split(v.Text, " ")
		if len(f) == 3 {
			m.Library = unescape(f[0])
			m.Entity, m.Arch = unescape(f[1]), unescape(f[2])
		}
	}
	if v, ok := prop(in.Attrs, `\gohard.generics`); ok {
		for _, s := range strings.Split(v.Text, " ") {
			if p, ok := prop(in.Attrs, `\gohard.generic.`+s); ok {
				m.Generics = append(m.Generics, raiseParam(unescape(s), p))
			}
		}
	}
	b := rtl.NewBuilder(r.d, m)
	ports := map[int]rtl.Port{}
	for i := range in.Wires {
		w := &in.Wires[i]
		if w.ID == "" || w.Width == 0 {
			m.Nets = append(m.Nets, rtl.Net{})[:max(i+1, 1)]
			continue
		}
		if m.Kind != rtl.Logic && w.Port == 0 {
			m.Nets = append(m.Nets, rtl.Net{})
			continue
		}
		n := rtl.Net{
			Name: b.Name(irName(w.ID)), Width: w.Width,
			Meta: r.meta(w.Attrs),
		}
		id := m.AddNet(n)
		if w.Port != 0 {
			if _, ok := ports[w.Port]; ok {
				return fmt.Errorf("two ports have number %d", w.Port)
			}
			ports[w.Port] = rtl.Port{Net: id, Dir: w.Dir}
			m.Nets[id].Tri = w.Dir == rtl.InOut
		}
	}
	nums := make([]int, 0, len(ports))
	for k := range ports {
		nums = append(nums, k)
	}
	slices.Sort(nums)
	for _, k := range nums {
		m.Ports = append(m.Ports, ports[k])
	}
	return nil
}

// meta reads the attributes that FromDesign makes of a Meta, and keeps
// those of others.
func (r *raiser) meta(ps []Prop) rtl.Meta {
	var out rtl.Meta
	for _, p := range ps {
		key := unescape(strings.TrimLeft(p.ID, `\$`))
		own, moved := strings.CutPrefix(key, "gohard.attr.")
		if !moved && reserved(key) {
			continue
		}
		v := p.Value.Text
		switch {
		case !p.Value.IsText:
			v = string(p.Value.Bits)
			if n := p.Value.int(-1); n >= 0 && len(v) == 32 {
				v = itoa(n)
			}
		case moved:
			v = unescape(v)
		}
		if moved {
			key = own
		}
		if key != "" && utf8.ValidString(key) &&
			!strings.ContainsFunc(key, func(c rune) bool {
				return c < ' ' || c == 0x7f
			}) {
			out.SetAttr(key, v)
		}
	}
	out.Srcs = r.srcs(ps, `\src`)
	return out
}

func (r *raiser) srcs(ps []Prop, id string) []rtl.Span {
	v, ok := prop(ps, id)
	if !ok || r.o.Texts == nil {
		return nil
	}
	s, _ := r.d.ParseSrc(v.Text, r.o.Texts)
	return s
}

func raiseParam(name string, v Value) rtl.Param {
	p := rtl.Param{Name: name}
	n, err := strconv.ParseUint(string(v.Bits), 2, 64)
	switch {
	case v.IsText:
		p.Kind, p.Text = rtl.ParamText, v.Text
	case v.Signed && err == nil && len(v.Bits) == 32:
		p.Int = int64(int32(uint32(n)))
	case v.Signed && err == nil && len(v.Bits) == 64:
		p.Int = int64(n)
	default:
		p.Kind, p.Bits = rtl.ParamBits, v.Bits
	}
	return p
}

func (r *raiser) body(in *Module) error {
	m := r.mods[in.ID]
	if m.Kind != rtl.Logic {
		return nil
	}
	if r.used == nil {
		r.used = map[*rtl.Module]bool{}
	}
	r.rmod = &rmod{
		in: in, m: m, b: rtl.NewBuilder(r.d, m),
		drive:  map[rtl.NetID][]rtl.SigBit{},
		driven: map[rtl.NetID][]bool{},
		whole:  map[rtl.NetID]bool{},
		init:   map[rtl.SigBit]rtl.Bit{},
		by:     map[rtl.SigBit]rtl.SigBit{},
	}
	for i := range in.Wires {
		w := &in.Wires[i]
		if w.Width == 0 {
			continue
		}
		if v, ok := prop(w.Attrs, `\gohard.type`); ok {
			// The type table is not in the netlist.
			_ = v
		}
	}
	for _, c := range in.Conns {
		if err := r.connect(c.L, c.R); err != nil {
			return err
		}
	}
	r.inits()
	r.tris()
	for i := range in.Cells {
		c := &in.Cells[i]
		if c.Type == "$scopeinfo" {
			continue
		}
		meta := r.meta(c.Attrs)
		r.b.Srcs, r.b.Hint = meta.Srcs, irName(c.ID)
		r.b.Scope = ""
		if v, ok := prop(c.Attrs, `\gohard.path`); ok {
			r.b.Scope = r.scope(unescape(v.Text))
		}
		if err := r.cell(c, meta.Attrs); err != nil {
			return fmt.Errorf("cell %s (%s): %w", c.ID, c.Type, err)
		}
	}
	return r.finish()
}

func (r *raiser) scope(p string) string {
	if r.o.Root == "" || r.m.Name != r.d.Top {
		return p
	}
	if p == r.o.Root {
		return ""
	}
	return strings.TrimPrefix(p, r.o.Root+".")
}

// connect makes s drive the bits of to.
func (r *raiser) connect(to, s rtl.Sig) error {
	a, b := to.Bits(), s.Bits()
	if len(a) != len(b) {
		return errors.New("a connection of different widths")
	}
	for i, x := range a {
		if x.Net == 0 {
			return errors.New("something drives a constant")
		}
		if r.drive[x.Net] == nil {
			w := r.m.Nets[x.Net].Width
			r.drive[x.Net] = slices.Repeat(
				[]rtl.SigBit{{Const: rtl.X}}, w)
			r.driven[x.Net] = make([]bool, w)
		}
		if r.driven[x.Net][x.Bit] || r.whole[x.Net] {
			return fmt.Errorf("%s has two drivers", r.m.Nets[x.Net].Name)
		}
		r.driven[x.Net][x.Bit] = true
		r.drive[x.Net][x.Bit] = b[i]
	}
	return nil
}

// find follows the connects to the bit that a cell or port drives.
func (r *raiser) find(b rtl.SigBit) rtl.SigBit {
	for range 1 << 16 {
		if b.Net == 0 || r.drive[b.Net] == nil ||
			!r.driven[b.Net][b.Bit] {
			break
		}
		b = r.drive[b.Net][b.Bit]
	}
	return b
}

// inits collects the init attributes: they may be on any wire that is
// connected to the register.
func (r *raiser) inits() {
	for i := range r.in.Wires {
		v, ok := prop(r.in.Wires[i].Attrs, `\init`)
		if !ok || v.IsText {
			continue
		}
		for k := range r.in.Wires[i].Width {
			if x := v.Bits.Bit(k); k < len(v.Bits) && x.Defined() {
				b := r.find(rtl.SigBit{Net: rtl.NetID(i), Bit: k})
				r.init[b] = x
			}
		}
	}
}

func (r *raiser) tris() {
	mark := func(s rtl.Sig) {
		for _, c := range s {
			if c.Net != 0 {
				r.m.Nets[c.Net].Tri = true
			}
		}
	}
	for i := range r.in.Wires {
		if _, ok := prop(r.in.Wires[i].Attrs, `\gohard.tri`); ok &&
			r.m.Nets[i].Name != "" && r.drive[rtl.NetID(i)] == nil {
			r.m.Nets[i].Tri = r.in.Wires[i].Port == 0 ||
				r.in.Wires[i].Dir == rtl.InOut
		}
	}
	for i := range r.in.Cells {
		c := &r.in.Cells[i]
		if c.Type == "$tribuf" || c.Type == "$_TBUF_" {
			mark(c.Port("Y"))
			continue
		}
		of := r.mods[c.Type]
		for _, p := range c.Ports {
			dir := p.Dir
			if of != nil {
				if x, ok := of.Port(irName(p.ID)); ok {
					dir = x.Dir
				}
			}
			if dir == rtl.InOut {
				mark(p.Sig)
			}
		}
	}
}

// output returns the net a cell drives for the signal s: the wire if s
// is just that, else a new net that then drives s.
func (r *raiser) output(name string, s rtl.Sig, w int) (rtl.NetID, error) {
	if id, ok := r.m.Whole(s); ok && s.Width() == w && len(s) == 1 &&
		!r.whole[id] && r.drive[id] == nil && !r.m.Nets[id].Tri &&
		(r.in.Wires[id].Port == 0 || r.in.Wires[id].Dir == rtl.Out) {
		r.whole[id] = true
		return id, nil
	}
	id := r.m.AddNet(rtl.Net{
		Name: r.b.Name(name), Width: w,
		Meta: rtl.Meta{Srcs: r.b.Srcs},
	})
	if len(s) == 0 {
		return id, nil
	}
	return id, r.connect(s, r.m.Sig(id).Extend(s.Width(), false))
}

func (r *raiser) finish() error {
	for i := range r.in.Wires {
		id := rtl.NetID(i)
		n := &r.m.Nets[i]
		w := &r.in.Wires[i]
		drive := r.drive[id]
		switch {
		case n.Name == "" || r.whole[id]:
			continue
		case n.Tri || w.Port != 0 && w.Dir == rtl.In:
			if drive != nil {
				return fmt.Errorf("%s has two drivers", n.Name)
			}
		case drive == nil:
			n.Assign = rtl.C(rtl.Fill(n.Width, rtl.X))
		default:
			n.Assign = rtl.FromBits(drive)
		}
	}
	return nil
}
