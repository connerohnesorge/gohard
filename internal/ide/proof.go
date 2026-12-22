package ide

import (
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/formal/check"
	"github.com/connerohnesorge/gohard/v2/internal/formal/prove"
	"github.com/connerohnesorge/gohard/v2/internal/repro"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/server"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/synth"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// The Analyzer proves in the editor too (#85, #96), with the code of
// gohard check --formal.
var _ server.Prover = (*Analyzer)(nil)

// proofWords are in every file with something to prove.
var proofWords = regexp.MustCompile(
	`(?i)\b(assert|assume|cover|restrict|severity)\b`)

// topsOnce finds the design tops of an analysis once.
type topsOnce struct {
	once sync.Once
	tops []string
}

// Provable implements server.Prover: the design tops. Those whose files
// have no word of a property are bare.
func (a *Analyzer) Provable(snap *server.Snapshot,
) server.Task[[]server.Testbench] {
	return Query(a, snap, (*Analysis).Provable)
}

// Provable returns the design tops.
func (an *Analysis) Provable() []server.Testbench {
	if an.Result == nil {
		return nil
	}
	cfg := Config(an.Snap)
	an.designs.once.Do(func() {
		an.designs.tops = synth.Tops(an.Result, cfg.Simulation.Testbenches)
	})
	keys, err := json.Marshal([]any{cfg.Formal, cfg.Synth,
		cfg.Simulation, cfg.Targets})
	if err != nil {
		panic(err) // plain data always encodes
	}
	var out []server.Testbench
	for _, name := range an.designs.tops {
		_, short, _ := strings.Cut(name, ".")
		u := an.entity(short)
		files := an.depFiles(u)
		// It depends on the tops of the targets too.
		_, rule := check.Model(cfg, short, an.Result)
		b := server.Testbench{Name: short,
			Deps: hash(append(files, keys, []byte(rule))...)}
		b.Bare = !slices.ContainsFunc(files, proofWords.Match)
		if uri, ok := an.URI(u.File.Path); ok {
			b.URI, b.Span = uri, Span(u.Decl.Span)
		}
		out = append(out, b)
	}
	slices.SortFunc(out, func(x, y server.Testbench) int {
		return strings.Compare(x.Name, y.Name)
	})
	return out
}

// maxEditorBudget bounds the work of each engine for a property.
const maxEditorBudget = 10_000_000

// Prove implements server.Prover.
func (a *Analyzer) Prove(snap *server.Snapshot, top string, quick bool,
) server.Task[server.ProofResult] {
	return server.Chain(a.Analysis(snap),
		func(an *Analysis) server.Task[server.ProofResult] {
			return an.prove(top, quick, a.opts)
		})
}

func (an *Analysis) prove(top string, quick bool, o Options,
) server.Task[server.ProofResult] {
	var all []diag.Diagnostic
	for _, fd := range an.Diagnostics {
		all = append(all, fd.Diagnostics...)
	}
	failed := func(ds []diag.Diagnostic) server.Task[server.ProofResult] {
		return server.Done(server.ProofResult{
			Report: server.NewProofReport(top, nil, ds)})
	}
	if an.Result == nil || slices.ContainsFunc(all, isError) {
		return failed(all)
	}
	cfg := Config(an.Snap)
	res, texts := an.stripped(o)
	w := simrun.Env{ToolVersion: o.ToolVersion}
	if o.Files != nil && an.Snap.Root != "" {
		w.Root, w.FS = an.Snap.Root, newReadOnce(o.Files)
	}
	sim := simrun.Options{Result: res, Sim: cfg.Simulation, Env: w}
	text := func(path string) []byte { return texts[path] }
	d, ds := synth.Elaborate(res, synth.Options{Top: top,
		Properties: true, Antecedents: true, BlackBoxes: cfg.Synth.BlackBoxes,
		StepBudget: cfg.Synth.StepBudget, Text: text,
		Checks: !quick, Env: simrun.Constants(sim)})
	if d == nil || slices.ContainsFunc(ds, func(d diag.Diagnostic) bool {
		// A proof may show that a loop is none.
		return isError(d) && (quick || d.Code != diag.SynthCombLoop)
	}) {
		return failed(append(all, ds...))
	}
	co := check.Options{D: d, Top: top, Config: cfg, Text: text, Sim: sim,
		Checks: !quick,
		Budget: min(cfg.Formal.StepBudget, maxEditorBudget),
		Capped: cfg.Formal.StepBudget > maxEditorBudget}
	if quick {
		co.Depth = int(cfg.Formal.OnSaveDepth)
	}
	// The certificates of gohard check --formal are not used: a recorded
	// session is replayed without the files it had (#29).
	return inSlices(func(pause func(server.Report) bool,
	) server.ProofResult {
		out, rep := an.decide(co, quick, pause)
		if rep == nil || quick {
			return out
		}
		// The findings of synthesis, and those of lint that they replace.
		left := synth.Supersedes(all, ds, synth.Covers(res, d))
		for _, x := range all {
			if !slices.ContainsFunc(left, func(y diag.Diagnostic) bool {
				return reflect.DeepEqual(x, y)
			}) {
				out.Decided = append(out.Decided, x)
			}
		}
		out.Decided = append(out.Decided, ds...)
		out.Run = append(out.Run, rep.Synth(ds)...)
		out.Report.Diagnostics = server.NewProofReport(top, nil,
			out.Run).Diagnostics
		return out
	})
}

// decide proves the properties of co. pause is called now and then, and
// ends the work if it returns false.
func (an *Analysis) decide(co check.Options, quick bool,
	pause func(server.Report) bool,
) (server.ProofResult, *check.Report) {
	at := server.Report{Message: co.Top + ": the assumptions"}
	gone := false
	co.Stop = func() bool {
		gone = gone || !pause(at)
		return gone
	}
	co.Sim.Cancelled = co.Stop
	fail := func(err error) (server.ProofResult, *check.Report) {
		return server.ProofResult{Report: server.NewProofReport(co.Top, nil,
			[]diag.Diagnostic{diag.New(diag.FormalInternal, co.Top,
				err.Error())})}, nil
	}
	r, err := check.Start(co)
	if err != nil {
		return fail(err)
	}
	for i := range r.Len() {
		at = server.Report{Message: co.Top + ": property " +
			strconv.Itoa(i+1) + " of " + strconv.Itoa(r.Len()),
			Percentage: 100 * i / (r.Len() + 1)}
		if co.Stop() {
			return server.ProofResult{}, nil
		}
		if err := r.Settle(i); err != nil {
			return fail(err)
		}
	}
	if gone {
		return server.ProofResult{}, nil
	}
	at = server.Report{Message: co.Top + ": the runs in the simulator",
		Percentage: 100 * r.Len() / (r.Len() + 1)}
	rep, err := r.Report()
	if err != nil {
		return fail(err)
	}
	return an.proved(co.Top, quick, rep), rep
}

func isError(d diag.Diagnostic) bool { return d.Severity == diag.Error }

// stripped is the analysis of the text without what synthesis pragmas
// turn off, and that text.
func (an *Analysis) stripped(o Options) (*sema.Result,
	map[string][]byte,
) {
	in := sema.Input{Config: Config(an.Snap), ToolVersion: o.ToolVersion,
		Jobs: o.Jobs, Limit: o.Limit}
	if in.Jobs == nil {
		in.Jobs = env.Sequential{}
	}
	texts, changed := map[string][]byte{}, false
	for _, d := range Files(an.Snap) {
		text := d.Text()
		s := sema.Source{Path: d.Rel, Text: synth.Strip(text)}
		if string(s.Text) != string(text) {
			changed = true
		} else if f, ok := an.Result.File(d.Rel); ok {
			s.Parse = f.Parse
		}
		texts[d.Rel] = text
		in.Files = append(in.Files, s)
	}
	if !changed {
		return an.Result, texts
	}
	return sema.Analyze(in), texts
}

// topSignals are the signals that the unit of a run declares itself.
func topSignals(t *trace.Trace) []string {
	var out []string
	for _, s := range t.Signals {
		if strings.Count(s.Path, ".") == 1 {
			out = append(out, s.Path)
		}
	}
	return out
}

// proved is what the editor shows of a check.
func (an *Analysis) proved(top string, quick bool, rep *check.Report,
) server.ProofResult {
	out := server.ProofResult{Ran: true}
	for _, f := range rep.Files {
		out.Files = append(out.Files,
			server.ProofFile{Name: f.Name, Data: f.Data})
	}
	for _, f := range rep.Findings {
		p := server.ProvedProperty{ProofState: server.ProofState{
			Name: f.Name, Status: f.Status.String(), Trace: f.Trace}}
		if f.Placed {
			if uri, ok := an.URI(f.At.Path); ok {
				p.URI = uri
				p.Span = server.Span{Start: int(f.Srcs[0].Start),
					End: int(f.Srcs[0].End)}
			}
		}
		if f.Trace != "" && f.Replayed != nil {
			if files, err := trace.Pack(f.Replayed); err == nil {
				p.Replay = strings.TrimSuffix(f.Trace, ".trace") +
					".replay.trace"
				out.Files = append(out.Files,
					server.ProofFile{Name: p.Replay, Trace: &files},
					server.ProofFile{Name: strings.TrimSuffix(p.Replay,
						".trace") + ".repro.json", Repro: &server.ProofRun{
						Testbench: f.Replayed.Header.Testbench,
						Trace: repro.File{Path: f.Trace,
							SHA256: repro.Hash(trace.Encode(
								f.Witness.Trace))}}})
				p.At = f.When
				p.Signals = topSignals(f.Replayed)
			}
		}
		d := f.Diagnostic
		switch f.Status {
		case prove.Proved:
			p.Lens = "✓ proved"
			if f.Vacuous {
				p.Lens = "✓ proved, but its left side is never met"
				break
			}
			x := diag.New(diag.FormalProved, f.Name)
			if f.Placed {
				x.Path, x.Line, x.Col = f.At.Path, f.At.Line, f.At.Col
				x.EndLine, x.EndCol = f.At.EndLine, f.At.EndCol
			}
			d = &x
		case prove.Refuted:
			p.Lens = "✗ refuted: open counterexample"
		case prove.Covered:
			p.Lens = "✓ covered: open witness"
		case prove.Unreachable:
			p.Lens = "unreachable (proved)"
		case prove.Unknown:
			p.Lens = "unknown"
			if f.Safe > 0 {
				p.Lens = "no violation in " + strconv.Itoa(f.Safe) +
					" steps"
				if f.Cover {
					p.Lens = "not hit in " + strconv.Itoa(f.Safe) +
						" steps"
				}
				if quick {
					d = nil // the search was short on purpose
				}
			}
		}
		if d != nil {
			out.Run = append(out.Run, *d)
		}
		out.Properties = append(out.Properties, p)
	}
	out.Report = server.NewProofReport(top, out.Properties, out.Run)
	out.Report.InitialValues = rep.Initial
	out.Report.Resets = rep.Resets
	out.Report.Undecided = rep.Undecided
	return out
}
