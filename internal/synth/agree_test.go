package synth_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/elab"
	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/env/realenv"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/sim"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/synth"
	"github.com/connerohnesorge/gohard/v2/internal/synth/synthtest"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// A project is the source of a test design.
type project struct {
	files []sema.Source
	libs  []config.Library
	// dir holds the data files, if the design reads any.
	dir string
	// generics of the top.
	generics []hier.Override
	lenient  bool
	// survey ignores errors in the files and compares a run up to the
	// first error of the design.
	survey bool
	// prev is an earlier analysis of the files.
	prev *sema.Result
}

// fs is the file system of the design's data files.
func (p project) fs() env.FS {
	if p.dir == "" {
		return nil
	}
	return realenv.New(realenv.Options{Dir: p.dir}).FS
}

// read adds the files at the paths below the repository, as synthesis
// sees them, to p.
func (p *project) read(tb testing.TB, lib string, paths ...string) {
	tb.Helper()
	for _, f := range paths {
		b, err := os.ReadFile(filepath.Join("../..", f))
		if err != nil {
			tb.Fatal(err)
		}
		p.files = append(p.files, sema.Source{Path: f,
			Text: synth.Strip(b)})
		dir := filepath.ToSlash(filepath.Dir(f))
		if lib == "" || slices.ContainsFunc(p.libs,
			func(l config.Library) bool {
				return slices.ContainsFunc(l.Folders,
					func(x config.Folder) bool { return x.Path == dir })
			}) {
			continue
		}
		i := slices.IndexFunc(p.libs,
			func(l config.Library) bool { return l.Name == lib })
		if i < 0 {
			i = len(p.libs)
			p.libs = append(p.libs, config.Library{Name: lib})
		}
		p.libs[i].Folders = append(p.libs[i].Folders,
			config.Folder{Path: dir})
	}
}

func file(text string) project {
	return project{files: []sema.Source{{Path: "top.vhd",
		Text: []byte(text)}}}
}

func analyze(tb testing.TB, p project) *sema.Result {
	tb.Helper()
	cfg := config.Defaults()
	cfg.Standard, cfg.Libraries = "2008", p.libs
	cfg.Lenient = p.lenient
	r := sema.Analyze(sema.Input{Config: cfg, Jobs: env.Sequential{},
		Files: p.files, Prev: p.prev})
	for _, d := range r.Diagnostics {
		if d.Severity == diag.Error &&
			(!p.survey || d.Path == "synth_tb.vhd") {
			tb.Fatalf("%s:%d: %s %s", d.Path, d.Line, d.Code, d.Message)
		}
	}
	return r
}

func show(ds []diag.Diagnostic) string {
	var b strings.Builder
	for _, d := range ds {
		fmt.Fprintf(&b, "%s:%d:%d: %s: %s\n", d.Path, d.Line, d.Col,
			d.Code, d.Message)
	}
	return b.String()
}

func (p project) options(top string) synth.Options {
	return synth.Options{Top: top, Generics: p.generics,
		Env: elab.InterpOptions{FS: p.fs()}}
}

// lower returns the valid IR of top.
func (p project) lower(tb testing.TB, top string,
) *rtl.Design {
	tb.Helper()
	r := p.prev
	if r == nil {
		r = analyze(tb, p)
	}
	d, ds := synth.Elaborate(r, p.options(top))
	if d == nil {
		tb.Fatalf("%s: no design\n%s", top, show(ds))
	}
	if err := rtl.Validate(d); err != nil {
		tb.Fatalf("%s: %v\n%s", top, err, rtl.Encode(d))
	}
	return d
}

// testbench returns the text of an entity synth_tb that drives d's top
// for n clock cycles.
func testbench(t testing.TB, p project, d *rtl.Design, seed uint64,
	n int,
) string {
	t.Helper()
	tb, err := synthtest.Testbench(d, p.generics, seed, n)
	if err != nil {
		t.Fatal(err)
	}
	return tb
}

// warmUp is the time by which a design has left its reset: values that
// only the simulator knows are accepted until then.
const warmUp = synthtest.WarmUp

// agree simulates d's top with random inputs and replays the run on the
// IR.
func agree(t testing.TB, p project, d *rtl.Design, seed uint64,
	n int, warm trace.Time,
) (*rtl.Agreement, error) {
	t.Helper()
	tr := record(t, p, d, seed, n)
	return replay(tr, d, warm)
}

func record(t testing.TB, p project, d *rtl.Design, seed uint64,
	n int,
) *trace.Trace {
	t.Helper()
	return simulate(t, p, testbench(t, p, d, seed, n))
}

// simulate runs the testbench synth_tb of the text tb.
func simulate(t testing.TB, p project, tb string) *trace.Trace {
	t.Helper()
	p.files = append(slices.Clone(p.files), sema.Source{
		Path: "synth_tb.vhd", Text: []byte(tb)})
	return simulateTop(t, p, "synth_tb")
}

// simulateTop runs the testbench top of p.
func simulateTop(t testing.TB, p project, top string) *trace.Trace {
	t.Helper()
	cfg := config.Defaults()
	cfg.Standard = "2008"
	cfg.Simulation.StopLevel = "failure"
	r := simrun.Run(simrun.Options{Result: analyze(t, p),
		Sim: cfg.Simulation, Testbench: top,
		Env: simrun.Env{FS: p.fs()}})
	if r.Trace == nil || r.Status != sim.Quiet && !p.survey {
		text := p.files[len(p.files)-1].Text
		t.Fatalf("%v: %s\n%s", r.Status, show(r.Diagnostics), text)
	}
	if r.Status != sim.Quiet {
		t.Logf("%v: %s", r.Status, show(r.Diagnostics))
	}
	if c := r.Trace.Changes; r.Status != sim.Quiet && len(c) > 0 {
		// The run stopped within its last step.
		last := c[len(c)-1].Time
		r.Trace.Changes = slices.DeleteFunc(c,
			func(x trace.Change) bool { return x.Time == last })
	}
	return r.Trace
}

func replay(tr *trace.Trace, d *rtl.Design, warm trace.Time) (
	*rtl.Agreement, error,
) {
	return synthtest.Replay(tr, d, warm)
}
