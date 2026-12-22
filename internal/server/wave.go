package server

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/jsonrpc2"
	"github.com/connerohnesorge/gohard/v2/internal/span"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
	"github.com/connerohnesorge/gohard/v2/internal/wcp"
)

// Waveforms in the editor (#76). Three commands name signals of a run,
// by a path (tb.dut.q) or by the declaration of the name at a position,
// and run the testbench when no run on the current text has them:
//
//   - CmdShow adds the signals to the waveform viewer, over a WCP
//     connection (internal/wcp) that is made, and a Surfer started, on
//     demand;
//   - CmdCursor sets the time at which hovers and inlay hints show
//     values, here and in the viewer, and answers with the values there;
//   - CmdSignal answers with the declaration, the drivers and the loads
//     of the signals, which is what the viewer asks for with its events.
//
// The connection lives in the shell (Driver). The core holds the
// wcp.Client and sees what arrives as events, which a recorded session
// has like client messages, so it replays without a viewer (#29).

// The waveform commands.
const (
	CmdShow   = "gohard.showInWaveform"
	CmdCursor = "gohard.setWaveformCursor"
	CmdSignal = "gohard.signalInfo"
)

// WaveCommands are the waveform commands, sorted.
var WaveCommands = []string{CmdCursor, CmdShow, CmdSignal}

const titleShow = "Show in waveform"

// WaveTimeout is how long a viewer may take to answer one command:
// Surfer answers load only when the file is read.
const WaveTimeout = 15 * time.Second

// maxShown bounds the signals one command adds to the viewer, and
// maxMarkers the markers of one run.
const (
	maxShown   = 64
	maxMarkers = 200
)

// WaveArgs is the argument object of the waveform commands.
type WaveArgs struct {
	SimArgs
	// Signal is a path, instead of URI and Position.
	Signal string `json:"signal,omitempty"`
	// Time is the cursor of CmdCursor, a VHDL time ("25 ns"); without
	// it the cursor is removed. Delta picks a delta cycle of Time.
	Time  string  `json:"time,omitempty"`
	Delta *uint32 `json:"delta,omitempty"`
	// Follow is for a cursor that something else drives, the debugger's
	// stops (#74): CmdCursor then never runs a testbench. Without a run
	// on the current text it does nothing and answers with no testbench.
	Follow bool `json:"follow,omitempty"`
}

// waveState is the core's side of the viewer.
type waveState struct {
	phase  wavePhase
	client wcp.Client
	// waiting are the views to show once the connection is made.
	waiting []waveView
	// tb and run are what the viewer shows: a testbench and the number
	// of its run (simRun.n).
	tb  string
	run uint64
}

type wavePhase uint8

const (
	waveOff     wavePhase = iota
	waveDialing           // DialWave was sent
	waveOpen
)

type waveView struct {
	tag  uint64 // the work that waits for it, 0 for none
	view wcp.View
}

// Effects and their results.
type (
	// ExportWave asks the shell to export Trace (an OS path) to FST
	// for the viewer and to push WaveExported.
	ExportWave struct {
		Tag   uint64
		Trace string
		TB    string
		Run   uint64
		Show  []string // paths to add
		// Cursor, if set, is where the viewer's cursor goes.
		Cursor *trace.Time
	}
	// WaveExported is the result of ExportWave.
	WaveExported struct {
		ExportWave
		FST     string // an OS path
		Markers []wcp.Marker
		Err     string
	}
	// DialWave asks the shell for a connection to the viewer; it starts
	// one when none listens. The shell pushes WaveDialed in the end.
	DialWave struct{ Root string }
	// SendWave sends bytes to the viewer. A failure shows as
	// WaveInput.
	SendWave struct{ Data []byte }
	// CloseWave ends the connection.
	CloseWave struct{}
	// WaveDialed reports the connection, or why there is none.
	WaveDialed struct{ Err string }
	// WaveInput is what arrived from the viewer, or Err: why the
	// connection ended.
	WaveInput struct {
		Data []byte
		Err  string
	}
)

func (ExportWave) effect() {}
func (DialWave) effect()   {}
func (SendWave) effect()   {}
func (CloseWave) effect()  {}
func (WaveExported) body() {}
func (WaveDialed) body()   {}
func (WaveInput) body()    {}

