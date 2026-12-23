// Package dap is the Debug Adapter Protocol side of the simulation
// debugger (#68, #74): `gohard dap` serves a simdbg.Session to an editor
// (Neovim's nvim-dap first) over stdio.
//
// Server is a state machine: Handle takes the body of one message
// from the client and returns the bodies to send back, in order; the
// shell (internal/cli) reads and writes the frames, which are the
// base protocol of LSP (jsonrpc2.ReadFrame, jsonrpc2.WriteFrame). The
// adapter handles one request at a time: a continue or step request
// is answered, then the run moves, then the stopped event (or the end
// of the run: output, exited and terminated) follows before the next
// request is read. A move cannot be paused; it ends at a stop or at
// the end of the run, which the run's budgets bound (P7).
//
// Requests: initialize, launch (LaunchArgs), setBreakpoints,
// dataBreakpointInfo and setDataBreakpoints (events of a signal, with a
// condition), setExceptionBreakpoints (reports by severity, glitches,
// races), exceptionInfo, configurationDone, threads (one per process
// the interpreter runs), stackTrace, scopes (Locals and Signals of
// each frame), variables, evaluate (a variable or signal, and the
// commands of the debug console, query.go), source (the text of a
// bundled std/ieee file a frame is in), continue, next, stepIn,
// stepOut, stepBack, reverseContinue and disconnect. gohard/why and
// gohard/goto are GoHard's own. Any other request fails with "not
// supported".
//
// The stepping granularity "instruction" is a delta cycle; "statement"
// and "line" are what the launch or the console's granularity command
// chose (LaunchArgs.Granularity), a statement at first. GoHard's own
// names (simdbg.Granularity) are taken too.
package dap

