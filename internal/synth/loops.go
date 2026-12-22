package synth

import (
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// maxLoopNames bounds the signals a loop's message names.
const maxLoopNames = 8

// maxLoopSteps bounds the places a loop's message lists, in order.
const maxLoopSteps = 32

// loops reports the combinational loops of the design, through the
// hierarchy: an error each, at the first statement of the loop.
func (d *design) loops(top string) {
	flat, err := rtl.Flatten(d.out, top, maxFlat)
	if err != nil {
		d.stop = true
		d.report(diag.New(diag.SynthBudgetExceeded, "the size of the "+
			"flat design"), site{})
		return
	}
	m := flat.Module(flat.Top)
	loops := m.Loops()
	if len(loops) == 0 {
		return
	}
	named := loopNames(m, loops)
	for _, l := range loops {
		var names []string
		for _, b := range l.Bits {
			if n := named[b]; n != "" && !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
		if len(names) == 0 {
			names = []string{"an expression"}
		}
		if len(names) > maxLoopNames {
			names = append(names[:maxLoopNames], "...")
		}
		g := diag.New(diag.SynthCombLoop, strings.Join(names, ", "))
		srcs := l.Srcs(m)
		if len(srcs) == 0 {
			d.report(g, site{})
			continue
		}
		at := func(s rtl.Span) (span2, int) {
			return span2{Start: s.Start, End: s.End}, int(s.File)
		}
		for _, s := range srcs[1:min(len(srcs), maxLoopSteps)] {
			r, f := at(s)
			g = g.WithRelated(related(d.byID[f], r,
				"the loop goes through here"))
		}
		r, f := at(srcs[0])
		d.reportSpan(g, d.byID[f], r)
	}
}

// loopNames returns the signals that name the bits of loops: a bit's
// own net, or the first that is assigned from it.
func loopNames(m *rtl.Module, loops []rtl.Loop) map[rtl.SigBit]string {
	in := map[rtl.SigBit]bool{}
	for _, l := range loops {
		for _, b := range l.Bits {
			in[b] = true
		}
	}
	r := rtl.NewResolver(m)
	out := map[rtl.SigBit]string{}
	for i := 1; i < len(m.Nets); i++ {
		n := &m.Nets[i]
		// Names with a $ are the lowering's own.
		if n.Name == "" || strings.Contains(n.Name, "$") {
			continue
		}
		for k := range n.Width {
			own := rtl.SigBit{Net: rtl.NetID(i), Bit: k}
			for _, b := range []rtl.SigBit{own, r.Bit(own)} {
				if in[b] && out[b] == "" {
					out[b] = n.Name
				}
			}
		}
	}
	return out
}