// WavePending reports whether the core waits for an answer of the
// viewer: the shell then pushes a WaveInput with an error when nothing
// arrives for WaveTimeout.
func (s State) WavePending() bool {
	return s.wave.phase == waveOpen && s.wave.client.Pending()
}

// WaveAnswers is wcp.Client.Answers of the connection.
func (s State) WaveAnswers() uint64 { return s.wave.client.Answers() }

// wavePick is the result of finding the signals of a WaveArgs.
type wavePick struct {
	cmd     string
	args    WaveArgs
	cursor  *WaveCursor
	tb      string
	signals []int    // indexes into the run's waves
	done    *simDone // the run that was made for it
}

// waveCommand returns the runner of a waveform command.
func (s *State) waveCommand(cmd string, raw []json.RawMessage,
) (runner, *simJob, bool) {
	sim := s.opts.Simulator
	if sim == nil || !slices.Contains(WaveCommands, cmd) {
		return nil, nil, false
	}
	var a WaveArgs
	if len(raw) > 0 {
		_ = json.Unmarshal(raw[0], &a)
	}
	ident := func(v any) any { return v }
	job := &simJob{tb: strings.ToLower(a.Testbench)}
	follow := a.Follow && cmd == CmdCursor
	if follow {
		job = nil // it runs nothing
	}
	stop := func(msg string) (runner, *simJob, bool) {
		return runTask(Done[any](failure{msg}), ident), nil, true
	}
	pick := wavePick{cmd: cmd, args: a}
	if cmd == CmdCursor && a.Time != "" {
		t, ok := config.ParseTime(spacedTime(a.Time))
		if !ok {
			return stop("the time " + strconv.Quote(a.Time) +
				" is not a VHDL time such as 25 ns")
		}
		pick.cursor = &WaveCursor{At: trace.Time(t), Delta: a.Delta}
	}
	where := a.Signal == "" && a.Position != nil
	if a.Signal == "" && !where {
		if cmd != CmdCursor {
			return stop("no signal and no position")
		}
		if pick.cursor == nil {
			return runTask(Done[any](pick), ident), nil, true
		}
	}

	snap, runs, enc := s.snap, s.runs, s.enc
	locs := Done[[]Location](nil)
	if where {
		d, ok := snap.Document(a.URI)
		if !ok {
			return stop("unknown document " + a.URI)
		}
		locs = s.an.Definition(Query{Snap: snap, URI: a.URI,
			Offset: offset(d.index, *a.Position, enc)})
	}
	// The testbench of a path is its first name.
	named := strings.ToLower(a.Testbench)
	if named == "" && a.Signal != "" {
		named, _, _ = strings.Cut(strings.ToLower(a.Signal), ".")
	}
	order := []string{s.wave.tb}
	if s.cursor != nil {
		order = append(order, s.cursor.Testbench)
	}
	order = append(order, sortedKeys(runs)...)

	t := Chain(locs, func(ls []Location) Task[any] {
		// match returns the signals of w that are meant; ok is false
		// when it has none.
		match := func(w *Waves) ([]int, bool) {
			switch {
			case w == nil:
				return nil, false
			case a.Signal != "":
				i, ok := w.Find(a.Signal)
				return []int{i}, ok
			case where:
				var out []int
				for _, l := range ls {
					out = append(out, w.Declared(l.URI, l.Span)...)
				}
				slices.Sort(out)
				return slices.Compact(out), len(out) > 0
			}
			return nil, true
		}
		return Chain(sim.Testbenches(snap), func(bs []Testbench,
		) Task[any] {
			if named != "" {
				b, ok := pick1(bs, named)
				if !ok {
					return Done[any](failure{"no testbench " + named})
				}
				bs = []Testbench{b}
			}
			for _, tb := range order {
				r, ran := runs[tb]
				b, ok := pick1(bs, tb)
				if !ran || !ok || r.deps != b.Deps ||
					a.Seed != nil && *a.Seed != r.seed {
					continue
				}
				if sigs, ok := match(r.waves); ok {
					p := pick
					p.tb, p.signals = tb, sigs
					return Done[any](p)
				}
			}
			if follow {
				return Done[any](pick)
			}
			seed := snap.Config.Simulation.Seed
			if a.Seed != nil {
				seed = *a.Seed
			}
			return s.waveRun(sim, snap, bs, seed, func(d simDone) (any,
				bool,
			) {
				sigs, ok := match(d.res.Waves)
				p := pick
				p.tb, p.signals, p.done = d.tb, sigs, &d
				return p, ok
			})
		})
	})
	return runTask(t, ident), job, true
}