import (
	"encoding/json"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/elab"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/sim"
	"github.com/connerohnesorge/gohard/v2/internal/simdbg"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/stdlib"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// MaxValue is the longest value text a variables response carries;
// a longer one is cut there and ends in "...".
const MaxValue = 4096

// LaunchArgs are the arguments of a launch request gohard reads.
type LaunchArgs struct {
	// Testbench is the testbench to run, as `--tb`; empty means the
	// project's only candidate.
	Testbench string `json:"testbench"`
	// Seed is the seed, a number or a string as `--seed` takes it;
	// empty means simulation.seed.
	Seed json.RawMessage `json:"seed"`
	// StopOnEntry stops at the run's first statement.
	StopOnEntry bool `json:"stopOnEntry"`
	// StopAtEnd stops at the end of the run, to go back from there,
	// before the session ends.
	StopAtEnd bool `json:"stopAtEnd"`
	// Granularity is what a step goes by (simdbg.Granularity); empty
	// means statement.
	Granularity string `json:"granularity"`
	// Trace opens a finished trace file instead of running a
	// testbench (simdbg.Post).
	Trace string `json:"trace"`
	// Repro debugs the run a repro file records, a fork included, as
	// `gohard check --sim --repro` runs it.
	Repro string `json:"repro"`
}

// Debuggee is what the server debugs: a run (simdbg.Session) or a
// finished trace (simdbg.Post).
type Debuggee interface {
	Entry() simdbg.Result
	Last() simdbg.Result
	Step(m simdbg.Move, g simdbg.Granularity) simdbg.Result
	Goto(statement int64) simdbg.Result
	GotoTime(at sim.Time, delta uint32) simdbg.Result
	Outcome() (simrun.Outcome, bool)
	Scopes() []trace.Scope
	SetBreakpoints(file string, lines []int) []bool
	Signal(name string, scopes []string) (simdbg.SignalRef, error)
	NewWatch(id int, signal, condition string, scopes []string) (
		*simdbg.Watch, error)
	SetWatches(ws []*simdbg.Watch)
	SetAlarms(a simdbg.Alarms)
	Why(sig simdbg.SignalRef) (simdbg.Cause, bool)
	Cone(sig simdbg.SignalRef, depth int) (simdbg.Cause, bool)
	Force(signal, value string, scopes []string) (simrun.Force, error)
}

var (
	_ Debuggee = (*simdbg.Session)(nil)
	_ Debuggee = (*simdbg.Post)(nil)
)

// Launched is a started session.
type Launched struct {
	Session Debuggee
	// Root is the absolute project root: the paths of the session are
	// relative to it.
	Root string
	// Report holds what the analysis reported; the run's own
	// diagnostics are added to it when the run ends.
	Report *diag.Report
	// Testbench and Seed name the run.
	Testbench string
	Seed      uint64
	// NoRun says that they do not name a run of the project: the seed
	// of the trace is not known, or no simulation made it. The stops
	// then have no gohardCursor.
	NoRun bool
	// Trace is the trace file opened; "" for a run.
	Trace string
	// Fork runs the testbench with more forces and writes the trace and
	// the repro file of the fork, both named as the project's paths
	// are; nil when forks are not possible.
	Fork func([]simrun.Force) (Forked, error)
}

// Forked is what a fork gave.
type Forked struct {
	// Trace and Repro are its files, Base the trace of the run it was
	// forked from, whether that exists or not.
	Trace, Repro, Base string
	Status             string
}

// Options configure a Server.
type Options struct {
	// Launch analyzes the project and starts the session a launch
	// request asks for; an error fails the request with its text.
	Launch func(LaunchArgs) (*Launched, error)
}

// Server is one debug session's protocol state.
type Server struct {
	o   Options
	seq int
	l   *Launched
	// lines1 and cols1 are the client's linesStartAt1 and
	// columnsStartAt1.
	lines1, cols1 bool
	// entry is the launch's stopOnEntry; started is set once
	// configurationDone started the run.
	entry, started bool
	done           bool
	// stop is the current stop; base numbers its frames: the frames
	// of thread i have the IDs base[i]+1 ... base[i+1].
	stop *simdbg.Stop
	base []int
	// why is the result that made it.
	why simdbg.Result
	// gran is what a step goes by; atEnd is the launch's stopAtEnd,
	// last is set while the run is stopped at its end and told once its
	// report was output.
	gran              simdbg.Granularity
	atEnd, last, told bool
	live              bool // a post-mortem session simulates now
	// ids numbers the breakpoints; lines are the line breakpoints, data
	// and console the data breakpoints of the client and the console.
	ids           int
	lines         []lineBreakpoint
	data, console []watchpoint
}

// lineBreakpoint is one breakpoint of a setBreakpoints request.
type lineBreakpoint struct {
	id       int
	path     string // project path
	src      source
	line     int
	verified bool
}

// New returns a server.
func New(o Options) *Server {
	return &Server{o: o, lines1: true, cols1: true}
}

// Done reports that the client disconnected: the shell exits.
func (s *Server) Done() bool { return s.done }

type request struct {
	Seq       int             `json:"seq"`
	Type      string          `json:"type"`
	Command   string          `json:"command"`
	Arguments json.RawMessage `json:"arguments"`
}

type response struct {
	Seq        int    `json:"seq"`
	Type       string `json:"type"`
	RequestSeq int    `json:"request_seq"`
	Success    bool   `json:"success"`
	Command    string `json:"command"`
	Message    string `json:"message,omitempty"`
	Body       any    `json:"body,omitempty"`
}

type event struct {
	Seq   int    `json:"seq"`
	Type  string `json:"type"`
	Event string `json:"event"`
	Body  any    `json:"body,omitempty"`
}

// out collects the messages of one Handle call.
type out struct {
	s    *Server
	msgs [][]byte
}

func (o *out) send(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // plain structs, strings and numbers always encode
	}
	o.msgs = append(o.msgs, b)
}

func (o *out) reply(req request, body any) {
	o.s.seq++
	o.send(response{Seq: o.s.seq, Type: "response",
		RequestSeq: req.Seq, Success: true, Command: req.Command,
		Body: body})
}

func (o *out) fail(req request, msg string) {
	o.s.seq++
	o.send(response{Seq: o.s.seq, Type: "response",
		RequestSeq: req.Seq, Command: req.Command, Message: msg})
}

func (o *out) event(name string, body any) {
	o.s.seq++
	o.send(event{Seq: o.s.seq, Type: "event", Event: name, Body: body})
}

