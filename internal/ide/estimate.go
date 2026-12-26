package ide

import (
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/connerohnesorge/gohard/v3/internal/parts"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/server"
	"github.com/connerohnesorge/gohard/v3/internal/techmap"
)

// Estimates of the logic cells in the lenses (#99): the technology
// mapper runs on the top of each target that has an iCE40 part it knows,
// after the synthesis and apart from it. What a module takes is what the
// cells of its instances in the mapped top come to, so that the numbers
// of a design add up; no module is mapped alone.

// An estimate is what one top maps to. It is immutable.
type estimate struct {
	design *rtl.Design
	device techmap.Device
	// failed: the design does not fit the device or has no equivalent.
	failed bool
	depth  int
	// of has the cells of each instance of a module, those of the
	// instances in it included.
	of map[string][]amounts
}

// The amounts of an estimate.
const (
	eLUTs = iota
	eFFs
	eCarries
	eRAMs
	eDSPs
)

// iCE40 returns the device of the mapper for a part.
func iCE40(p parts.Part) (techmap.Device, bool) {
	if p.Family != parts.ICE40 {
		return 0, false
	}
	for _, d := range []techmap.Device{techmap.UP5K, techmap.HX1K,
		techmap.HX8K} {
		if d.String() == p.Device {
			return d, true
		}
	}
	return 0, false
}

// wanted returns the tops to map, as estimates without a result: those
// of the targets, in the order of their names.
func (h *Hardware) wanted() []estimate {
	var out []estimate
	for _, t := range h.targets {
		dev, ok := iCE40(t.Part)
		if !ok || t.Entity == nil {
			continue
		}
		name := string(t.Entity.Library) + "." + string(t.Entity.Name)
		for _, x := range h.Tops {
			if x.Name != name || x.Design == nil ||
				slices.ContainsFunc(out, func(e estimate) bool {
					return e.design == x.Design && e.device == dev
				}) {
				continue
			}
			out = append(out, estimate{design: x.Design, device: dev})
		}
	}
	return out
}

// Estimate implements server.Synthesizer.
func (a *Analyzer) Estimate(hw *server.Snapshot) server.Task[bool] {
	return server.Chain(a.last(hw), func(h *Hardware) server.Task[bool] {
		ws := h.wanted()
		a.mu.Lock()
		old := a.estimates
		a.mu.Unlock()
		if slices.EqualFunc(ws, old, func(w, o estimate) bool {
			return w.design == o.design && w.device == o.device
		}) {
			return server.Done(false)
		}
		return a.estimate(ws, old, nil)
	})
}

// estimate maps the designs ws, one part of the work per slice, and
// keeps those that are in old. done has the results so far.
func (a *Analyzer) estimate(ws, old, done []estimate) server.Task[bool] {
	if len(done) == len(ws) {
		return server.TaskFunc[bool](func(int) server.Slice[bool] {
			a.mu.Lock()
			a.estimates = done
			a.mu.Unlock()
			return server.Slice[bool]{Done: true, Value: true}
		})
	}
	w := ws[len(done)]
	next := func(e estimate) server.Task[bool] {
		return a.estimate(ws, old, append(slices.Clip(done), e))
	}
	for _, o := range old {
		if o.design == w.design && o.device == w.device {
			return next(o)
		}
	}
	m := &mapping{m: techmap.Start(w.design,
		techmap.Options{Device: w.device})}
	var step func(n int) server.Task[bool]
	step = func(n int) server.Task[bool] {
		return server.TaskFunc[bool](func(int) server.Slice[bool] {
			s := server.Slice[bool]{Report: &server.Report{
				Message: "estimating the logic cells", Percentage: -1}}
			if m.step(n) {
				s.Next = step(n + 1)
			} else {
				s.Next = next(m.result(w))
			}
			return s
		})
	}
	return step(0)
}

// A mapping shares the steps of the mapper between the copies of a task:
// step n runs once, whichever copy asks first.
type mapping struct {
	mu   sync.Mutex
	m    *techmap.Mapping
	n    int // steps done
	last bool
}

// step runs step n if it did not run and reports whether there is one
// after it.
func (m *mapping) step(n int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if n == m.n && !m.last {
		m.n++
		m.last = !m.m.Step()
	}
	return !m.last || n < m.n-1
}

func (m *mapping) result(e estimate) estimate {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, r, err := m.m.Result()
	if err != nil {
		e.failed = true
		return e
	}
	e.depth = r.Timing.Depth
	e.of = share(e.design, d.Module(d.Top))
	return e
}

// share counts the primitives of the netlist flat for every instance in
// d they come from. A LUT that joins logic of several counts for the
// one it is named after.
func share(d *rtl.Design, flat *rtl.Module) map[string][]amounts {
	type instance struct {
		module string
		up     int // the instance it is in, -1 for the top
	}
	all := []instance{{d.Top, -1}}
	at := map[string]int{"": 0}
	var walk func(m *rtl.Module, path string, up int)
	walk = func(m *rtl.Module, path string, up int) {
		for i := 1; i < len(m.Cells); i++ {
			c := &m.Cells[i]
			if c.Inst == nil {
				continue
			}
			sub := d.Module(c.Inst.Of)
			if sub == nil || sub.Kind != rtl.Logic {
				continue
			}
			p := c.Name
			if path != "" {
				p = path + "." + p
			}
			at[p] = len(all)
			all = append(all, instance{sub.Name, up})
			walk(sub, p, at[p])
		}
	}
	if m := d.Module(d.Top); m != nil {
		walk(m, "", 0)
	}
	counts := make([]amounts, len(all))
	for i := range flat.Cells {
		c := &flat.Cells[i]
		if c.Inst == nil {
			continue
		}
		var k int
		switch of := c.Inst.Of; {
		case of == "SB_LUT4":
			k = eLUTs
		case of == "SB_CARRY":
			k = eCarries
		case of == "SB_MAC16":
			k = eDSPs
		case strings.HasPrefix(of, "SB_DFF"):
			k = eFFs
		case strings.HasPrefix(of, "SB_RAM40_4K"):
			k = eRAMs
		default:
			continue
		}
		s := c.Scope
		n, ok := at[s]
		for !ok {
			s = s[:max(strings.LastIndexByte(s, '.'), 0)]
			n, ok = at[s]
		}
		for ; n >= 0; n = all[n].up {
			counts[n][k]++
		}
	}
	out := map[string][]amounts{}
	for i, x := range all {
		out[x.module] = append(out[x.module], counts[i])
	}
	return out
}

// estimated words what the modules ms take on the first target they are
// in, "" if that is not known.
func estimated(es []estimate, ms []place) string {
	for _, e := range es {
		var as []amounts
		top := false
		for _, p := range ms {
			if p.d == e.design {
				as = append(as, e.of[p.m.Name]...)
				top = top || p.m.Name == p.d.Top
			}
		}
		if len(as) == 0 {
			continue
		}
		s := spreadOf(as)
		out := "estimate for iCE40 " + strings.ToUpper(e.device.String()) +
			": " + s.count(eLUTs, "LUT4", "LUT4") + ", " +
			s.count(eFFs, "FF", "FF")
		if s.hi[eRAMs] > 0 {
			out += ", " + s.count(eRAMs, "BRAM", "BRAM")
		}
		if s.hi[eDSPs] > 0 {
			out += ", " + s.count(eDSPs, "DSP", "DSP")
		}
		if s.hi[eCarries] > 0 {
			out += ", " + s.count(eCarries, "carry", "carries")
		}
		if top {
			out += ", depth " + strconv.Itoa(e.depth)
		}
		return out
	}
	return ""
}