// spacedTime writes 25ns, which needs no quotes in a shell, as 25 ns.
func spacedTime(s string) string {
	n := strings.TrimLeft(s, "0123456789")
	if n == "" || n == s || n[0] == ' ' {
		return s
	}
	return s[:len(s)-len(n)] + " " + n
}

func pick1(bs []Testbench, name string) (Testbench, bool) {
	for _, b := range bs {
		if b.Name == name {
			return b, true
		}
	}
	return Testbench{}, false
}

// waveRun runs the testbenches bs one after the other until ok accepts
// a run.
func (s *State) waveRun(sim Simulator, snap *Snapshot, bs []Testbench,
	seed uint64, ok func(simDone) (any, bool),
) Task[any] {
	if len(bs) == 0 {
		return Done[any](failure{"no run records that signal"})
	}
	b := bs[0]
	return Chain(sim.Simulate(snap, b.Name, seed), func(r SimResult,
	) Task[any] {
		if !r.Ran && len(bs) == 1 {
			return Done[any](failure{b.Name +
				" did not run: the design has errors"})
		}
		if v, ok := ok(simDone{tb: b.Name, uri: b.URI, deps: b.Deps,
			res: r}); ok {
			return Done(v)
		}
		return s.waveRun(sim, snap, bs[1:], seed, ok)
	})
}

// wavePicked carries a waveform command out on the signals it found.
func (s *State) wavePicked(o *out, w work, p wavePick) {
	if p.done != nil {
		s.recordRun(o, *p.done)
	}
	run := s.runs[p.tb]
	var paths []string
	for _, i := range p.signals {
		paths = append(paths, run.waves.Signals[i].Path)
	}
	switch p.cmd {
	case CmdShow:
		s.showWave(o, w, p.tb, run, paths)
	case CmdCursor:
		s.setCursor(o, w, p, run, paths)
	case CmdSignal:
		out := struct {
			Testbench string       `json:"testbench"`
			Signals   []signalInfo `json:"signals"`
		}{p.tb, []signalInfo{}}
		for _, i := range p.signals {
			out.Signals = append(out.Signals, s.signalInfo(run.waves, i))
		}
		s.respond(o, w.reqID, out)
	}
}

type signalInfo struct {
	Signal      string       `json:"signal"`
	Declaration *lspLocation `json:"declaration"`
	// The processes that drive and read the signal, and the signals
	// add_drivers and add_loads show for it.
	DrivenBy []string `json:"drivenBy"`
	Drivers  []string `json:"drivers"`
	ReadBy   []string `json:"readBy"`
	Loads    []string `json:"loads"`
}

func (s *State) signalInfo(w *Waves, i int) signalInfo {
	g := w.Signals[i]
	v := signalInfo{Signal: g.Path,
		DrivenBy: w.ProcessNames(g.Drivers), Drivers: w.DriversOf(i),
		ReadBy: w.ProcessNames(g.Loads), Loads: w.LoadsOf(i)}
	if v.Drivers == nil {
		v.Drivers = []string{}
	}
	if v.Loads == nil {
		v.Loads = []string{}
	}
	if d, ok := s.snap.Document(g.URI); ok {
		v.Declaration = &lspLocation{d.URI, toRange(d.index, g.Span,
			s.enc)}
	}
	return v
}

