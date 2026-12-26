package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/jsonrpc2"
	"github.com/connerohnesorge/gohard/v3/internal/replay"
	"github.com/connerohnesorge/gohard/v3/internal/repro"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// Proofs in the editor (#85, #96). A design top with assertions or cover
// directives has a lens that proves them, as gohard check --formal does.
// Then each property has one with what is known of it, which opens the
// run that violates or hits it, as the simulator repeated it. A result
// is shown while the text the design depends on is the same.

// A Prover is a Simulator that can prove. Its methods are pure functions
// of their arguments.
type Prover interface {
	// Provable returns the design tops of the snapshot, sorted by name;
	// see Testbench.Bare.
	Provable(snap *Snapshot) Task[[]Testbench]
	// Prove decides the properties of top. quick is the short search on
	// save, formal.on_save_depth.
	Prove(snap *Snapshot, top string, quick bool) Task[ProofResult]
}

// ProofResult is a finished proof of one top.
type ProofResult struct {
	// Report is the response of the command.
	Report ProofReport
	// Ran: the design was understood. Only then does the rest count.
	Ran bool
	Run []diag.Diagnostic
	// Decided are findings about the same text that Run answers (#103):
	// what it has of them replaces them.
	Decided    []diag.Diagnostic
	Properties []ProvedProperty
	Files      []ProofFile
}

// ProofReport is the JSON object that CmdProve answers with.
type ProofReport struct {
	Unit        string       `json:"unit"`
	Properties  []ProofState `json:"properties"`
	Diagnostics []SimDiag    `json:"diagnostics"`
	// InitialValues says whether the proofs relied on declared initial
	// values and why; "" without a proof.
	InitialValues string `json:"initialValues,omitempty"`
	// Resets says which inputs were taken for resets and held active
	// first: "rst active first".
	Resets string `json:"resets,omitempty"`
	// Undecided names the implications of which it is not known whether
	// anything meets the left side, "" if there are none.
	Undecided string `json:"undecided,omitempty"`
}

// ProofState is one property of a ProofReport.
type ProofState struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	// Trace is the trace of the run found, relative to the root.
	Trace string `json:"trace"`
}

// ProvedProperty is a property with its place, URI "" if it has none.
type ProvedProperty struct {
	ProofState
	URI  string
	Span Span
	// Lens says what is known.
	Lens string
	// Replay is the trace of the simulation of the run, "" for none, At
	// the time of the violation or hit in it, and Signals the paths that
	// the waveform viewer shows first.
	Replay  string
	At      trace.Time
	Signals []string
}

// ProofFile is a file to write below the root: its text, a trace, or
// the repro file of a run.
type ProofFile struct {
	Name  string
	Data  []byte
	Trace *trace.Files
	Repro *ProofRun
}

// ProofRun is the simulation that replayed Trace at seed 0.
type ProofRun struct {
	Testbench string
	Trace     repro.File
}

// NewProofReport builds a report. ds are not normalized yet.
func NewProofReport(top string, ps []ProvedProperty,
	ds []diag.Diagnostic,
) ProofReport {
	r := ProofReport{Unit: top, Properties: []ProofState{},
		Diagnostics: NewSimReport("", nil, "", "", ds).Diagnostics}
	for _, p := range ps {
		r.Properties = append(r.Properties, p.ProofState)
	}
	return r
}

// The proof commands.
const (
	CmdProve          = "gohard.proveProperties"
	CmdCounterexample = "gohard.openCounterexample"
	// CmdDebug answers with the launch configuration (DebugLaunch) of
	// the debugger (`gohard dap`) for the run of a property. The editor
	// starts it.
	CmdDebug = "gohard.debugCounterexample"
)

// ProofCommands are the proof commands, sorted.
var ProofCommands = []string{CmdDebug, CmdCounterexample, CmdProve}

// titleDebug is the lens title of CmdDebug.
const titleDebug = "▶ Debug this run"

// ProveTitle is the lens title of a top that is to be proved.
func ProveTitle(top string) string {
	return "▶ Prove properties of " + top
}

// ProofArgs is the argument object of the proof commands. Without a
// Unit it is the top at Position in URI, as for SimArgs; without a
// Property it is the last one that starts on the line of Position or
// before.
type ProofArgs struct {
	Unit     string    `json:"unit,omitempty"`
	Property string    `json:"property,omitempty"`
	URI      string    `json:"uri,omitempty"`
	Position *Position `json:"position,omitempty"`
}