// Handle handles the body of one message and returns the bodies of
// the messages to send, in order. Responses and events of the client
// are ignored; a body that is not a request gets no answer.
func (s *Server) Handle(body []byte) [][]byte {
	o := &out{s: s}
	var req request
	if err := json.Unmarshal(body, &req); err != nil ||
		req.Type != "request" {
		return nil
	}
	if s.done {
		o.fail(req, "the session is over")
		return o.msgs
	}
	switch req.Command {
	case "initialize":
		s.initialize(o, req)
	case "launch":
		s.launch(o, req)
	case "setBreakpoints":
		s.setBreakpoints(o, req)
	case "dataBreakpointInfo":
		s.dataBreakpointInfo(o, req)
	case "setDataBreakpoints":
		s.setDataBreakpoints(o, req)
	case "setExceptionBreakpoints":
		s.setExceptionBreakpoints(o, req)
	case "exceptionInfo":
		s.exceptionInfo(o, req)
	case "evaluate":
		s.evaluate(o, req)
	case "gohard/why":
		s.whyRequest(o, req)
	case "gohard/goto":
		s.gotoRequest(o, req)
	case "configurationDone":
		s.configurationDone(o, req)
	case "threads":
		s.threads(o, req)
	case "stackTrace":
		s.stackTrace(o, req)
	case "scopes":
		s.scopes(o, req)
	case "variables":
		s.variables(o, req)
	case "source":
		s.source(o, req)
	case "continue":
		s.move(o, req, simdbg.Continue,
			map[string]any{"allThreadsContinued": true})
	case "next":
		s.move(o, req, simdbg.Next, nil)
	case "stepIn":
		s.move(o, req, simdbg.StepIn, nil)
	case "stepOut":
		s.move(o, req, simdbg.StepOut, nil)
	case "stepBack":
		s.move(o, req, simdbg.StepBack, nil)
	case "reverseContinue":
		s.move(o, req, simdbg.ReverseContinue, nil)
	case "disconnect", "terminate":
		s.done = true
		o.reply(req, nil)
	default:
		o.fail(req, req.Command+" is not supported by gohard dap")
	}
	return o.msgs
}

func (s *Server) initialize(o *out, req request) {
	var a struct {
		LinesStartAt1   *bool `json:"linesStartAt1"`
		ColumnsStartAt1 *bool `json:"columnsStartAt1"`
	}
	_ = json.Unmarshal(req.Arguments, &a)
	if a.LinesStartAt1 != nil {
		s.lines1 = *a.LinesStartAt1
	}
	if a.ColumnsStartAt1 != nil {
		s.cols1 = *a.ColumnsStartAt1
	}
	o.reply(req, map[string]any{
		"supportsConfigurationDoneRequest": true,
		"supportsStepBack":                 true,
		"supportsSteppingGranularity":      true,
		"supportsDataBreakpoints":          true,
		"supportsExceptionInfoRequest":     true,
		"supportsEvaluateForHovers":        true,
		"exceptionBreakpointFilters":       filterList(),
	})
}

// launch starts the session; the initialized event follows its
// response, so the client sends its breakpoints to a session that can
// check them.
func (s *Server) launch(o *out, req request) {
	if s.l != nil {
		o.fail(req, "the session is already launched")
		return
	}
	var a LaunchArgs
	if len(req.Arguments) > 0 {
		if err := json.Unmarshal(req.Arguments, &a); err != nil {
			o.fail(req, "launch arguments: "+err.Error())
			return
		}
	}
	g := simdbg.ByStatement
	if a.Granularity != "" {
		var ok bool
		if g, ok = simdbg.ParseGranularity(a.Granularity); !ok {
			o.fail(req, badGranularity(a.Granularity))
			return
		}
	}
	l, err := s.o.Launch(a)
	if err != nil {
		o.fail(req, err.Error())
		return
	}
	s.l, s.gran = l, g
	s.entry, s.atEnd = a.StopOnEntry, a.StopAtEnd
	o.reply(req, nil)
	what := "debugging " + l.Testbench + " (seed " +
		strconv.FormatUint(l.Seed, 10) + ")"
	if l.Trace != "" {
		what = "opened " + l.Trace + ": step by delta or time; a step " +
			"by statement or process simulates it again"
	}
	o.output("gohard: " + what + "\n")
	o.event("initialized", nil)
}

func (o *out) output(text string) {
	o.event("output", map[string]any{"category": "console",
		"output": text})
}