// showWave exports the trace of run, unless the viewer shows it already,
// and adds paths to the viewer. The request w stays open until the
// viewer has them.
func (s *State) showWave(o *out, w work, tb string, run simRun,
	paths []string,
) {
	if run.trace == "" || s.root == "" {
		s.fail(o, w.reqID, jsonrpc2.CodeRequestFailed,
			"the run left no trace to show")
		return
	}
	if len(paths) > maxShown {
		s.popup(o, LogWarning, "showing "+strconv.Itoa(maxShown)+
			" of "+strconv.Itoa(len(paths))+" signals")
		paths = paths[:maxShown]
	}
	s.waitForWave(w, waveWait{tb: tb, shown: paths})
	s.exportWave(o, w.id, tb, run, paths)
}

// waitForWave keeps the request w open as work without a slice: it can
// be cancelled and is answered when the server shuts down.
func (s *State) waitForWave(w work, v waveWait) {
	w.run, w.sim, w.wave = nil, &simJob{}, &v
	s.setWork(w)
	s.byRequest = cloneSet(s.byRequest, w.reqID.String(), w.id)
}

// waveWait is a request that waits for the viewer.
type waveWait struct {
	tb, fst string
	shown   []string
	// trace, if set, is opened with waveform.Open when there is no
	// connection to a viewer.
	trace string
}

func (s *State) exportWave(o *out, tag uint64, tb string, run simRun,
	paths []string,
) {
	o.do(ExportWave{Tag: tag, TB: tb, Run: run.n, Show: paths,
		Trace: filepath.Join(s.root, filepath.FromSlash(run.trace))})
}

func (s *State) waveExported(o *out, e WaveExported) {
	if s.phase != phaseRunning {
		return
	}
	if e.Err != "" {
		s.waveDone(o, wcp.Done{Tag: e.Tag, Errors: []string{e.Err}})
		return
	}
	if w, ok := s.work[e.Tag]; ok && w.wave != nil {
		v := *w.wave
		v.fst = e.FST
		w.wave = &v
		s.setWork(w)
	}
	v := wcp.View{File: e.FST, Variables: e.Show,
		// The file was written again: another run may be in it.
		Reload:     s.wave.tb != e.TB || s.wave.run != e.Run,
		SetMarkers: true, Markers: e.Markers}
	if len(e.Show) > 0 {
		v.Focus = e.Show[0]
	}
	if s.cursor != nil && s.cursor.Testbench == e.TB {
		at := int64(s.cursor.At)
		v.Cursor = &at
	}
	if e.Cursor != nil {
		at := int64(*e.Cursor)
		v.Cursor = &at
	}
	s.wave.tb, s.wave.run = e.TB, e.Run
	s.show(o, waveView{e.Tag, v})
}

// show displays v, once there is a connection.
func (s *State) show(o *out, v waveView) {
	switch s.wave.phase {
	case waveOff:
		s.wave.phase = waveDialing
		o.do(DialWave{Root: s.root})
		fallthrough
	case waveDialing:
		s.wave.waiting = append(slices.Clip(s.wave.waiting), v)
	case waveOpen:
		c, b, hs := s.wave.client.Show(v.tag, v.view)
		s.wave.client = c
		s.sendWave(o, b)
		s.happened(o, hs)
	}
}

func (s *State) sendWave(o *out, b []byte) {
	if len(b) > 0 {
		o.do(SendWave{b})
	}
}

func (s *State) waveDialed(o *out, e WaveDialed) {
	if s.wave.phase != waveDialing {
		return
	}
	vs := s.wave.waiting
	s.wave.waiting = nil
	if e.Err != "" {
		s.wave = waveState{}
		for _, v := range vs {
			if w, ok := s.work[v.tag]; ok && w.wave != nil &&
				w.wave.trace != "" {
				s.finish(o, w)
				o.do(OpenWaveform{ID: w.reqID, Root: s.root,
					Trace: w.wave.trace})
				continue
			}
			s.waveDone(o, wcp.Done{Tag: v.tag, Errors: []string{e.Err}})
		}
		return
	}
	s.wave.phase = waveOpen
	c, b := wcp.Client{}.Open()
	s.wave.client = c
	s.sendWave(o, b)
	for _, v := range vs {
		s.show(o, v)
	}
}

