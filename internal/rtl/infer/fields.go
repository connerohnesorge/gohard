package infer

import (
	"strconv"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// maxFields bounds the parts of one net that are looked at.
const maxFields = 256

// A field is a scalar or vector part of a VHDL object: a whole net, or
// a field or element of one.
type field struct {
	path  string
	typ   *rtl.Type // nil if the net has none
	net   rtl.NetID
	lo, w int
}

// types finds the types of a design by name.
type types map[string]*rtl.Type

func typesOf(d *rtl.Design) types {
	t := types{}
	for i := range d.Types {
		t[d.Types[i].Name] = &d.Types[i]
	}
	return t
}

// fields returns the parts of net id, most significant first.
func (t types) fields(m *rtl.Module, id rtl.NetID) []field {
	n := m.Net(id)
	var out []field
	var walk func(path string, x *rtl.Type, end int)
	walk = func(path string, x *rtl.Type, end int) {
		if len(out) >= maxFields {
			return
		}
		if x != nil && x.Kind == rtl.RecordType {
			for _, f := range x.Fields {
				if y := t[f.Type]; y != nil {
					walk(path+"."+f.Name, y, end)
					end -= y.Width
				}
			}
			return
		}
		if x != nil && x.Kind == rtl.ArrayType {
			if e := t[x.Elem]; e != nil && e.Kind != rtl.LogicType &&
				e.Kind != rtl.BitType {
				for i := range x.Elems() {
					if len(out) >= maxFields {
						return
					}
					at := x.Left + i
					if x.Downto {
						at = x.Left - i
					}
					walk(path+"("+strconv.FormatInt(at, 10)+")", e, end)
					end -= e.Width
				}
				return
			}
		}
		w := n.Width
		if x != nil {
			w = x.Width
		}
		out = append(out, field{path, x, id, end - w, w})
	}
	walk(n.Name, t[n.Type], n.Width)
	return out
}

func (f field) sig() rtl.Sig {
	return rtl.Sig{{Net: f.net, Lo: f.lo, Width: f.w}}
}

// A state is a field that one register holds: bits lo to lo+w-1 of the
// output of cell reg.
type state struct {
	field
	reg rtl.CellID
	at  int
}

// states returns the fields of the module's VHDL objects that registers
// hold, each register bit once: the register's own net first, then the
// first that is assigned from it.
func (x *index) states(t types) []state {
	type key struct {
		reg   rtl.CellID
		at, w int
	}
	at := map[key]int{}
	var out []state
	for i := 1; i < len(x.m.Nets); i++ {
		n := &x.m.Nets[i]
		if n.Name == "" || generated(n.Name) && n.Type == "" {
			continue
		}
		for _, f := range t.fields(x.m, rtl.NetID(i)) {
			s := x.r.Sig(f.sig())
			if len(s) != 1 || s[0].Net == 0 {
				continue
			}
			id := x.driver[s[0].Net]
			if id == 0 || x.m.Cell(id).Kind != rtl.Dff {
				continue
			}
			k := key{id, s[0].Lo, f.w}
			st := state{f, id, s[0].Lo}
			if j, ok := at[k]; !ok {
				at[k] = len(out)
				out = append(out, st)
			} else if out[j].net != x.m.Cell(id).Y &&
				f.net == x.m.Cell(id).Y {
				out[j] = st
			}
		}
	}
	return out
}

// q returns the register bits that hold s.
func (x *index) q(s state) rtl.Sig {
	return rtl.Sig{{Net: x.m.Cell(s.reg).Y, Lo: s.at, Width: s.w}}
}

// BitName returns how the VHDL writes bit b of a named net: "cnt(3)",
// "ctrl.state(0)" for bit 0 of the code of a scalar, "" for a net of
// the lowering's own.
func BitName(d *rtl.Design, m *rtl.Module, b rtl.SigBit) string {
	if b.Net == 0 || generated(m.Net(b.Net).Name) {
		return ""
	}
	return typesOf(d).bitName(m, b)
}

func (t types) bitName(m *rtl.Module, b rtl.SigBit) string {
	for _, f := range t.fields(m, b.Net) {
		if b.Bit < f.lo || b.Bit >= f.lo+f.w {
			continue
		}
		i := int64(b.Bit - f.lo)
		switch {
		case f.w == 1 && (f.typ == nil || f.typ.Kind != rtl.ArrayType):
			return f.path
		case f.typ != nil && f.typ.Kind == rtl.ArrayType &&
			f.typ.Downto:
			i += f.typ.Right
		case f.typ != nil && f.typ.Kind == rtl.ArrayType:
			i = f.typ.Right - i
		}
		return f.path + "(" + strconv.FormatInt(i, 10) + ")"
	}
	return m.Net(b.Net).Name
}