type source struct {
	Name string `json:"name,omitempty"`
	Path string `json:"path,omitempty"`
	// SourceReference names a bundled std/ieee file (bundledSource).
	SourceReference int `json:"sourceReference,omitempty"`
}

type breakpoint struct {
	ID       int     `json:"id,omitempty"`
	Verified bool    `json:"verified"`
	Line     int     `json:"line,omitempty"`
	Source   *source `json:"source,omitempty"`
	Message  string  `json:"message,omitempty"`
}

func (s *Server) setBreakpoints(o *out, req request) {
	var a struct {
		Source      source `json:"source"`
		Breakpoints []struct {
			Line int `json:"line"`
		} `json:"breakpoints"`
		Lines []int `json:"lines"`
	}
	if err := json.Unmarshal(req.Arguments, &a); err != nil {
		o.fail(req, "setBreakpoints arguments: "+err.Error())
		return
	}
	lines := a.Lines
	if a.Breakpoints != nil {
		lines = nil
		for _, b := range a.Breakpoints {
			lines = append(lines, b.Line)
		}
	}
	ls := make([]int, len(lines))
	for i, l := range lines {
		ls[i] = s.lineIn(l)
	}
	out := make([]breakpoint, len(lines))
	rel, ok := s.rel(a.Source.Path)
	var verified []bool
	switch {
	case s.l == nil:
		ok = false
	case ok:
		verified = s.l.Session.SetBreakpoints(rel, ls)
		s.lines = slices.DeleteFunc(s.lines, func(b lineBreakpoint,
		) bool {
			return b.path == rel
		})
	}
	for i, l := range lines {
		s.ids++
		out[i] = breakpoint{ID: s.ids, Line: l, Source: &a.Source}
		switch {
		case s.l == nil:
			out[i].Message = "no testbench launched"
		case !ok:
			out[i].Message = "not a file of the project"
		case verified[i]:
			out[i].Verified = true
		default:
			out[i].Message = "no statement the debugger stops at " +
				"starts on this line"
			if s.post() != nil {
				out[i].Message = "a trace has no statements: step " +
					"into code first"
			}
		}
		if ok {
			s.lines = append(s.lines, lineBreakpoint{id: s.ids,
				path: rel, src: a.Source, line: ls[i],
				verified: verified[i]})
		}
	}
	o.reply(req, map[string]any{"breakpoints": out})
}

// post is the post-mortem session before it went on in a simulation;
// nil for any other.
func (s *Server) post() *simdbg.Post {
	if p, ok := s.l.Session.(*simdbg.Post); ok && p.Live() == nil {
		return p
	}
	return nil
}

// verify tells the client which line breakpoints a post-mortem session
// can stop at now that it goes on in a simulation.
func (s *Server) verify(o *out) {
	done := map[string]bool{}
	for _, b := range s.lines {
		if done[b.path] {
			continue
		}
		done[b.path] = true
		var ls []int
		for _, x := range s.lines {
			if x.path == b.path {
				ls = append(ls, x.line)
			}
		}
		ok := s.l.Session.SetBreakpoints(b.path, ls)
		for i := range s.lines {
			x := &s.lines[i]
			if x.path != b.path {
				continue
			}
			x.verified, ok = ok[0], ok[1:]
			if x.verified {
				o.event("breakpoint", map[string]any{
					"reason": "changed", "breakpoint": breakpoint{
						ID: x.id, Verified: true,
						Line: s.lineOut(x.line), Source: &x.src}})
			}
		}
	}
}

// rel is p as a project path, slash-separated and relative to the
// root; ok is false outside the root.
func (s *Server) rel(p string) (string, bool) {
	if s.l == nil || p == "" {
		return "", false
	}
	if env.IsRooted(p) {
		r, err := filepath.Rel(s.l.Root, p)
		if err != nil {
			return "", false
		}
		p = r
	}
	p = filepath.ToSlash(filepath.Clean(p))
	if p == ".." || strings.HasPrefix(p, "../") {
		return "", false
	}
	return p, true
}

// lineIn and lineOut convert lines between the client and GoHard
// (one-based); colOut converts a column.
func (s *Server) lineIn(l int) int {
	if s.lines1 {
		return l
	}
	return l + 1
}