func (s *State) waveInput(o *out, e WaveInput) {
	if s.wave.phase != waveOpen {
		return
	}
	why := e.Err
	if why == "" {
		c, b, hs, err := s.wave.client.Receive(e.Data)
		s.wave.client = c
		s.sendWave(o, b)
		s.happened(o, hs)
		if err == nil {
			return
		}
		why = "it does not speak WCP: " + err.Error()
	}
	_, hs := s.wave.client.Fail("the connection to the waveform " +
		"viewer ended: " + why)
	s.wave = waveState{}
	o.do(CloseWave{})
	s.log(o, LogInfo, "the connection to the waveform viewer ended: "+
		why)
	s.happened(o, hs)
}

func (s *State) happened(o *out, hs []wcp.Happened) {
	for _, h := range hs {
		switch {
		case h.Done != nil:
			s.waveDone(o, *h.Done)
		case h.Asked != nil:
			s.waveAsked(o, *h.Asked)
		}
	}
}

// waveDone ends one view: it answers the request that waits for it, or
// shows what went wrong with one the user did not ask for here.
func (s *State) waveDone(o *out, d wcp.Done) {
	if s.phase == phaseExited {
		return
	}
	w, ok := s.work[d.Tag]
	if !ok || w.wave == nil {
		for _, e := range d.Errors {
			s.popup(o, LogWarning, e)
		}
		if len(d.Missing) > 0 {
			s.popup(o, LogWarning, missingMessage(d.Missing))
		}
		return // or the request was cancelled
	}
	s.finish(o, w)
	if len(d.Errors) > 0 {
		msg := strings.Join(d.Errors, "; ")
		if w.wave.fst != "" {
			msg += " (the waveform is in " + s.rel(w.wave.fst) + ")"
		}
		s.fail(o, w.reqID, jsonrpc2.CodeRequestFailed, msg)
		return
	}
	res := struct {
		Testbench string   `json:"testbench"`
		FST       string   `json:"fst"`
		Signals   []string `json:"signals"`
		Missing   []string `json:"missing,omitempty"`
	}{w.wave.tb, s.rel(w.wave.fst), []string{}, d.Missing}
	for _, p := range w.wave.shown {
		if !slices.Contains(d.Missing, p) {
			res.Signals = append(res.Signals, p)
		}
	}
	if len(d.Missing) > 0 {
		s.popup(o, LogWarning, missingMessage(d.Missing))
	}
	s.respond(o, w.reqID, res)
}

func missingMessage(m []string) string {
	return "the waveform file does not have " + strings.Join(m, ", ")
}

// rel is an OS path as shown to the user.
func (s *State) rel(name string) string {
	if r, err := filepath.Rel(s.root, name); err == nil {
		return filepath.ToSlash(r)
	}
	return name
}

// popup shows a message to the user (window/showMessage).
func (s *State) popup(o *out, typ int, msg string) {
	o.notify("window/showMessage", struct {
		Type    int    `json:"type"`
		Message string `json:"message"`
	}{typ, msg})
}

// waveAsked carries out what the user asked for in the viewer.
func (s *State) waveAsked(o *out, a wcp.Asked) {
	if s.phase != phaseRunning {
		return
	}
	run, ran := s.runs[s.wave.tb]
	if !ran {
		// showProof: only a run of a testbench has its declarations.
		s.popup(o, LogInfo, "the declaration, drivers and loads of "+
			a.Variable+" are only known in the run of a testbench")
		return
	}
	i, ok := run.waves.Find(a.Variable)
	if !ok {
		s.popup(o, LogWarning, "the last run of "+s.wave.tb+
			" has no signal "+a.Variable)
		return
	}
	var add []string
	what := "drivers"
	switch a.Event {
	case wcp.GotoDeclaration:
		s.gotoDeclaration(o, s.signalInfo(run.waves, i))
		return
	case wcp.AddDrivers:
		add = run.waves.DriversOf(i)
	case wcp.AddLoads:
		add, what = run.waves.LoadsOf(i), "loads"
	}
	if len(add) == 0 {
		s.popup(o, LogInfo, a.Variable+" has no "+what+
			" that are signals")
		return
	}
	if len(add) > maxShown {
		s.popup(o, LogWarning, "showing "+strconv.Itoa(maxShown)+
			" of "+strconv.Itoa(len(add))+" "+what)
		add = add[:maxShown]
	}
	s.show(o, waveView{view: wcp.View{File: s.wave.client.File(),
		Variables: add}})
}

