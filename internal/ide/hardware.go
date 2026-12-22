package ide

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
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
	// Broken are the errors of world: then there are no tops.
	Broken []diag.Diagnostic
}

// A Top is one synthesized design top.
type Top struct {
	Name string // "lib.entity"
	// Design is nil if the top is no hardware.
	Design      *rtl.Design
	Diagnostics []diag.Diagnostic
	// deps are the design units the result depends on; sema keeps a
	// unit that an edit cannot change. nil if the result depends on
	// more: a file that the design reads.
	deps []*sema.Unit
}

// Hardware returns the task that synthesizes the design tops of snap,
// one per slice after the analysis. It keeps the tops of the last
// result that depend on nothing that changed since.
func (a *Analyzer) Hardware(snap *server.Snapshot,
) server.Task[*Hardware] {
	return server.Chain(a.Analysis(snap),
		func(an *Analysis) server.Task[*Hardware] {
			if h := a.hardwareOf(an.key); h != nil {
				return server.Done(h.at(an))
			}
			h := &Hardware{Analysis: an, world: an.Result}
			if an.Result == nil || failed(diagnostics(an)) {
				return server.Done(h)
			}
			return server.TaskFunc[*Hardware](
				func(int) server.Slice[*Hardware] {
					a.phase("synthesis")
					return a.start(h)
				})
		})
}

// start prepares the synthesis of h.
func (a *Analyzer) start(h *Hardware) server.Slice[*Hardware] {
	cfg := Config(h.Snap)
	h.world = a.synthWorld(h.Analysis)
	tree := hier.Build(h.world, hier.Options{})
	if h.world != h.Result {
		// Taking the regions away may break the rest. Warnings are only
		// about names that are gone.
		for _, g := range slices.Concat(h.world.Diagnostics,
			tree.Diagnostics) {
			if g.Severity == diag.Error {
				h.Broken = append(h.Broken, g)
			}
		}
	}
	if len(h.Broken) > 0 {
		return server.Slice[*Hardware]{Done: true, Value: a.keep(h)}
	}
	tops := synth.TopsOf(tree, cfg.Simulation.Testbenches)
	return server.Slice[*Hardware]{Next: a.top(h, tops, 0),
		Report: synthReport(0, len(tops))}
}

func synthReport(i, n int) *server.Report {
	return &server.Report{Message: "synthesizing",
		Percentage: 100 * i / max(n, 1)}
}

func diagnostics(an *Analysis) []diag.Diagnostic {
	var out []diag.Diagnostic
	for _, fd := range an.Diagnostics {
		out = append(out, fd.Diagnostics...)
	}
	return out
}

func failed(ds []diag.Diagnostic) bool {
	return slices.ContainsFunc(ds, func(g diag.Diagnostic) bool {
		return g.Severity == diag.Error
	})
}

func (h *Hardware) at(an *Analysis) *Hardware {
	c := *h
	c.Analysis = an
	return &c
}

func (a *Analyzer) hardwareOf(key string) *Hardware {
	a.mu.Lock()
	defer a.mu.Unlock()
	h := a.hardware
	if h == nil || h.key != key || slices.ContainsFunc(h.Tops,
		func(t Top) bool { return t.deps == nil }) {
		return nil
	}
	return h
}

func (a *Analyzer) keep(h *Hardware) *Hardware {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.hardware = h
	return h
}

// last is the hardware of the snapshot hw, which the editor shows: that
// of the last Synthesis. A request that synthesized a newer text since
// (StateMachines) must not make the next hovers do the old one again.
func (a *Analyzer) last(hw *server.Snapshot) server.Task[*Hardware] {
	a.mu.Lock()
	hs := []*Hardware{a.shown, a.hardware}
	a.mu.Unlock()
	for _, h := range hs {
		if h != nil && h.Snap == hw {
			return server.Done(h)
		}
	}
	return a.Hardware(hw)
}