func (s *Server) lineOut(l int) int {
	if s.lines1 {
		return l
	}
	return l - 1
}

func (s *Server) colOut(c int) int {
	if s.cols1 {
		return c
	}
	return c - 1
}

// configurationDone starts the run: to the first statement with
// stopOnEntry, else to the first breakpoint.
func (s *Server) configurationDone(o *out, req request) {
	o.reply(req, nil)
	if s.l == nil || s.started {
		return
	}
	s.started = true
	if s.entry {
		s.result(o, s.l.Session.Entry())
		return
	}
	if s.l.Trace != "" {
		// A trace opens where its run ended.
		s.result(o, s.l.Session.Last())
		return
	}
	s.result(o, s.l.Session.Step(simdbg.Continue, simdbg.ByStatement))
}

// movable reports whether the run can move, or fails req.
func (s *Server) movable(o *out, req request) bool {
	if s.l == nil {
		o.fail(req, "no testbench launched")
		return false
	}
	if _, ended := s.l.Session.Outcome(); ended {
		o.fail(req, "the run has ended")
		return false
	}
	return true
}

// move answers req, then runs m and reports where it ended.
func (s *Server) move(o *out, req request, m simdbg.Move, body any) {
	if !s.movable(o, req) {
		return
	}
	var a struct {
		Granularity string `json:"granularity"`
	}
	_ = json.Unmarshal(req.Arguments, &a)
	g := s.gran
	switch a.Granularity {
	case "", "statement", "line":
	case "instruction":
		g = simdbg.ByDelta
	default:
		var ok bool
		if g, ok = simdbg.ParseGranularity(a.Granularity); !ok {
			o.fail(req, badGranularity(a.Granularity))
			return
		}
	}
	o.reply(req, body)
	s.result(o, s.l.Session.Step(m, g))
}

// result reports where a move ended: a stopped event, or the end of
// the run (its diagnostics as output, exited and terminated). A
// cancelled move reports nothing: the shell is exiting.
func (s *Server) result(o *out, r simdbg.Result) {
	if r.Cancelled {
		s.setStop(r)
		return
	}
	if r.Ended && s.atEnd && !s.last {
		// Tell what the run gave, then stop at its end.
		s.report(o)
		if l := s.l.Session.Last(); l.Stop != nil || l.Cancelled {
			s.last = true
			s.stopped(o, l)
			return
		}
	}
	s.last = false
	switch {
	case r.Stop != nil:
		s.stopped(o, r)
	case r.Ended:
		s.setStop(r)
		s.end(o)
	}
}

// stopped sends the stopped event of r.
func (s *Server) stopped(o *out, r simdbg.Result) {
	if p, ok := s.l.Session.(*simdbg.Post); ok {
		if p.LiveErr() != nil {
			o.output("gohard: " + p.LiveErr().Error() + "\n")
			r.Reason = simdbg.ReasonStep
		}
		if p.Live() != nil && !s.live {
			s.live = true
			s.verify(o)
		}
	}
	s.setStop(r)
	if r.Stop == nil {
		return
	}
	body := map[string]any{"reason": r.Reason,
		"description": stopText(r.Stop),
		"threadId":    r.Stop.Process + 1, "allThreadsStopped": true}
	// The place as the argument of the language server's command
	// gohard.setWaveformCursor, which the editor sends it (#76). An
	// editor reads numbers as float64, so a greater seed would become
	// that of another run.
	if !s.l.NoRun && s.l.Seed <= 1<<53 {
		body["gohardCursor"] = cursor{s.l.Testbench, s.l.Seed,
			config.Time(r.Stop.Time).String(), r.Stop.Delta, true}
	}
	if r.Text != "" {
		body["text"] = r.Text
		body["description"] = r.Text + ", " + stopText(r.Stop)
	}
	ids := r.Watches
	if r.Reason == simdbg.ReasonBreakpoint {
		for _, b := range s.lines {
			if b.path == r.Stop.Src.Path && b.line == r.Stop.Src.Line {
				ids = append(ids, b.id)
			}
		}
	}
	if len(ids) > 0 {
		body["hitBreakpointIds"] = ids
	}
	o.event("stopped", body)
}