// gotoDeclaration opens a declaration in the editor.
func (s *State) gotoDeclaration(o *out, g signalInfo) {
	d := g.Declaration
	if d == nil {
		s.popup(o, LogInfo, g.Signal+" is declared in no file of "+
			"the project")
		return
	}
	if !s.showDocument {
		p, _ := URIToPath(d.URI)
		s.popup(o, LogInfo, g.Signal+" is declared at "+s.rel(p)+":"+
			strconv.Itoa(d.Range.Start.Line+1))
		return
	}
	s.nextOut++
	o.send(&jsonrpc2.Request{ID: jsonrpc2.IntID(s.nextOut),
		Method: "window/showDocument", Params: marshal(struct {
			URI       string `json:"uri"`
			TakeFocus bool   `json:"takeFocus"`
			Selection Range  `json:"selection"`
		}{d.URI, true, d.Range})})
}

// setCursor sets or removes the cursor and answers with the values of
// the signals there.
func (s *State) setCursor(o *out, w work, p wavePick, run simRun,
	paths []string,
) {
	type result struct {
		Testbench string      `json:"testbench"`
		Time      string      `json:"time"`
		Values    []WaveValue `json:"values"`
	}
	if p.cursor == nil {
		s.cursor = nil
		s.refreshHints(o)
		s.respond(o, w.reqID, result{Values: []WaveValue{}})
		return
	}
	if p.tb == "" { // Follow, and no run to follow in
		s.respond(o, w.reqID, result{Values: []WaveValue{}})
		return
	}
	c := *p.cursor
	c.Testbench = p.tb
	res := result{p.tb, c.Time(), []WaveValue{}}
	err := errors.New("the run left no trace")
	if run.files != nil {
		var r *trace.Reader
		if r, err = openRun(*run.files); err == nil {
			res.Values, err = valuesAt(r, paths, c)
		}
	}
	if err != nil {
		s.fail(o, w.reqID, jsonrpc2.CodeRequestFailed, err.Error())
		return
	}
	s.cursor = &c
	s.refreshHints(o)
	s.respond(o, w.reqID, res)
	if s.wave.phase == waveOpen && s.wave.tb == p.tb &&
		s.wave.run == run.n && s.wave.client.File() != "" {
		at := int64(c.At)
		s.show(o, waveView{view: wcp.View{File: s.wave.client.File(),
			Cursor: &at}})
	}
}

func valuesAt(r *trace.Reader, paths []string, c WaveCursor,
) ([]WaveValue, error) {
	out := []WaveValue{}
	for _, p := range paths {
		v, ok, err := ValueOf(r, p, c)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, v)
		}
	}
	return out, nil
}

// cursorRun returns the run at the cursor when the document uri still
// has the text of that run.
func (s *State) cursorRun(uri string) (simRun, bool) {
	if s.cursor == nil {
		return simRun{}, false
	}
	r, ok := s.runs[s.cursor.Testbench]
	return r, ok && r.files != nil && r.waves != nil &&
		s.sameText(r, uri)
}

func (s *State) sameText(r simRun, uri string) bool {
	a, ok := r.snap.Document(uri)
	b, ok2 := s.snap.Document(uri)
	return ok && ok2 && (a == b || string(a.Text()) == string(b.Text()))
}

// showActions adds the code action of CmdShow for the signals declared by
// the name at q, when a run on the current text has them.
func (s *State) showActions(q Query, run runner) runner {
	if len(s.runs) == 0 {
		return run
	}
	same := func(v any) any { return v }
	runs, st := s.runs, *s
	def := s.an.Definition(q)
	return thenRunner{run, func(res any) runner {
		var items []json.RawMessage
		if _, ok := res.(failure); ok ||
			json.Unmarshal(marshal(res), &items) != nil {
			return runTask(Done(res), same)
		}
		return runTask(mapTask(def, func(ls []Location) any {
			for _, tb := range sortedKeys(runs) {
				r := runs[tb]
				for _, l := range ls {
					if !st.sameText(r, l.URI) {
						continue
					}
					sigs := r.waves.Declared(l.URI, l.Span)
					if len(sigs) == 0 {
						continue
					}
					return append(items, showAction(r, tb, sigs, l,
						st.enc))
				}
			}
			return items
		}), same)
	}}
}