// DebugLaunch is a launch configuration of the debugger that opens a
// finished trace at its end, the violation or hit.
type DebugLaunch struct {
	Type    string `json:"type"`
	Request string `json:"request"`
	Name    string `json:"name"`
	// Cwd is the project folder and Trace relative to it.
	Cwd   string `json:"cwd"`
	Trace string `json:"trace"`
}

// proofRun is the last proof of a top.
type proofRun struct {
	deps  string
	snap  *Snapshot // what was proved
	uri   string
	diags []diag.Diagnostic
	// decided: see ProofResult.
	decided []diag.Diagnostic
	props   []ProvedProperty
	n       uint64 // as simRun.n
}

type (
	proofDone struct {
		snap  *Snapshot
		top   Testbench
		res   ProofResult
		open  *proofOpen // CmdCounterexample and CmdDebug
		quick bool
	}
	proofOpen struct {
		cmd, top string
		a        ProofArgs
	}
	proofPlan struct{ tops []Testbench }
	// WriteProof asks the shell to write files below Root and to push
	// RunWritten.
	WriteProof struct {
		Root  string
		Files []ProofFile
	}
)

func (WriteProof) effect() {}

func (s *State) prover() Prover {
	p, _ := s.opts.Simulator.(Prover)
	return p
}

// proofCommand returns the runner of a proof command.
func (s *State) proofCommand(cmd string, args []json.RawMessage) (
	runner, *simJob, bool,
) {
	pr := s.prover()
	if pr == nil || !slices.Contains(ProofCommands, cmd) {
		return nil, nil, false
	}
	var a ProofArgs
	if len(args) > 0 {
		_ = json.Unmarshal(args[0], &a)
	}
	snap, proofs, enc := s.snap, s.proofs, s.enc
	find := SimArgs{Testbench: a.Unit, URI: a.URI, Position: a.Position}
	t := Chain(pr.Provable(snap), func(tops []Testbench) Task[any] {
		if a.Unit == "" && a.URI == "" {
			tops = slices.DeleteFunc(slices.Clone(tops),
				func(t Testbench) bool { return t.Bare })
		}
		top, ok := pick(snap, enc, tops, find)
		if !ok {
			what := a.Unit
			if what == "" {
				what = "at the position in " + a.URI
			}
			return Done[any](failure{"no design with properties " + what})
		}
		var open *proofOpen
		if cmd != CmdProve {
			open = &proofOpen{cmd, top.Name, a}
			if r, ok := proofs[top.Name]; ok && r.deps == top.Deps {
				return Done[any](*open)
			}
		}
		return proveTask(pr, snap, top, open, false)
	})
	return runTask(t, func(v any) any { return v }),
		&simJob{proof: true}, true
}

func proveTask(p Prover, snap *Snapshot, top Testbench, open *proofOpen,
	quick bool,
) Task[any] {
	return mapTask(p.Prove(snap, top.Name, quick),
		func(r ProofResult) any { return proofDone{snap, top, r, open, quick} })
}

// proofFinished handles the result of finished proof work.
func (s *State) proofFinished(o *out, w work, res any) bool {
	switch r := res.(type) {
	case proofDone:
		s.proofDone(o, w, r)
	case proofOpen:
		s.openCounterexample(o, w, r)
	case proofPlan:
		s.autoProve(r.tops)
	default:
		return false
	}
	return true
}

func (s *State) proofDone(o *out, w work, d proofDone) {
	if d.res.Ran {
		s.runCount++
		s.proofs = cloneSet(s.proofs, d.top.Name, proofRun{
			deps: d.top.Deps, snap: d.snap, uri: d.top.URI,
			diags: d.res.Run, decided: d.res.Decided, props: d.res.Properties, n: s.runCount})
		if s.root != "" && len(d.res.Files) > 0 {
			o.do(WriteProof{Root: s.root, Files: s.proofFiles(d.res.Files)})
		}
		text := "proved " + d.top.Name + ": " +
			countStatuses(d.res.Report.Properties) +
			"; declared initial values are " + d.res.Report.InitialValues
		if d.res.Report.Resets != "" {
			text += "; resets: " + d.res.Report.Resets
		}
		if d.res.Report.Undecided != "" {
			text += "; " + d.res.Report.Undecided
		}
		s.log(o, LogInfo, text)
		s.publishAll(o)
		s.refreshLenses(o)
	}
	switch {
	case !w.isReq:
	case d.open == nil:
		s.respond(o, w.reqID, d.res.Report)
	case !d.res.Ran:
		s.fail(o, w.reqID, jsonrpc2.CodeRequestFailed,
			d.top.Name+" cannot be proved: the design has errors")
	default:
		s.openCounterexample(o, w, *d.open)
	}
}

