package techmap

import (
	"fmt"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// tristate removes the tribufs of the flat design d, which it changes.
// Every driven or read bit of a tri-state port gets an SB_IO, and a bus
// inside the chip becomes the disjunction of what its enabled drivers
// put on it: where nobody drives, any value will do.
func tristate(d *rtl.Design, m *rtl.Module, lib *library40) error {
	tris := false
	for i := range m.Nets {
		tris = tris || m.Nets[i].Tri
	}
	res := rtl.NewResolver(m)
	for _, p := range m.Ports {
		tris = tris || p.Dir == rtl.Out &&
			slices.ContainsFunc(res.Sig(m.Sig(p.Net)).Bits(), isZ)
	}
	if !tris {
		return nil
	}
	foreign := make([]bool, len(m.Nets))
	port := make([]bool, len(m.Nets))
	for _, p := range m.Ports {
		port[p.Net] = p.Dir == rtl.InOut
	}
	for i := range m.Cells {
		if c := &m.Cells[i]; c.Kind == rtl.Inst {
			c.Buses(func(_ string, s *rtl.Sig) {
				for _, x := range *s {
					foreign[x.Net] = true
				}
			})
		}
	}
	b := rtl.NewBuilder(d, m)
	type driver struct {
		a, en rtl.Sig
		cell  rtl.CellID
	}
	by := map[rtl.SigBit][]driver{}
	for i := 1; i < len(m.Cells); i++ {
		c := &m.Cells[i]
		if c.Kind != rtl.Tribuf {
			continue
		}
		for k, x := range c.Bus.Bits() {
			if foreign[x.Net] {
				return fmt.Errorf("%s: %s is also a pin of an instance",
					c.Name, m.Nets[x.Net].Name)
			}
			by[x] = append(by[x], driver{
				c.A.Slice(k, 1), c.S, rtl.CellID(i),
			})
		}
	}
	openPorts(b, foreign, func(at, from rtl.SigBit) {
		if isZ(from) {
			return
		}
		if ds := by[from]; m.Nets[from.Net].Tri && !port[from.Net] {
			by[at] = ds
			return
		}
		by[at] = []driver{{bitSig(from), rtl.C("1"), 0}}
	}, func(id rtl.NetID) { port[id] = true })
	// read[n] is the net that holds what the logic reads from n.
	read := make([]rtl.NetID, len(m.Nets))
	for i := 1; i < len(read); i++ {
		n := &m.Nets[i]
		if !n.Tri || foreign[i] {
			continue
		}
		read[i] = m.AddNet(rtl.Net{
			Name: b.Name("$bus$" + n.Name), Width: n.Width, Meta: n.Meta,
		})
	}
	swap := func(s *rtl.Sig) error {
		own := false
		for k, x := range *s {
			if x.Net == 0 || int(x.Net) >= len(read) {
				continue
			}
			if m.Nets[x.Net].Tri && foreign[x.Net] {
				return fmt.Errorf("logic reads %s, a pin of an instance",
					m.Nets[x.Net].Name)
			}
			if r := read[x.Net]; r != 0 {
				if !own {
					*s, own = slices.Clone(*s), true
				}
				(*s)[k].Net = r
			}
		}
		return nil
	}
	var err error
	for i := range m.Cells {
		m.Cells[i].Inputs(func(_ string, s *rtl.Sig) {
			if e := swap(s); err == nil {
				err = e
			}
		})
	}
	for i := range read {
		if e := swap(&m.Nets[i].Assign); err == nil {
			err = e
		}
	}
	if err != nil {
		return err
	}
	for i, r := range read {
		if r == 0 {
			continue
		}
		id := rtl.NetID(i)
		var in rtl.Sig
		for k := range m.Nets[i].Width {
			b.Hint, b.Srcs = m.Nets[i].Name, m.Nets[i].Srcs
			ds := by[rtl.SigBit{Net: id, Bit: k}]
			data, en := rtl.C("0"), rtl.C("0")
			for j, x := range ds {
				c := &m.Cells[x.cell]
				b.Scope, b.Srcs = c.Scope, c.Srcs
				a, e := x.a, x.en
				if err := swap(&a); err != nil {
					return err
				}
				if err := swap(&e); err != nil {
					return err
				}
				if len(ds) == 1 && port[i] {
					data, en = a, e
					break
				}
				a = b.And(a, e)
				if j == 0 {
					data, en = a, e
				} else {
					data, en = b.Or(data, a), b.Or(en, e)
				}
			}
			if !port[i] {
				in = rtl.Cat(data, in)
				continue
			}
			q := b.Net("$pad$"+m.Nets[i].Name, 1)
			in = rtl.Cat(m.Sig(q), in)
			conns := []rtl.Conn{
				{Port: "D_IN_0", Dir: rtl.Out, Sig: m.Sig(q)},
				{Port: "D_OUT_0", Dir: rtl.In, Sig: data},
				{Port: "OUTPUT_ENABLE", Dir: rtl.In, Sig: en},
				{
					Port: "PACKAGE_PIN", Dir: rtl.InOut,
					Sig: rtl.Sig{{Net: id, Lo: k, Width: 1}},
				},
			}
			b.Instance("$io$"+m.Nets[i].Name, rtl.Instance{
				Of: lib.use("SB_IO"),
				Params: []rtl.Param{{
					Name: "PIN_TYPE", Kind: rtl.ParamBits, Bits: "101001",
				}},
				Conns: complete(conns, d.Module("SB_IO")),
			})
		}
		m.Nets[r].Assign = in
		if !port[i] {
			// The bus is an ordinary net now.
			m.Nets[i].Tri, m.Nets[i].Assign = false, m.Sig(r)
		}
	}
	for i := range m.Cells {
		if m.Cells[i].Kind == rtl.Tribuf {
			m.RemoveCell(rtl.CellID(i))
		}
	}
	return nil
}

func isZ(b rtl.SigBit) bool { return b.Net == 0 && b.Const == rtl.Z }

// complete connects the inputs that the design's own declaration of a
// primitive has beyond those the mapper uses.
func complete(conns []rtl.Conn, of *rtl.Module) []rtl.Conn {
	if of == nil {
		return conns
	}
	for _, p := range of.Ports {
		n := of.Nets[p.Net]
		has := func(c rtl.Conn) bool { return c.Port == n.Name }
		if p.Dir == rtl.In && !slices.ContainsFunc(conns, has) {
			conns = append(conns, rtl.Conn{
				Port: n.Name, Sig: rtl.C(rtl.Fill(n.Width, rtl.Zero)),
			})
		}
	}
	slices.SortFunc(conns, func(a, b rtl.Conn) int {
		return strings.Compare(a.Port, b.Port)
	})
	return conns
}

// openPorts finds the output ports that some driver can leave floating
// and makes them inout ports: only an SB_IO can do that. drive tells
// what each of their bits was.
func openPorts(b *rtl.Builder, foreign []bool,
	drive func(at, from rtl.SigBit), pad func(rtl.NetID),
) {
	m := b.M
	res := rtl.NewResolver(m)
	for i, p := range m.Ports {
		n := &m.Nets[p.Net]
		bits := res.Sig(m.Sig(p.Net)).Bits()
		if p.Dir != rtl.Out || !slices.ContainsFunc(bits,
			func(x rtl.SigBit) bool {
				return isZ(x) || x.Net != 0 && m.Nets[x.Net].Tri &&
					!foreign[x.Net]
			}) {
			continue
		}
		for k, x := range bits {
			drive(rtl.SigBit{Net: p.Net, Bit: k}, x)
		}
		n.Tri, n.Assign, m.Ports[i].Dir = true, nil, rtl.InOut
		pad(p.Net)
	}
}