// cursor is a server.WaveArgs.
type cursor struct {
	Testbench string `json:"testbench"`
	Seed      uint64 `json:"seed"`
	Time      string `json:"time"`
	Delta     uint32 `json:"delta"`
	Follow    bool   `json:"follow"`
}

// stopText describes where the run stopped: "at 30 ns, delta 0,
// statement 120", or "at 30 ns, delta 0, end of the cycle".
func stopText(st *simdbg.Stop) string {
	s := "at " + pointText(st.Time, st.Delta)
	if st.Boundary {
		return s + ", end of the cycle"
	}
	return s + ", statement " + strconv.FormatInt(st.Event, 10)
}

// end reports the end of the run: the report of `gohard check --sim`
// for this testbench as output, the exit code it would have, and the
// end of the session.
func (s *Server) end(o *out) {
	rep := s.report(o)
	o.event("exited", map[string]any{"exitCode": rep.Exit()})
	o.event("terminated", nil)
}

// report outputs the report of the run, once, and returns it.
func (s *Server) report(o *out) *diag.Report {
	rep := *s.l.Report
	status := "not run"
	if out, ok := s.l.Session.Outcome(); ok {
		rep.Diagnostics = append(slices.Clone(rep.Diagnostics),
			out.Diagnostics...)
		if out.Status.Done() {
			status = out.Status.String()
		}
		if out.Trace != nil {
			status += " at " +
				config.Time(out.Trace.Header.End).String()
		}
	}
	if s.told {
		return &rep
	}
	s.told = true
	o.output("gohard: simulated " + s.l.Testbench + " (seed " +
		strconv.FormatUint(s.l.Seed, 10) + "): " + status + "\n")
	o.output(string(diag.RenderText(&rep)))
	return &rep
}

// setStop makes the stop of r the current one and numbers its frames.
func (s *Server) setStop(r simdbg.Result) {
	st := r.Stop
	if !r.Cancelled {
		s.why = r
	}
	s.stop, s.base = st, nil
	if st == nil {
		return
	}
	n := 0
	for _, th := range st.Threads {
		s.base = append(s.base, n)
		n += len(th.Frames)
	}
	s.base = append(s.base, n)
}

// frame returns the thread and the frame of frame ID id.
func (s *Server) frame(id int) (*simdbg.Thread, *elab.Frame) {
	if s.stop == nil {
		return nil, nil
	}
	for i := range s.stop.Threads {
		if k := id - 1 - s.base[i]; k >= 0 && id-1 < s.base[i+1] {
			th := &s.stop.Threads[i]
			return th, &th.Frames[k]
		}
	}
	return nil, nil
}

func (s *Server) threads(o *out, req request) {
	ts := []map[string]any{}
	if s.stop != nil {
		for _, th := range s.stop.Threads {
			ts = append(ts, map[string]any{"id": th.Process + 1,
				"name": th.Path})
		}
	}
	o.reply(req, map[string]any{"threads": ts})
}

type stackFrame struct {
	ID     int     `json:"id"`
	Name   string  `json:"name"`
	Source *source `json:"source,omitempty"`
	Line   int     `json:"line"`
	Column int     `json:"column"`
}

func (s *Server) stackTrace(o *out, req request) {
	var a struct {
		ThreadID   int `json:"threadId"`
		StartFrame int `json:"startFrame"`
		Levels     int `json:"levels"`
	}
	_ = json.Unmarshal(req.Arguments, &a)
	if s.stop == nil {
		o.fail(req, "the run is not stopped")
		return
	}
	th := s.stop.Thread(a.ThreadID - 1)
	if th == nil {
		o.fail(req, "no thread "+strconv.Itoa(a.ThreadID))
		return
	}
	i := slices.IndexFunc(s.stop.Threads, func(t simdbg.Thread) bool {
		return t.Process == th.Process
	})
	fs := []stackFrame{}
	for k, f := range th.Frames {
		if k < a.StartFrame || a.Levels > 0 && len(fs) == a.Levels {
			continue
		}
		sf := stackFrame{ID: s.base[i] + k + 1, Name: f.Name,
			Line: s.lineOut(f.Src.Line), Column: s.colOut(f.Src.Col)}
		sf.Source = s.sourceOf(f.Src)
		fs = append(fs, sf)
	}
	o.reply(req, map[string]any{"stackFrames": fs,
		"totalFrames": len(th.Frames)})
}

