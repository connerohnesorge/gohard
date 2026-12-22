package ide

import (
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/elab"
	"github.com/connerohnesorge/gohard/v2/internal/server"
	"github.com/connerohnesorge/gohard/v2/internal/sim"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// waves relates the signals of the trace t of d to the source and to
// the processes that drive and read them (#76): what Surfer asks a
// client for with goto_declaration, add_drivers and add_loads. A process
// drives and reads nets, so a port of one instance and the signal it is
// associated with have the same drivers and loads; the names given are
// those the process itself uses.
// uri gives the document of a source path.
func waves(d *elab.Design, t *trace.Trace,
	uri func(path string) (string, bool),
) *server.Waves {
	m := d.Model
	nets, err := m.Nets()
	if err != nil {
		return nil // the kernel ran, so it has nets
	}
	design, targets := m.TraceDesign()
	// order is the index in design.Signals of each signal of t.
	order := slices.Repeat([]int{-1}, len(t.Signals))
	index := make(map[string]int, len(t.Signals))
	for i, s := range t.Signals {
		index[s.Path] = i
	}
	for j, s := range design.Signals {
		if i, ok := index[s.Path]; ok {
			order[i] = j
		}
	}

	w := &server.Waves{
		Signals:   make([]server.WaveSignal, len(t.Signals)),
		Processes: make([]server.WaveProcess, len(m.Processes)),
	}
	size := 0
	for _, ns := range nets {
		for _, n := range ns {
			size = max(size, int(n)+1)
		}
	}
	of := func(g sim.Target) []int32 {
		ns := nets[g.Sig]
		if g.N < 0 {
			return ns[min(g.First, len(ns)):]
		}
		return ns[min(g.First, len(ns)):min(g.First+g.N, len(ns))]
	}
	drivers, loads := make([][]int, size), make([][]int, size)
	// The trace signals of each model signal, by index of w.Signals.
	recorded := make([][]int, len(m.Signals))
	for i, j := range order {
		w.Signals[i].Path = t.Signals[i].Path
		if j < 0 {
			continue
		}
		g := targets[j].Target
		recorded[g.Sig] = append(recorded[g.Sig], i)
		src := m.Signals[g.Sig].Src
		if u, ok := uri(src.Path); ok {
			w.Signals[i].URI = u
			w.Signals[i].Span = server.Span{Start: src.Start,
				End: src.End}
		}
	}
	// touch marks the nets of the parts gs as used by process p and
	// returns the trace signals the parts overlap.
	touch := func(p int, gs []sim.Target, by [][]int) []int {
		var out []int
		for _, g := range gs {
			for m.Signals[g.Sig].Implicit != sim.ImplicitNone {
				g = sim.Whole(m.Signals[g.Sig].Prefix)
			}
			for _, n := range of(g) {
				if k := len(by[n]); k == 0 || by[n][k-1] != p {
					by[n] = append(by[n], p)
				}
			}
			end := g.First + g.N
			if g.N < 0 {
				end = len(nets[g.Sig])
			}
			for _, i := range recorded[g.Sig] {
				r := targets[order[i]].Target
				if r.First < end && g.First < r.First+r.N {
					out = append(out, i)
				}
			}
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	reads := d.Reads()
	for p := range m.Processes {
		w.Processes[p] = server.WaveProcess{Path: m.Processes[p].Path,
			Reads:  touch(p, reads[p], loads),
			Drives: touch(p, m.Processes[p].Drivers, drivers)}
	}
	for i, j := range order {
		if j < 0 {
			continue
		}
		var ds, ls []int
		w.Signals[i].Nets = of(targets[j].Target)
		for _, n := range w.Signals[i].Nets {
			ds, ls = append(ds, drivers[n]...), append(ls, loads[n]...)
		}
		slices.Sort(ds)
		slices.Sort(ls)
		w.Signals[i].Drivers = slices.Compact(ds)
		w.Signals[i].Loads = slices.Compact(ls)
	}
	return w
}