// synthWorld analyzes the project as synthesis sees it.
func (a *Analyzer) synthWorld(an *Analysis) *sema.Result {
	cfg := Config(an.Snap)
	in := sema.Input{Config: cfg, ToolVersion: a.opts.ToolVersion,
		Jobs: a.opts.Jobs, Limit: a.opts.Limit}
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
		if t := synth.Strip(src.Text); !bytes.Equal(t, src.Text) {
			k := hash(cfg.Identity(), t)
			if src.Text, src.Parse = t, old.trees[k]; src.Parse == nil {
				src.Parse = parser.Parse(t, popts)
			}
			trees[k] = src.Parse
		}
		in.Files = append(in.Files, src)
	}
	if len(trees) == 0 {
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
	deps := reached(h.world, name)
	a.mu.Lock()
	old := a.hardware
	a.mu.Unlock()
	if old != nil && old.Snap.Root == h.Snap.Root &&
		sameConfig(old.Snap, h.Snap) {
		for _, t := range old.Tops {
			if t.Name == name && t.deps != nil &&
				slices.Equal(t.deps, deps) {
				return t
			}
		}
	}
	e := simrun.Env{ToolVersion: a.opts.ToolVersion}
	var files *readOnce
	if a.opts.Files != nil && h.Snap.Root != "" {
		files = newReadOnce(a.opts.Files)
		e.Root, e.FS = h.Snap.Root, files
	}
	d, ds := synth.Elaborate(h.world, synth.Options{Top: name,
		BlackBoxes: cfg.Synth.BlackBoxes,
		StepBudget: cfg.Synth.StepBudget, Text: h.text,
		Env: simrun.Constants(simrun.Options{Result: h.world,
			Sim: cfg.Simulation, Env: e})})
	t := Top{Name: name, Design: d, Diagnostics: ds, deps: deps}
	if files != nil && files.used() {
		t.deps = nil
	}
	return t
}

func sameConfig(a, b *server.Snapshot) bool {
	x, y := Config(a), Config(b)
	return bytes.Equal(x.Identity(), y.Identity())
}

// text is the text of a file with its synthesis-off regions.
func (an *Analysis) text(path string) []byte {
	if f, ok := an.Result.File(path); ok {
		return f.Text
	}
	return nil
}

// reached returns the units that the design below the entity called
// name ("lib.entity") can depend on, by index: what they name, and the
// secondary units of each.
func reached(r *sema.Result, name string) []*sema.Unit {
	type key struct{ lib, of sema.Key }
	secondary := map[key][]*sema.Unit{}
	entities := map[sema.Key][]*sema.Unit{}
	var work []*sema.Unit
	for _, u := range r.AllUnits() {
		if u.Kind == sema.UnitEntity {
			entities[u.Name] = append(entities[u.Name], u)
		}
		if u.Of != "" {
			k := key{u.Library, u.Of}
			secondary[k] = append(secondary[k], u)
		}
		if u.Kind == sema.UnitEntity && strings.EqualFold(
			string(u.Library)+"."+string(u.Name), name) {
			work = append(work, u)
		}
	}
	seen := map[*sema.Unit]bool{}
	for len(work) > 0 {
		u := work[len(work)-1]
		work = work[:len(work)-1]
		if u == nil || seen[u] {
			continue
		}
		seen[u] = true
		work = append(work, u.Deps...)
		if u.Of == "" {
			work = append(work, secondary[key{u.Library, u.Name}]...)
		}
		for _, d := range u.Decls {
			if d.Kind == sema.DeclComponent {
				// It may be bound by name, which is no dependency.
				work = append(work, entities[d.Name]...)
			}
		}
	}
	out := []*sema.Unit{}
	for _, u := range r.AllUnits() {
		if seen[u] {
			out = append(out, u)
		}
	}
	return out
}

// Check returns the diagnostics of gohard check --synth.
func (h *Hardware) Check() []diag.Diagnostic {
	ds := diagnostics(h.Analysis)
	ds = append(ds, h.Broken...)
	seen := map[string]bool{}
	for _, t := range h.Tops {
		ds = synth.Supersedes(ds, t.Diagnostics,
			synth.Covers(h.world, t.Design))
	}
	for _, t := range h.Tops {
		for _, g := range t.Diagnostics {
			// Tops share units: each finding once.
			if k := fmt.Sprintf("%+v", g); !seen[k] {
				seen[k] = true
				ds = append(ds, g)
			}
		}
	}
	return diag.Normalize(ds)
}

// Synthesis implements server.Synthesizer.
func (a *Analyzer) Synthesis(snap *server.Snapshot,
) server.Task[*server.Synthesis] {
	return server.Chain(a.Hardware(snap),
		func(h *Hardware) server.Task[*server.Synthesis] {
			a.mu.Lock()
			a.shown = h
			a.mu.Unlock()
			if len(h.Tops) == 0 && len(h.Broken) == 0 {
				return server.Done[*server.Synthesis](nil)
			}
			return server.Done(&server.Synthesis{
				Diagnostics: a.implDiagnostics(h.Analysis,
					group(h.Analysis, h.Check()))})
		})
}
