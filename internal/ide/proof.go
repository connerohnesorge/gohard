package ide

import (
	"encoding/json"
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

// Provable implements server.Prover: the design tops whose files have a
// word of a property.
func (a *Analyzer) Provable(snap *server.Snapshot,
) server.Task[[]server.Testbench] {
	return Query(a, snap, (*Analysis).Provable)
}

// Provable returns the design tops with something to prove.
func (an *Analysis) Provable() []server.Testbench {
	if an.Result == nil {
		return nil
	}
	cfg := Config(an.Snap)
	an.tops.once.Do(func() {
		an.tops.tops = synth.Tops(an.Result, cfg.Simulation.Testbenches)
	})
	keys, err := json.Marshal([]any{cfg.Formal, cfg.Synth,
		cfg.Simulation, cfg.Targets})
	if err != nil {
		panic(err) // plain data always encodes
	}
	var out []server.Testbench
	for _, name := range an.tops.tops {
		_, short, _ := strings.Cut(name, ".")
		u := an.entity(short)
		files := an.depFiles(u)
		if !slices.ContainsFunc(files, proofWords.Match) {
			continue
		}
		b := server.Testbench{Name: short,
			Deps: hash(append(files, keys)...)}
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

// maxEditorBudget bounds the work of one slice of a proof, in which the
// server answers nothing else.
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
		Properties: true, BlackBoxes: cfg.Synth.BlackBoxes,
		StepBudget: cfg.Synth.StepBudget, Text: text,
		Env: simrun.Constants(sim)})
	if d == nil || slices.ContainsFunc(ds, isError) {
		return failed(append(all, ds...))
	}
	co := check.Options{D: d, Top: top, Config: cfg, Text: text, Sim: sim,
		Budget: min(cfg.Formal.StepBudget, maxEditorBudget)}
	if quick {
		co.Depth = int(cfg.Formal.OnSaveDepth)
	}
	// The certificates of gohard check --formal are not used: a recorded
	// session is replayed without the files it had (#29).
	r, err := check.Start(co)
	if err != nil {
		return failed([]diag.Diagnostic{diag.New(diag.FormalInternal, top,
			err.Error())})
	}
	return proofTask{an: an, top: top, quick: quick, r: r}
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

// proofTask decides one property in each slice. A step gives the same
// however often it is done, so a forked server state may share it.
type proofTask struct {
	an    *Analysis
	top   string
	quick bool
	r     *check.Running
	i     int
}

func (t proofTask) Run(int) server.Slice[server.ProofResult] {
	if t.i < t.r.Len() {
		if err := t.r.Decide(t.i); err != nil {
			return t.fail(err)
		}
		t.i++
		return server.Slice[server.ProofResult]{Next: t,
			Report: &server.Report{Message: t.top + ": property " +
				strconv.Itoa(t.i) + " of " + strconv.Itoa(t.r.Len()),
				Percentage: 100 * t.i / (t.r.Len() + 1)}}
	}
	rep, err := t.r.Report()
	if err != nil {
		return t.fail(err)
	}
	return server.Slice[server.ProofResult]{Done: true,
		Value: t.result(rep)}
}

func (t proofTask) fail(err error) server.Slice[server.ProofResult] {
	x := diag.New(diag.FormalInternal, t.top, err.Error())
	return server.Slice[server.ProofResult]{Done: true,
		Value: server.ProofResult{Report: server.NewProofReport(t.top, nil,
			[]diag.Diagnostic{x})}}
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

func (t proofTask) result(rep *check.Report) server.ProofResult {
	out := server.ProofResult{Ran: true}
	for _, f := range rep.Files {
		out.Files = append(out.Files,
			server.ProofFile{Name: f.Name, Data: f.Data})
	}
	for _, f := range rep.Findings {
		p := server.ProvedProperty{ProofState: server.ProofState{
			Name: f.Name, Status: f.Status.String(), Trace: f.Trace}}
		if f.Placed {
			if uri, ok := t.an.URI(f.At.Path); ok {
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
				if t.quick {
					d = nil // the search was short on purpose
				}
			}
		}
		if d != nil {
			out.Run = append(out.Run, *d)
		}
		out.Properties = append(out.Properties, p)
	}
	out.Report = server.NewProofReport(t.top, out.Properties, out.Run)
	out.Report.InitialValues = rep.Initial
	if rep.Ends {
		out.Report.Assumptions = check.MayEnd
	}
	return out
}