// sameInput reports whether a and b have the same configuration and
// text, so that what was proved of one holds for the other.
func sameInput(a, b *Snapshot) bool {
	if a == b {
		return true
	}
	return slices.EqualFunc(a.docs, b.docs, func(x, y *Document) bool {
		return x == y || x.key == y.key && x.Rel == y.Rel &&
			bytes.Equal(x.text, y.text)
	}) && reflect.DeepEqual(a.Config, b.Config)
}

func countStatuses(ps []ProofState) string {
	n := map[string]int{}
	for _, p := range ps {
		n[p.Status]++
	}
	var out []string
	for _, k := range sortedKeys(n) {
		out = append(out, strconv.Itoa(n[k])+" "+k)
	}
	return strings.Join(out, ", ")
}

// proofFiles fills in the repro files, for which the text and the
// configuration that were proved are needed.
func (s *State) proofFiles(fs []ProofFile) []ProofFile {
	out := slices.Clone(fs)
	for i, f := range out {
		if f.Repro == nil {
			continue
		}
		h := s.reproHeader(strings.ToLower(f.Repro.Testbench), 0)
		h.Replay = &repro.Replay{Trace: f.Repro.Trace,
			Gaps: replay.GapNames()[0], Generics: []string{}, ToEnd: true}
		b, err := repro.Marshal(h)
		if err != nil {
			panic(err) // plain data always encodes
		}
		out[i] = ProofFile{Name: f.Name, Data: b}
	}
	return out
}

// openCounterexample opens the run of a property in the waveform viewer
// or hands it to the debugger.
func (s *State) openCounterexample(o *out, w work, a proofOpen) {
	r := s.proofs[a.top]
	p, ok := s.property(r.props, a.a)
	switch {
	case !ok:
		s.fail(o, w.reqID, jsonrpc2.CodeRequestFailed,
			a.top+" has no such property")
	case p.Replay == "" || s.root == "":
		s.fail(o, w.reqID, jsonrpc2.CodeRequestFailed,
			p.Name+" has no run to open: "+p.Lens)
	case a.cmd == CmdDebug:
		s.respond(o, w.reqID, DebugLaunch{Type: "gohard",
			Request: "launch", Name: "GoHard: " + p.Name + " of " + a.top,
			Cwd: s.root, Trace: p.Replay})
	default:
		s.showProof(o, w, a.top, r, p)
	}
}

// showProof shows the run of p in the viewer, with its cursor at the
// violation or hit. A viewer that takes no commands gets the file only.
func (s *State) showProof(o *out, w work, top string, r proofRun,
	p ProvedProperty,
) {
	path := filepath.Join(s.root, filepath.FromSlash(p.Replay))
	show := p.Signals[:min(len(p.Signals), maxShown)]
	s.waitForWave(w, waveWait{tb: top, shown: show, trace: path})
	// No testbench has a dot in its name.
	o.do(ExportWave{Tag: w.id, TB: top + "." + p.Name, Run: r.n,
		Show: show, Trace: path, Cursor: &p.At})
}

func (s *State) property(ps []ProvedProperty, a ProofArgs) (
	best ProvedProperty, found bool,
) {
	d, ok := s.snap.Document(a.URI)
	for _, p := range ps {
		if a.Property != "" {
			if strings.EqualFold(p.Name, a.Property) {
				return p, true
			}
			continue
		}
		if !ok || a.Position == nil || docKey(p.URI) != d.key {
			continue
		}
		line := conv{snap: s.snap, enc: s.enc}.rng(p.URI,
			p.Span).Start.Line
		if line <= a.Position.Line &&
			(!found || p.Span.Start > best.Span.Start) {
			best, found = p, true
		}
	}
	return best, found
}