func showAction(r simRun, tb string, sigs []int, l Location,
	enc span.Encoding,
) json.RawMessage {
	d, _ := r.snap.Document(l.URI)
	title := titleShow + " (" + string(d.Text()[l.Span.Start:l.Span.End]) +
		")"
	pos := toRange(d.index, l.Span, enc).Start
	a := WaveArgs{SimArgs: SimArgs{Testbench: tb, URI: l.URI,
		Position: &pos}}
	if len(sigs) == 1 {
		a = WaveArgs{SimArgs: SimArgs{Testbench: tb},
			Signal: r.waves.Signals[sigs[0]].Path}
	}
	type command struct {
		Title     string     `json:"title"`
		Command   string     `json:"command"`
		Arguments []WaveArgs `json:"arguments"`
	}
	return marshal(struct {
		Title   string  `json:"title"`
		Command command `json:"command"`
	}{title, command{title, CmdShow, []WaveArgs{a}}})
}

// decorateWave adds the values at the cursor to a hover and to the
// inlay hints. An answer without a cursor is as before.
func (s *State) decorateWave(method string, q Query, p docParams,
	run runner,
) runner {
	same := func(v any) any { return v }
	if method == "textDocument/codeAction" {
		if d, ok := q.Snap.Document(q.URI); ok && p.Range != nil {
			q.Offset = toSpan(d.index, *p.Range, s.enc).Start
		}
		return s.showActions(q, run)
	}
	if method != "textDocument/hover" &&
		method != "textDocument/inlayHint" {
		return run
	}
	r, ok := s.cursorRun(q.URI)
	if !ok {
		return run
	}
	c, cv := *s.cursor, conv{snap: q.Snap, enc: s.enc}
	if method == "textDocument/hover" {
		def := s.an.Definition(q)
		st := *s
		return thenRunner{run, func(res any) runner {
			if _, ok := res.(failure); ok {
				return runTask(Done(res), same)
			}
			return runTask(mapTask(def, func(ls []Location) any {
				var paths []string
				for _, l := range ls {
					if !st.sameText(r, l.URI) {
						continue
					}
					for _, i := range r.waves.Declared(l.URI, l.Span) {
						paths = append(paths, r.waves.Signals[i].Path)
					}
				}
				return hoverValues(res, r, paths, c)
			}), same)
		}}
	}
	var span Span
	if d, ok := q.Snap.Document(q.URI); ok {
		span.End = len(d.Text())
		if p.Range != nil {
			span = toSpan(d.index, *p.Range, s.enc)
		}
	}
	return thenRunner{run, func(res any) runner {
		if _, ok := res.(failure); ok {
			return runTask(Done(res), same)
		}
		var items []json.RawMessage
		_ = json.Unmarshal(marshal(res), &items)
		var more []json.RawMessage
		_ = json.Unmarshal(marshal(cv.inlayHints(q.URI,
			valueHints(r, q.URI, span, c))), &more)
		items = append(items, more...)
		if items == nil {
			items = []json.RawMessage{}
		}
		return runTask(Done[any](items), same)
	}}
}

// maxHintValues is how many distinct values one inlay hint shows.
const maxHintValues = 3

// valueHints are the values at c of the signals declared in span of the
// document uri, one hint after each name. A declaration in a unit with
// several instances has the distinct values of them all.
func valueHints(r simRun, uri string, span Span, c WaveCursor,
) []InlayHint {
	rd, err := openRun(*r.files)
	if err != nil {
		return nil
	}
	type decl struct {
		at   int
		vals []string
	}
	var ds []decl
	for _, i := range r.waves.Declared(uri, span) {
		g := r.waves.Signals[i]
		if g.Span.End < span.Start || g.Span.End > span.End {
			continue
		}
		v, ok, err := ValueOf(rd, g.Path, c)
		if err != nil || !ok {
			continue
		}
		k := slices.IndexFunc(ds, func(d decl) bool {
			return d.at == g.Span.End
		})
		if k < 0 {
			k = len(ds)
			ds = append(ds, decl{at: g.Span.End})
		}
		if !slices.Contains(ds[k].vals, v.Value) {
			ds[k].vals = append(ds[k].vals, v.Value)
		}
	}
	slices.SortFunc(ds, func(a, b decl) int { return a.at - b.at })
	var out []InlayHint
	for _, d := range ds {
		l := strings.Join(d.vals[:min(len(d.vals), maxHintValues)], " | ")
		if len(d.vals) > maxHintValues {
			l += " | …"
		}
		out = append(out, InlayHint{Offset: d.at, Label: "= " + l,
			PadLeft: true})
	}
	return out
}

