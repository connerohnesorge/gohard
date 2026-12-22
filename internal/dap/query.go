package dap

import (
	"encoding/json"
	"errors"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/sim"
	"github.com/connerohnesorge/gohard/v2/internal/simdbg"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// query.go is the time-travel side of the adapter (#74): data and
// exception breakpoints, the debug console, and the requests of its
// own (gohard/why, gohard/goto).

// watchpoint is one data breakpoint and the response that describes
// it.
type watchpoint struct {
	id int
	w  *simdbg.Watch
}

// scopesAt are the scopes a name is looked up in first: those the
// process of frame id sees, or, without a frame, of the stopped
// process.
func (s *Server) scopesAt(id int) []string {
	return s.scopeOf(s.processAt(id))
}

// processAt is the path of that process, "" when there is none.
func (s *Server) processAt(id int) string {
	if th, _ := s.frame(id); th != nil {
		return th.Path
	}
	if s.stop != nil {
		if th := s.stop.Thread(s.stop.Process); th != nil {
			return th.Path
		}
	}
	return ""
}

// around are the scopes the signal at path p is declared in, innermost
// first.
func (s *Server) around(p string) []string {
	for {
		i := strings.LastIndexByte(p, '.')
		if i < 0 {
			return nil
		}
		if slices.ContainsFunc(s.l.Session.Scopes(),
			func(x trace.Scope) bool { return x.Path == p[:i] }) {
			return s.scopeOf(p)
		}
		p = p[:i] // a field of a record
	}
}

// The dataId of a data breakpoint: the kind, then the signal's path, or
// the quoted path of the process whose scopes the condition's names are
// looked up in, a colon and the condition. The process is in it because
// the client sends its breakpoints again at any later stop, where
// another process runs.
const (
	onSignal = "signal:"
	onWhen   = "when:"
)

// dataBreakpointInfo answers whether a value stops when it changes: a
// signal of a Signals scope, or a name or condition typed by hand.
func (s *Server) dataBreakpointInfo(o *out, req request) {
	var a struct {
		Ref     int    `json:"variablesReference"`
		Name    string `json:"name"`
		FrameID int    `json:"frameId"`
	}
	_ = json.Unmarshal(req.Arguments, &a)
	if s.l == nil {
		o.fail(req, "no testbench launched")
		return
	}
	none := func(why string) {
		o.reply(req, map[string]any{"dataId": nil, "description": why})
	}
	scopes := s.scopesAt(a.FrameID)
	if a.Ref > 0 {
		th, _ := s.frame((a.Ref + 1) / 2)
		switch {
		case th == nil:
			none("no variables " + strconv.Itoa(a.Ref))
			return
		case a.Ref%2 == 1:
			none(a.Name + " is a variable: only signals have events")
			return
		}
		scopes = s.scopeOf(th.Path)
		// The scope names a signal below the process's instance.
		if n := len(scopes); n > 0 {
			scopes = scopes[n-1:]
		}
	}
	name := strings.TrimSpace(a.Name)
	r, err := s.l.Session.Signal(name, scopes)
	id, text := onSignal+r.Path, "event on "+r.Path
	if err != nil {
		if a.Ref > 0 {
			none(err.Error())
			return
		}
		w, err2 := s.l.Session.NewWatch(0, "", name, scopes)
		if err2 != nil {
			none(better(err, err2).Error())
			return
		}
		id = onWhen + strconv.Quote(s.processAt(a.FrameID)) + ":" + name
		text = "when " + w.String()
	}
	o.reply(req, map[string]any{"dataId": id, "description": text,
		"accessTypes": []string{"write"}, "canPersist": true})
}

// better is the error to show of a text that is no signal (sig) and no
// condition (cond): a single name was meant as a signal.
func better(sig, cond error) error {
	if strings.Contains(cond.Error(), "no signal") {
		return sig
	}
	return cond
}

func (s *Server) setDataBreakpoints(o *out, req request) {
	var a struct {
		Breakpoints []struct {
			DataID     string `json:"dataId"`
			AccessType string `json:"accessType"`
			Condition  string `json:"condition"`
		} `json:"breakpoints"`
	}
	if err := json.Unmarshal(req.Arguments, &a); err != nil {
		o.fail(req, "setDataBreakpoints arguments: "+err.Error())
		return
	}
	s.data = nil
	bps := make([]breakpoint, len(a.Breakpoints))
	for i, b := range a.Breakpoints {
		s.ids++
		bps[i] = breakpoint{ID: s.ids}
		if s.l == nil {
			bps[i].Message = "no testbench launched"
			continue
		}
		w, err := s.dataWatch(s.ids, b.DataID, b.Condition)
		if b.AccessType != "" && b.AccessType != "write" {
			err = errors.New("a signal is watched for changes only")
		}
		if err != nil {
			bps[i].Message = err.Error()
			continue
		}
		bps[i].Verified, bps[i].Message = true, w.String()
		s.data = append(s.data, watchpoint{s.ids, w})
	}
	s.setWatches()
	o.reply(req, map[string]any{"breakpoints": bps})
}

func (s *Server) dataWatch(id int, data, cond string) (*simdbg.Watch,
	error,
) {
	if p, ok := strings.CutPrefix(data, onSignal); ok {
		return s.l.Session.NewWatch(id, p, cond, append(s.around(p),
			s.scopesAt(0)...))
	}
	when, ok := strings.CutPrefix(data, onWhen)
	if !ok {
		return nil, errors.New("no data " + strconv.Quote(data))
	}
	scopes := s.scopesAt(0)
	if q, err := strconv.QuotedPrefix(when); err == nil {
		if rest, ok := strings.CutPrefix(when[len(q):], ":"); ok {
			proc, _ := strconv.Unquote(q)
			when, scopes = rest, s.scopeOf(proc)
		}
	}
	if strings.TrimSpace(cond) != "" {
		when = "(" + when + ") and (" + cond + ")"
	}
	return s.l.Session.NewWatch(id, "", when, scopes)
}

// setWatches gives the session the client's data breakpoints and the
// console's.
func (s *Server) setWatches() {
	if s.l == nil {
		return
	}
	var ws []*simdbg.Watch
	for _, x := range s.data {
		ws = append(ws, x.w)
	}
	for _, x := range s.console {
		ws = append(ws, x.w)
	}
	s.l.Session.SetWatches(ws)
}

// The exception breakpoint filters.
var filters = []struct {
	id, label, about string
	severity         trace.Severity
}{
	{"note", "Reports: note and above",
		"Stops at every assertion violation and report.", trace.Note},
	{"warning", "Reports: warning and above", "Stops at an assertion " +
		"violation or report of severity warning or above.",
		trace.Warning},
	{"error", "Reports: error and above", "Stops at an assertion " +
		"violation or report of severity error or above.", trace.Error},
	{"failure", "Reports: failure", "Stops at an assertion violation " +
		"or report of severity failure.", trace.Failure},
	{"glitch", "Glitches", "Stops at every sim/glitch: a signal that " +
		"changed and changed back within one time.", trace.NoSeverity},
	{"race", "Races", "Stops where a run at another seed first " +
		"differs (sim/race); runs the testbench twice to find it.",
		trace.NoSeverity},
}

func filterList() []map[string]any {
	out := make([]map[string]any, len(filters))
	for i, f := range filters {
		out[i] = map[string]any{"filter": f.id, "label": f.label,
			"description": f.about, "default": false}
	}
	return out
}

func (s *Server) setExceptionBreakpoints(o *out, req request) {
	var a struct {
		Filters []string `json:"filters"`
	}
	_ = json.Unmarshal(req.Arguments, &a)
	al := simdbg.Alarms{}
	bps := []breakpoint{}
	for _, id := range a.Filters {
		b := breakpoint{Message: "no filter " + id}
		for _, f := range filters {
			if f.id != id {
				continue
			}
			b = breakpoint{Verified: true}
			if f.severity != trace.NoSeverity &&
				(al.Severity == trace.NoSeverity ||
					f.severity < al.Severity) {
				al.Severity = f.severity
			}
			al.Glitch = al.Glitch || id == "glitch"
			al.Race = al.Race || id == "race"
		}
		bps = append(bps, b)
	}
	if s.l != nil {
		s.l.Session.SetAlarms(al)
	}
	o.reply(req, map[string]any{"breakpoints": bps})
}

// exceptionInfo describes the report or diagnostic the run stopped
// at.
func (s *Server) exceptionInfo(o *out, req request) {
	if s.why.Reason != simdbg.ReasonException {
		o.fail(req, "the run did not stop at a report")
		return
	}
	id, _, _ := strings.Cut(s.why.Text, ":")
	o.reply(req, map[string]any{"exceptionId": id,
		"description": s.why.Text, "breakMode": "always"})
}

// evaluate answers the debug console and the values an editor hovers
// or watches: a variable of the frame, a signal, or a command.
func (s *Server) evaluate(o *out, req request) {
	var a struct {
		Expression string `json:"expression"`
		FrameID    int    `json:"frameId"`
		Context    string `json:"context"`
	}
	_ = json.Unmarshal(req.Arguments, &a)
	if s.l == nil {
		o.fail(req, "evaluate is not supported before a launch")
		return
	}
	text := strings.TrimSpace(a.Expression)
	answer := func(v string) {
		o.reply(req, map[string]any{"result": v,
			"variablesReference": 0})
	}
	word, rest, _ := strings.Cut(text, " ")
	rest = strings.TrimSpace(rest)
	if a.Context == "repl" {
		if c, ok := commands[strings.ToLower(word)]; ok {
			c.run(s, o, req, a.FrameID, rest, answer)
			return
		}
	}
	if v, ok := s.value(text, a.FrameID); ok {
		answer(v)
		return
	}
	msg := "no variable or signal " + text
	if a.Context == "repl" {
		msg += " (help lists the commands)"
	}
	o.fail(req, msg)
}

// value is the value of the variable or signal name at the stop.
func (s *Server) value(name string, frame int) (string, bool) {
	if _, f := s.frame(frame); f != nil {
		for _, v := range f.Vars {
			if strings.EqualFold(v.Name, name) {
				return clip(v.Value), true
			}
		}
	}
	r, err := s.l.Session.Signal(name, s.scopesAt(frame))
	if err != nil || s.stop == nil {
		return "", false
	}
	c, ok := s.l.Session.Why(r)
	return clip(c.Value), ok
}

func clip(v string) string {
	if len(v) > MaxValue {
		return v[:MaxValue] + "..."
	}
	return v
}

// command is a command of the debug console.
type command struct {
	usage, about string
	run          func(s *Server, o *out, req request, frame int,
		rest string, answer func(string))
}

var commandNames = []string{"help", "why", "cone", "watch", "unwatch",
	"granularity", "step", "back", "goto", "at", "start", "end",
	"fork"}

var commands map[string]command

func init() {
	commands = map[string]command{
		"help": {"help", "this list", (*Server).help},
		"why": {"why SIGNAL", "what set the signal's value, and when",
			(*Server).whyCommand},
		"cone": {"cone SIGNAL [DEPTH]", "why, for the signals the " +
			"process read too, DEPTH levels back (3)",
			(*Server).coneCommand},
		"watch": {"watch [SIGNAL] [CONDITION]", "stop on an event of " +
			"the signal that leaves the condition true, or when the " +
			"condition becomes true (watch q = 5, watch when q > 3); " +
			"alone, list them", (*Server).watchCommand},
		"unwatch": {"unwatch [N]", "remove watch N, or all",
			(*Server).unwatchCommand},
		"granularity": {"granularity [statement|process|delta|time]",
			"what the editor's step buttons step by",
			(*Server).granularityCommand},
		"step": {"step [GRANULARITY]", "step forward",
			stepCommand(simdbg.Next)},
		"back": {"back [GRANULARITY]", "step back",
			stepCommand(simdbg.StepBack)},
		"goto": {"goto N", "go to statement N", (*Server).gotoCommand},
		"at": {"at TIME [DELTA]", "go to the end of a delta cycle " +
			"(at 30 ns; at 30 ns 0)", (*Server).atCommand},
		"fork": {"fork SIGNAL = VALUE [, SIGNAL = VALUE ...]", "run " +
			"the testbench again with the signals forced from the " +
			"delta cycle of this stop on, and write its trace; this " +
			"run stays as it is", (*Server).forkCommand},
		"start": {"start", "go to the first statement",
			func(s *Server, o *out, req request, _ int, _ string,
				answer func(string),
			) {
				if !s.movable(o, req) {
					return
				}
				answer("start of the run")
				s.jumped(o, s.l.Session.Entry())
			}},
		"end": {"end", "go to the end of the run",
			func(s *Server, o *out, req request, _ int, _ string,
				answer func(string),
			) {
				if !s.movable(o, req) {
					return
				}
				answer("end of the run")
				s.jumped(o, s.l.Session.Last())
			}},
	}
}

func (s *Server) help(_ *out, _ request, _ int, _ string,
	answer func(string),
) {
	var b strings.Builder
	for _, n := range commandNames {
		b.WriteString(commands[n].usage + "\n    " + commands[n].about +
			"\n")
	}
	b.WriteString("Any other text is a variable or signal to show.")
	answer(b.String())
}

// jumped reports a move no execution request of the client asked for:
// the client is told that the run went on, then where it stopped.
func (s *Server) jumped(o *out, r simdbg.Result) {
	if !r.Cancelled {
		id := 1
		if s.stop != nil {
			id = s.stop.Process + 1
		}
		o.event("continued", map[string]any{"threadId": id,
			"allThreadsContinued": true})
	}
	s.result(o, r)
}

func (s *Server) whyCommand(o *out, req request, frame int, rest string,
	answer func(string),
) {
	s.cause(o, req, frame, rest, 0, answer)
}

// maxDepth is the default depth of the cone command.
const maxDepth = 3

func (s *Server) coneCommand(o *out, req request, frame int,
	rest string, answer func(string),
) {
	name, depth := rest, maxDepth
	if i := strings.LastIndexByte(rest, ' '); i > 0 {
		if n, err := strconv.Atoi(rest[i+1:]); err == nil && n > 0 {
			name, depth = strings.TrimSpace(rest[:i]), n
		}
	}
	s.cause(o, req, frame, name, depth, answer)
}

func (s *Server) cause(o *out, req request, frame int, name string,
	depth int, answer func(string),
) {
	c, err := s.causeOf(frame, name, depth)
	if err != nil {
		o.fail(req, err.Error())
		return
	}
	var b strings.Builder
	writeCause(&b, c, 0)
	answer(strings.TrimSuffix(b.String(), "\n"))
}

func (s *Server) causeOf(frame int, name string, depth int) (
	simdbg.Cause, error,
) {
	r, err := s.l.Session.Signal(name, s.scopesAt(frame))
	if err != nil {
		return simdbg.Cause{}, err
	}
	if s.stop == nil {
		return simdbg.Cause{}, errors.New("the run is not stopped")
	}
	c, ok := s.l.Session.Cone(r, depth)
	if !ok {
		return c, errors.New(name + " has no value yet")
	}
	return c, nil
}

// writeCause writes one line per cause, the ones it read indented
// below it.
func writeCause(b *strings.Builder, c simdbg.Cause, depth int) {
	b.WriteString(strings.Repeat("  ", depth))
	b.WriteString(c.Signal + " = " + clip(c.Value))
	if c.Initial {
		b.WriteString(", its initial value")
	} else {
		b.WriteString(" since " + pointText(c.Time, c.Delta) +
			" (was " + clip(c.Before) + ")")
	}
	switch {
	case c.Initial:
	case c.Process < 0 || c.Path == "":
		b.WriteString(", set by no known process")
	default:
		b.WriteString(", set by " + c.Path)
	}
	if c.Modeled {
		b.WriteString(" [modeled]")
	}
	if p := srcText(c.Src); p != "" {
		b.WriteString(" at " + p)
	}
	if c.Statement > 0 {
		b.WriteString(", statement " +
			strconv.FormatInt(c.Statement, 10))
	}
	b.WriteByte('\n')
	for _, r := range c.Reads {
		writeCause(b, r, depth+1)
	}
}

func srcText(r sim.SrcRef) string {
	p := r.Path
	if p == "" {
		p = r.Bundled
	}
	if p == "" || r.Line == 0 {
		return ""
	}
	return p + ":" + strconv.Itoa(r.Line)
}

func pointText(at sim.Time, delta uint32) string {
	return config.Time(at).String() + ", delta " +
		strconv.FormatUint(uint64(delta), 10)
}

func (s *Server) watchCommand(o *out, req request, frame int,
	rest string, answer func(string),
) {
	if rest == "" {
		var b strings.Builder
		for _, x := range append(append([]watchpoint{}, s.data...),
			s.console...) {
			b.WriteString(strconv.Itoa(x.id) + ": " + x.w.String() +
				"\n")
		}
		if b.Len() == 0 {
			b.WriteString("no watch\n")
		}
		answer(strings.TrimSuffix(b.String(), "\n"))
		return
	}
	w, err := s.parseWatch(frame, rest)
	if err != nil {
		o.fail(req, err.Error())
		return
	}
	s.console = append(s.console, watchpoint{w.ID, w})
	s.setWatches()
	answer("watch " + strconv.Itoa(w.ID) + ": " + w.String())
}

// parseWatch parses the watch command: "when CONDITION", or a signal
// and what follows it.
func (s *Server) parseWatch(frame int, text string) (*simdbg.Watch,
	error,
) {
	scopes := s.scopesAt(frame)
	id := s.ids + 1
	word, rest, _ := strings.Cut(text, " ")
	var w *simdbg.Watch
	var err error
	if strings.EqualFold(word, "when") {
		w, err = s.l.Session.NewWatch(id, "", rest, scopes)
	} else {
		sig, cond := word, rest
		// "q='1'": the name ends at the operator.
		if i := strings.IndexAny(word, "=/<>"); i > 0 {
			sig, cond = word[:i], text[i:]
		}
		c, ok := strings.CutPrefix(cond, "when ")
		if ok {
			cond = c
		}
		w, err = s.l.Session.NewWatch(id, sig, cond, scopes)
	}
	if err != nil {
		return nil, err
	}
	s.ids = id
	return w, nil
}

func (s *Server) unwatchCommand(o *out, req request, _ int, rest string,
	answer func(string),
) {
	if rest == "" {
		s.console = nil
		s.setWatches()
		answer("no watch of the console left")
		return
	}
	for i, x := range s.console {
		if strconv.Itoa(x.id) == rest {
			s.console = append(s.console[:i:i], s.console[i+1:]...)
			s.setWatches()
			answer("removed " + x.w.String())
			return
		}
	}
	o.fail(req, "no watch "+rest+" set in the console")
}

func (s *Server) granularityCommand(o *out, req request, _ int,
	rest string, answer func(string),
) {
	if rest != "" {
		g, ok := simdbg.ParseGranularity(strings.ToLower(rest))
		if !ok {
			o.fail(req, badGranularity(rest))
			return
		}
		s.gran = g
	}
	answer("stepping by " + s.gran.String())
}

func badGranularity(s string) string {
	return "granularity must be statement, process, delta or time, not " +
		s
}

func stepCommand(m simdbg.Move) func(*Server, *out, request, int,
	string, func(string)) {
	return func(s *Server, o *out, req request, _ int, rest string,
		answer func(string),
	) {
		g := s.gran
		if rest != "" {
			var ok bool
			g, ok = simdbg.ParseGranularity(strings.ToLower(rest))
			if !ok {
				o.fail(req, badGranularity(rest))
				return
			}
		}
		if !s.movable(o, req) {
			return
		}
		answer("by " + g.String())
		s.jumped(o, s.l.Session.Step(m, g))
	}
}

func (s *Server) gotoCommand(o *out, req request, _ int, rest string,
	answer func(string),
) {
	n, err := strconv.ParseInt(rest, 10, 64)
	if err != nil || n < 1 {
		o.fail(req, "goto wants the number of a statement")
		return
	}
	if !s.movable(o, req) {
		return
	}
	answer("statement " + rest)
	s.jumped(o, s.l.Session.Goto(n))
}

func (s *Server) atCommand(o *out, req request, _ int, rest string,
	answer func(string),
) {
	at, delta, ok := parsePoint(rest)
	if !ok {
		o.fail(req, "at wants a time, such as 30 ns, and may have a "+
			"delta")
		return
	}
	if !s.movable(o, req) {
		return
	}
	answer(rest)
	s.jumped(o, s.l.Session.GotoTime(at, delta))
}

func (s *Server) forkCommand(o *out, req request, frame int,
	rest string, answer func(string),
) {
	if s.l.Fork == nil {
		o.fail(req, "this session cannot be forked")
		return
	}
	var fs []simrun.Force
	for _, part := range strings.Split(rest, ",") {
		sig, val, ok := strings.Cut(part, "=")
		if !ok {
			o.fail(req, "fork wants SIGNAL = VALUE")
			return
		}
		f, err := s.l.Session.Force(strings.TrimSpace(sig),
			strings.TrimSpace(val), s.scopesAt(frame))
		if err != nil {
			o.fail(req, err.Error())
			return
		}
		fs = append(fs, f)
	}
	f, err := s.l.Fork(fs)
	if err != nil {
		o.fail(req, err.Error())
		return
	}
	answer("the fork " + f.Status + "; its trace is " + f.Trace +
		"\ndebug it: launch with repro " + f.Repro)
}

// parsePoint parses "TIME UNIT [DELTA]"; without a delta it is the
// last one of the time.
func parsePoint(s string) (sim.Time, uint32, bool) {
	f := strings.Fields(s)
	delta := uint32(1<<32 - 1)
	if len(f) == 3 {
		n, err := strconv.ParseUint(f[2], 10, 32)
		if err != nil {
			return 0, 0, false
		}
		delta, f = uint32(n), f[:2]
	}
	t, ok := config.ParseTime(strings.Join(f, " "))
	return sim.Time(t), delta, ok
}

// causeBody is a Cause as gohard/why answers it.
type causeBody struct {
	Signal    string      `json:"signal"`
	Value     string      `json:"value"`
	Before    string      `json:"before,omitempty"`
	Time      string      `json:"time"`
	Delta     uint32      `json:"delta"`
	Initial   bool        `json:"initial,omitempty"`
	Process   string      `json:"process,omitempty"`
	Modeled   bool        `json:"modeled,omitempty"`
	Statement int64       `json:"statement,omitempty"`
	Source    *source     `json:"source,omitempty"`
	Line      int         `json:"line,omitempty"`
	Column    int         `json:"column,omitempty"`
	Reads     []causeBody `json:"reads,omitempty"`
}

func (s *Server) causeBody(c simdbg.Cause) causeBody {
	b := causeBody{Signal: c.Signal, Value: clip(c.Value),
		Before: clip(c.Before), Time: config.Time(c.Time).String(),
		Delta: c.Delta, Initial: c.Initial, Process: c.Path,
		Modeled: c.Modeled, Statement: c.Statement,
		Source: s.sourceOf(c.Src)}
	if b.Source != nil {
		b.Line, b.Column = s.lineOut(c.Src.Line), s.colOut(c.Src.Col)
	}
	for _, r := range c.Reads {
		b.Reads = append(b.Reads, s.causeBody(r))
	}
	return b
}

// sourceOf is the source of a place, nil when it has none.
func (s *Server) sourceOf(r sim.SrcRef) *source {
	switch {
	case r.Path != "":
		return &source{Name: path.Base(r.Path), Path: filepath.Join(
			s.l.Root, filepath.FromSlash(r.Path))}
	case r.Bundled != "":
		return bundledSource(r.Bundled)
	}
	return nil
}

// whyRequest is gohard/why: {signal, frameId?, depth?} gives what set
// the signal's value (causeBody).
func (s *Server) whyRequest(o *out, req request) {
	var a struct {
		Signal  string `json:"signal"`
		FrameID int    `json:"frameId"`
		Depth   int    `json:"depth"`
	}
	_ = json.Unmarshal(req.Arguments, &a)
	if s.l == nil {
		o.fail(req, "no testbench launched")
		return
	}
	c, err := s.causeOf(a.FrameID, a.Signal, a.Depth)
	if err != nil {
		o.fail(req, err.Error())
		return
	}
	o.reply(req, s.causeBody(c))
}

// gotoRequest is gohard/goto: {statement} or {time, delta?}, a time
// such as "30 ns", moves there, forward or back.
func (s *Server) gotoRequest(o *out, req request) {
	var a struct {
		Statement int64   `json:"statement"`
		Time      string  `json:"time"`
		Delta     *uint32 `json:"delta"`
	}
	_ = json.Unmarshal(req.Arguments, &a)
	if !s.movable(o, req) {
		return
	}
	if a.Statement > 0 {
		o.reply(req, nil)
		s.jumped(o, s.l.Session.Goto(a.Statement))
		return
	}
	at, delta, ok := parsePoint(a.Time)
	if !ok {
		o.fail(req, "gohard/goto wants a statement or a time")
		return
	}
	if a.Delta != nil {
		delta = *a.Delta
	}
	o.reply(req, nil)
	s.jumped(o, s.l.Session.GotoTime(at, delta))
}
