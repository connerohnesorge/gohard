package ide

import (
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/parser"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/server"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/synth"
)

// Hardware is what the design tops of an analysis synthesize to (#97).
// It is immutable.
type Hardware struct {
	*Analysis
	// Tops are the design tops, in the order of synth.Tops.
	Tops []Top
	// world is the analysis without the regions that pragmas switch off
	// for synthesis: Analysis.Result if there are none.
	world *sema.Result
}

// A Top is one synthesized design top.
type Top struct {
	Name string // "lib.entity"
	// Design is nil if the top is no hardware.
	Design      *rtl.Design
	Diagnostics []diag.Diagnostic
	// units are what the result depends on: the design units below the
	// top, by identity. sema keeps a unit that an edit cannot change.
	units []*sema.Unit
}

// Hardware returns the task that synthesizes the design tops of snap,
// one per slice after the analysis. It reuses the tops of the results
// before that the edits since then cannot change.
func (a *Analyzer) Hardware(snap *server.Snapshot,
) server.Task[*Hardware] {
	return server.Chain(a.Analysis(snap),
		func(an *Analysis) server.Task[*Hardware] {
			if h := a.hardwareOf(an.key); h != nil {
				return server.Done(h.at(an))
			}
			h := &Hardware{Analysis: an}
			if an.Result == nil || an.failed() {
				return server.Done(a.keep(h))
			}
			return server.TaskFunc[*Hardware](
				func(int) server.Slice[*Hardware] {
					a.phase("synthesis")
					h.world = a.synthWorld(an)
					cfg := Config(an.Snap)
					tops := synth.Tops(h.world,
						cfg.Simulation.Testbenches)
					return server.Slice[*Hardware]{
						Next:   a.top(h, tops, 0),
						Report: synthReport(0, len(tops))}
				})
		})
}

func synthReport(i, n int) *server.Report {
	return &server.Report{Message: "synthesizing",
		Percentage: 100 * i / max(n, 1)}
}

// failed reports whether the analysis has an error: there is no design
// to synthesize then.
func (an *Analysis) failed() bool {
	for _, fd := range an.Diagnostics {
		if slices.ContainsFunc(fd.Diagnostics, func(g diag.Diagnostic) bool {
			return g.Severity == diag.Error
		}) {
			return true
		}
	}
	return false
}

func (h *Hardware) at(an *Analysis) *Hardware {
	c := *h
	c.Analysis = an
	return &c
}

func (a *Analyzer) hardwareOf(key string) *Hardware {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.hardware != nil && a.hardware.key == key {
		return a.hardware
	}
	return nil
}

func (a *Analyzer) keep(h *Hardware) *Hardware {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.hardware = h
	return h
}

// synthWorld analyzes the project as synthesis sees it.
func (a *Analyzer) synthWorld(an *Analysis) *sema.Result {
	cfg := Config(an.Snap)
	in := sema.Input{Config: cfg, ToolVersion: a.opts.ToolVersion,
		Jobs: a.opts.Jobs, Limit: a.opts.Limit}
	changed := false
	popts := parser.FromConfig(cfg, a.opts.ToolVersion)
	a.mu.Lock()
	old := a.stripped
	a.mu.Unlock()
	trees := map[string]*parser.Result{}
	for _, d := range Files(an.Snap) {
		src := sema.Source{Path: d.Rel, Text: d.Text()}
		if f, ok := an.Result.File(d.Rel); ok {
			src.Parse = f.Parse
		}
		if t := synth.Strip(src.Text); string(t) != string(src.Text) {
			changed = true
			k := hash(cfg.Identity(), t)
			if src.Text, src.Parse = t, old.trees[k]; src.Parse == nil {
				src.Parse = parser.Parse(t, popts)
			}
			trees[k] = src.Parse
		}
		in.Files = append(in.Files, src)
	}
	if !changed {
		return an.Result
	}
	in.Prev = old.result
	r := sema.Analyze(in)
	a.mu.Lock()
	a.stripped = strippedWorld{r, trees}
	a.mu.Unlock()
	return r
}

// strippedWorld is the analysis of synthWorld that the next one reuses.
type strippedWorld struct {
	result *sema.Result
	trees  map[string]*parser.Result // by configuration and text
}

// top returns the task that synthesizes tops[i:] and finishes h.
func (a *Analyzer) top(h *Hardware, tops []string, i int,
) server.Task[*Hardware] {
	return server.TaskFunc[*Hardware](func(int) server.Slice[*Hardware] {
		if i >= len(tops) {
			a.phase("synthesized")
			return server.Slice[*Hardware]{Done: true, Value: a.keep(h)}
		}
		next := *h
		next.Tops = append(slices.Clip(h.Tops), a.synthesize(h, tops[i]))
		return server.Slice[*Hardware]{Next: a.top(&next, tops, i+1),
			Report: synthReport(i+1, len(tops))}
	})
}

func (a *Analyzer) synthesize(h *Hardware, name string) Top {
	cfg := Config(h.Snap)
	e := simrun.Env{ToolVersion: a.opts.ToolVersion}
	if a.opts.Files != nil && h.Snap.Root != "" {
		e.Root, e.FS = h.Snap.Root, newReadOnce(a.opts.Files)
	}
	d, ds := synth.Elaborate(h.world, synth.Options{Top: name,
		BlackBoxes: cfg.Synth.BlackBoxes,
		StepBudget: cfg.Synth.StepBudget,
		Env: simrun.Constants(simrun.Options{Result: h.world,
			Sim: cfg.Simulation, Env: e})})
	return Top{Name: name, Design: d, Diagnostics: ds}
}