// hoverValues adds the values of paths at c to the hover res.
func hoverValues(res any, r simRun, paths []string, c WaveCursor) any {
	rd, err := openRun(*r.files)
	if err != nil {
		return res
	}
	if len(paths) > maxShown {
		paths = paths[:maxShown]
	}
	vs, err := valuesAt(rd, paths, c)
	if err != nil || len(vs) == 0 {
		return res
	}
	var h struct {
		Contents struct {
			Kind  string `json:"kind"`
			Value string `json:"value"`
		} `json:"contents"`
		Range *Range `json:"range,omitempty"`
	}
	_ = json.Unmarshal(marshal(res), &h)
	h.Contents.Kind = "markdown"
	t := "At " + c.Time() + " in " + c.Testbench + ":\n"
	for _, v := range vs {
		t += "\n- `" + v.Signal + "` = `" + v.Value + "`"
		if len(v.Deltas) > 1 {
			for i, d := range v.Deltas {
				sep := ", "
				if i == 0 {
					sep = " (delta "
				}
				t += sep + strconv.FormatUint(uint64(d.Delta), 10) +
					": `" + d.Value + "`"
			}
			t += ")"
		}
	}
	if h.Contents.Value != "" {
		t = strings.TrimRight(h.Contents.Value, "\n") + "\n\n---\n\n" + t
	}
	h.Contents.Value = t
	return h
}

// waveAction is a `gohard lsp` action that sends one waveform command
// for the signal at --at, or for the one named by its argument.
func waveAction(name, cmd, summary, synopsis string,
	args func([]string, *WaveArgs) error,
) Action {
	return Action{Name: name, Method: "workspace/executeCommand",
		Summary: summary, Args: synopsis,
		Params: func(uri string, pos Position, in []string) (any, error) {
			a := WaveArgs{SimArgs: SimArgs{URI: uri, Position: &pos}}
			if err := args(in, &a); err != nil {
				return nil, errors.New("gohard lsp " + name + " " +
					err.Error())
			}
			return struct {
				Command   string     `json:"command"`
				Arguments []WaveArgs `json:"arguments"`
			}{cmd, []WaveArgs{a}}, nil
		}}
}

func init() {
	signal := func(in []string, a *WaveArgs) error {
		if len(in) > 1 {
			return errors.New("takes at most one argument, the path " +
				"of a signal")
		}
		if len(in) == 1 {
			a.Signal = in[0]
		}
		return nil
	}
	RegisterAction(waveAction("show-waveform", CmdShow,
		"Show in waveform: add the signal at the position, or SIGNAL, "+
			"to Surfer", "[SIGNAL]", signal))
	RegisterAction(waveAction("signal", CmdSignal,
		"the declaration, drivers and loads of the signal at the "+
			"position, or of SIGNAL", "[SIGNAL]", signal))
	RegisterAction(waveAction("values", CmdCursor,
		"the values of the signal at the position at TIME (such as "+
			"25ns), or after its delta cycle DELTA", "TIME [DELTA]",
		func(in []string, a *WaveArgs) error {
			if len(in) < 1 || len(in) > 2 {
				return errors.New("needs a time such as 25ns, and " +
					"takes a delta")
			}
			a.Time = in[0]
			if len(in) == 2 {
				d, err := strconv.ParseUint(in[1], 10, 32)
				if err != nil {
					return errors.New("needs a delta that is a whole " +
						"number, not " + strconv.Quote(in[1]))
				}
				n := uint32(d)
				a.Delta = &n
			}
			return nil
		}))
}
