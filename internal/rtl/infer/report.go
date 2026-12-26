package infer

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// A Report lists the hardware that a design was inferred to be, through
// its hierarchy.
type Report struct {
	Top   string
	Items []Item // sorted by path, then kind
	// Unused is the number of register bits that no output depends on:
	// mapping removes them.
	Unused int
}

// An Item is one register, latch, memory or shape.
type Item struct {
	// Kind is "register", "latch", "memory", "fsm", "counter", "shift"
	// or "macc".
	Kind string
	Path string // of the VHDL object below the top
	Text string
	Bits int // of registers and latches: those in use
	Srcs []rtl.Span
}

// maxReport bounds the nets and cells of the flat design.
const maxReport = 20_000_000

// Collect reports on the design below d.Top. text is Describer.Text.
func Collect(d *rtl.Design, text func(rtl.Span) string) (*Report,
	error,
) {
	flat, err := rtl.Flatten(d, d.Top, maxReport)
	if err != nil {
		return nil, err
	}
	m := flat.Module(flat.Top)
	z := NewDescriber(flat, m)
	z.Text = text
	used := live(z.x)
	out := &Report{Top: d.Top}
	add := func(kind, path, text string, bits int, srcs []rtl.Span) {
		// Logic is named by its source text.
		if i := strings.Index(path, "$"); i >= 0 {
			if s := z.logic(srcs); s != "logic" {
				path = path[:i] + strings.TrimSuffix(s, ";")
			}
		}
		out.Items = append(out.Items, Item{kind, path, text, bits, srcs})
	}
	for i := 1; i < len(m.Cells); i++ {
		c := m.Cell(rtl.CellID(i))
		switch c.Kind {
		case rtl.Dff, rtl.Latch:
			bits := 0
			for k := range m.Net(c.Y).Width {
				if used[rtl.SigBit{Net: c.Y, Bit: k}] {
					bits++
				}
			}
			if c.Kind == rtl.Dff {
				out.Unused += m.Net(c.Y).Width - bits
			}
			if bits == 0 {
				continue
			}
			f := field{path: m.Net(c.Y).Name, typ: z.t[m.Net(c.Y).Type],
				net: c.Y, w: m.Net(c.Y).Width}
			kind := "latch"
			if c.Kind == rtl.Dff {
				kind = "register"
			}
			head := []string{kind, plural(f.w, "bit")}
			if bits < f.w {
				head[1] += fmt.Sprintf(" (%d used)", bits)
			}
			if c.Kind == rtl.Dff {
				head = append(head, z.clock(c.Reg.Clock, c.Reg.ClockNeg))
			}
			add(kind, f.path, strings.Join(append(head,
				z.control(rtl.CellID(i), f, 0)...), ", "), bits, c.Srcs)
		case rtl.Mem:
			if len(c.Mem.Reads) > 0 {
				add("memory", c.Name, memoryText(c.Mem), 0, c.Srcs)
			}
		}
	}
	for i := range m.Notes {
		if s := noteText(&m.Notes[i]); s != "" {
			add(m.Notes[i].Kind, m.Notes[i].Subject, s, 0,
				m.Notes[i].Srcs)
		}
	}
	slices.SortStableFunc(out.Items, func(a, b Item) int {
		return cmp.Or(strings.Compare(a.Path, b.Path),
			strings.Compare(a.Kind, b.Kind),
			strings.Compare(a.Text, b.Text))
	})
	return out, nil
}

// live returns the register and logic bits that an output, a black box,
// a bus or a property depends on.
func live(x *index) map[rtl.SigBit]bool {
	seen := map[rtl.SigBit]bool{}
	mems := map[rtl.NetID]bool{}
	written := map[rtl.CellID]bool{}
	var work []rtl.SigBit
	bit := func(b rtl.SigBit) {
		if b = x.r.Bit(b); b.Net != 0 && !seen[b] {
			seen[b] = true
			work = append(work, b)
		}
	}
	sig := func(s rtl.Sig) {
		for _, b := range s.Bits() {
			bit(b)
		}
	}
	for _, p := range x.m.Ports {
		if p.Dir != rtl.In {
			sig(x.m.Sig(p.Net))
		}
	}
	for i := 1; i < len(x.m.Cells); i++ {
		c := &x.m.Cells[i]
		if c.Kind == rtl.Inst || c.Kind == rtl.Tribuf ||
			c.Kind.Property() {
			c.Inputs(func(_ string, s *rtl.Sig) { sig(*s) })
		}
	}
	for len(work) > 0 {
		b := work[len(work)-1]
		work = work[:len(work)-1]
		id := x.driver[b.Net]
		if id == 0 {
			continue
		}
		c := x.m.Cell(id)
		switch {
		case c.Reg != nil:
			r := c.Reg
			sig(r.Clock)
			sig(r.En)
			sig(r.Rst)
			sig(r.D.Slice(b.Bit, 1))
			sig(r.Load.Slice(b.Bit, 1))
		case c.Mem != nil:
			if mems[b.Net] {
				continue
			}
			mems[b.Net] = true
			for i := range c.Mem.Reads {
				if r := &c.Mem.Reads[i]; r.Data == b.Net {
					sig(r.Addr)
					sig(r.Clock)
					sig(r.En)
					sig(r.Rst)
				}
			}
			if !written[id] {
				written[id] = true
				for i := range c.Mem.Writes {
					w := &c.Mem.Writes[i]
					sig(w.Addr)
					sig(w.Data)
					sig(w.En)
					sig(w.Clock)
				}
			}
		default:
			x.m.BitDeps(c, b.Net, b.Bit, bit)
		}
	}
	return seen
}

// Bits returns the sum of the bits of the items of a kind.
func (r *Report) Bits(kind string) (items, bits int) {
	for i := range r.Items {
		if r.Items[i].Kind == kind {
			items++
			bits += r.Items[i].Bits
		}
	}
	return items, bits
}

// kindNames are the kinds of a Report in the order of its summary.
var kindNames = []struct{ kind, name string }{
	{"register", "register"}, {"latch", "latch"},
	{"memory", "memory"}, {NoteFSM, "state machine"},
	{NoteMacc, "multiplier"}, {NoteCounter, "counter"},
	{NoteShift, "shift register"},
}

// Summary is one line of counts.
func (r *Report) Summary() string {
	var parts []string
	for _, k := range kindNames {
		n, bits := r.Bits(k.kind)
		if n == 0 {
			continue
		}
		name := k.name
		switch {
		case n == 1:
		case name == "latch":
			name = "latches"
		case name == "memory":
			name = "memories"
		default:
			name += "s"
		}
		s := fmt.Sprintf("%d %s", n, name)
		if bits > 0 {
			s += " (" + plural(bits, "bit") + ")"
		}
		parts = append(parts, s)
	}
	if len(parts) == 0 {
		return "logic only"
	}
	return strings.Join(parts, ", ")
}

// Format writes the report as text: the summary, then a line for each
// item with its place, which place returns.
func (r *Report) Format(place func(rtl.Span) string) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s\n", r.Top, r.Summary())
	if r.Unused > 0 {
		fmt.Fprintf(&b, "%s of registers without a use\n",
			plural(r.Unused, "bit"))
	}
	for _, i := range r.Items {
		at := ""
		if len(i.Srcs) > 0 && place != nil {
			if at = place(i.Srcs[0]); at != "" {
				at = " (" + at + ")"
			}
		}
		fmt.Fprintf(&b, "%s: %s%s\n", i.Path, i.Text, at)
	}
	return []byte(b.String())
}