// bundledSource is the source of the bundled std/ieee file at bundle
// path p (nil when there is none). The file is not on disk, so the
// source has no path, only a sourceReference, the file's place in
// stdlib.Files plus one, whose text the client reads with a source
// request.
func bundledSource(p string) *source {
	i := slices.IndexFunc(stdlib.Files(), func(f stdlib.File) bool {
		return f.Path == p
	})
	if i < 0 {
		return nil
	}
	return &source{Name: path.Base(p), SourceReference: i + 1}
}

// source answers with the text of the bundled file a sourceReference
// names (bundledSource).
func (s *Server) source(o *out, req request) {
	var a struct {
		Source *struct {
			SourceReference int `json:"sourceReference"`
		} `json:"source"`
		SourceReference int `json:"sourceReference"`
	}
	_ = json.Unmarshal(req.Arguments, &a)
	ref := a.SourceReference
	if a.Source != nil && a.Source.SourceReference != 0 {
		ref = a.Source.SourceReference
	}
	if fs := stdlib.Files(); ref >= 1 && ref <= len(fs) {
		if b, ok := stdlib.Source(fs[ref-1].Path); ok {
			o.reply(req, map[string]any{"content": string(b)})
			return
		}
	}
	o.fail(req, "no source "+strconv.Itoa(ref))
}

// Each frame f has two scopes: its locals, variables reference 2f-1,
// and the signals its process sees, 2f.
func (s *Server) scopes(o *out, req request) {
	var a struct {
		FrameID int `json:"frameId"`
	}
	_ = json.Unmarshal(req.Arguments, &a)
	if _, f := s.frame(a.FrameID); f == nil {
		o.fail(req, "no frame "+strconv.Itoa(a.FrameID))
		return
	}
	o.reply(req, map[string]any{"scopes": []map[string]any{
		{"name": "Locals", "presentationHint": "locals",
			"variablesReference": 2*a.FrameID - 1, "expensive": false},
		{"name": "Signals", "variablesReference": 2 * a.FrameID,
			"expensive": false},
	}})
}

type variable struct {
	Name               string `json:"name"`
	Value              string `json:"value"`
	Type               string `json:"type,omitempty"`
	VariablesReference int    `json:"variablesReference"`
}

func (s *Server) variables(o *out, req request) {
	var a struct {
		Ref int `json:"variablesReference"`
	}
	_ = json.Unmarshal(req.Arguments, &a)
	th, f := s.frame((a.Ref + 1) / 2)
	if f == nil {
		o.fail(req, "no variables "+strconv.Itoa(a.Ref))
		return
	}
	vs := []variable{}
	add := func(name string, v elab.Value) {
		vs = append(vs, variable{Name: name, Value: clip(v.Value),
			Type: v.Type})
	}
	if a.Ref%2 == 1 {
		for _, v := range f.Vars {
			add(v.Name, v)
		}
	} else {
		scope := s.scopeOf(th.Path)
		for _, v := range s.stop.Signals {
			if name, ok := inScope(scope, v.Name); ok {
				add(name, v)
			} else if len(scope) == 0 {
				add(v.Name, v) // a trace of no known process
			}
		}
	}
	o.reply(req, map[string]any{"variables": vs})
}

// scopeOf returns the hierarchy scopes a process at path sees
// signals of, innermost first: the blocks and generates it is in, up
// to and including its design entity instance.
func (s *Server) scopeOf(p string) []string {
	var out []string
	sc := s.l.Session.Scopes()
	for {
		i := strings.LastIndexByte(p, '.')
		if i < 0 {
			return out
		}
		p = p[:i]
		out = append(out, p)
		k := slices.IndexFunc(sc, func(x trace.Scope) bool {
			return x.Path == p
		})
		if k < 0 || sc[k].Kind == trace.Instance {
			return out
		}
	}
}

// inScope returns the name of the signal at path relative to the
// instance of scope (the last one) when path is declared in one of
// the scopes.
func inScope(scope []string, p string) (string, bool) {
	i := strings.LastIndexByte(p, '.')
	if i < 0 || len(scope) == 0 || !slices.Contains(scope, p[:i]) {
		return "", false
	}
	return p[len(scope[len(scope)-1])+1:], true
}