// decided returns the findings that a proof of the present text answers,
// by decidedKey.
func (s *State) decided() map[string]bool {
	out := map[string]bool{}
	for _, top := range slices.Sorted(maps.Keys(s.proofs)) {
		r := s.proofs[top]
		if len(r.decided) == 0 || !sameInput(r.snap, s.snap) {
			continue
		}
		for _, d := range r.decided {
			out[decidedKey(d)] = true
		}
	}
	return out
}

func decidedKey(d diag.Diagnostic) string {
	return fmt.Sprintf("%s:%d:%d %s %s", d.Path, d.Line, d.Col, d.Code,
		d.Message)
}

// autoProve proves, on save, every top that changed since its last
// proof.
func (s *State) autoProve(tops []Testbench) {
	for _, t := range tops {
		if t.Bare {
			continue
		}
		if r, ok := s.proofs[t.Name]; ok && r.deps == t.Deps {
			continue
		}
		s.startWork(work{method: "gohard/prove",
			sim: &simJob{auto: true, proof: true},
			run: runTask(proveTask(s.prover(), s.snap, t, nil, true),
				func(v any) any { return v })})
	}
}

// decorateProofs adds the proof lenses to the analyzer's result.
func (s *State) decorateProofs(method string, q Query, run runner,
) runner {
	p := s.prover()
	if p == nil || method != "textDocument/codeLens" {
		return run
	}
	proofs, c := s.proofs, conv{snap: q.Snap, enc: s.enc}
	same := func(v any) any { return v }
	return thenRunner{run, func(res any) runner {
		if _, ok := res.(failure); ok {
			return runTask(Done(res), same)
		}
		items := []json.RawMessage{}
		_ = json.Unmarshal(marshal(res), &items)
		return runTask(mapTask(p.Provable(q.Snap),
			func(tops []Testbench) any {
				for _, t := range tops {
					r, ok := proofs[t.Name]
					if !ok || r.deps != t.Deps {
						r = proofRun{}
					}
					items = append(items, proofLenses(c, q.URI, t, r)...)
				}
				return items
			}), same)
	}}
}

func proofLenses(c conv, uri string, t Testbench, r proofRun,
) []json.RawMessage {
	type command struct {
		Title     string      `json:"title"`
		Command   string      `json:"command"`
		Arguments []ProofArgs `json:"arguments,omitempty"`
	}
	type lens struct {
		Range   Range   `json:"range"`
		Command command `json:"command"`
	}
	var out []json.RawMessage
	add := func(at Span, x command) {
		out = append(out, marshal(lens{c.rng(uri, at), x}))
	}
	if !t.Bare && t.URI != "" && docKey(t.URI) == docKey(uri) {
		add(t.Span, command{ProveTitle(t.Name), CmdProve,
			[]ProofArgs{{Unit: t.Name, URI: t.URI}}})
	}
	for _, p := range r.props {
		if p.URI == "" || docKey(p.URI) != docKey(uri) {
			continue
		}
		x := command{Title: p.Lens}
		if p.Replay != "" {
			x.Command = CmdCounterexample
			x.Arguments = []ProofArgs{{Unit: t.Name, Property: p.Name}}
		}
		add(p.Span, x)
		if p.Replay != "" {
			add(p.Span, command{titleDebug, CmdDebug, x.Arguments})
		}
	}
	return out
}

func proofAction(name, cmd, summary string) Action {
	return Action{Name: name, Method: "workspace/executeCommand",
		Summary: summary,
		Params: func(uri string, pos Position, args []string) (any,
			error,
		) {
			if len(args) > 0 {
				return nil, errors.New("gohard lsp " + name +
					" takes no arguments")
			}
			return struct {
				Command   string      `json:"command"`
				Arguments []ProofArgs `json:"arguments"`
			}{cmd, []ProofArgs{{URI: uri, Position: &pos}}}, nil
		}}
}

func init() {
	RegisterAction(proofAction("prove", CmdProve,
		"prove the properties of the design at the position, as its "+
			"code lens does"))
	RegisterAction(proofAction("counterexample", CmdCounterexample,
		"Open counterexample: prove, then open the run that violates "+
			"or hits the property at the position"))
}
