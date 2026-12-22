package ide

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v2/internal/jsonrpc2"
	"github.com/connerohnesorge/gohard/v2/internal/repro"
	"github.com/connerohnesorge/gohard/v2/internal/server"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
	"github.com/connerohnesorge/gohard/v2/internal/wcp"
	"github.com/connerohnesorge/gohard/v2/internal/wcp/wcptest"
)

// editor is a client on an in-memory server with this analyzer.
type editor struct {
	t    *testing.T
	sim  *simenv.Sim
	d    *server.Driver
	id   int64
	sent []jsonrpc2.Message // what the server sent
}

func options() server.Options {
	a := New(Options{ToolVersion: "test"})
	return server.Options{Version: "test", Analyzer: a, Simulator: a}
}

// clientEnv is a simulated machine with the project p in /work.
func clientEnv(p project, o simenv.Options) *simenv.Sim {
	o.Files = map[string][]byte{}
	for n, b := range p {
		o.Files[path.Join("/work", n)] = b
	}
	o.Dir = "/work"
	return simenv.New(o)
}

const initialize = `{"jsonrpc":"2.0","id":0,"method":"initialize",` +
	`"params":{"rootUri":"file:///work","capabilities":{"general":` +
	`{"positionEncodings":["utf-8"]},"window":{"showDocument":` +
	`{"support":true}},"workspace":{"inlayHint":` +
	`{"refreshSupport":true}}}}}`

func newEditor(t *testing.T, sim *simenv.Sim) *editor {
	t.Helper()
	c := &editor{t: t, sim: sim}
	c.d = server.NewDriver(options(), sim.Env(), 1,
		func(s server.Send) error {
			c.sent = append(c.sent, s.Msg)
			return nil
		})
	c.deliver(initialize)
	c.deliver(`{"jsonrpc":"2.0","method":"initialized","params":{}}`)
	return c
}

func (c *editor) deliver(body string) {
	c.t.Helper()
	if err := c.d.Deliver([]byte(body)); err != nil {
		c.t.Fatal(err)
	}
	if err := c.d.Settle(); err != nil {
		c.t.Fatal(err)
	}
}

// request sends a request and returns its response, which must be the
// only one.
func (c *editor) request(method string, params any) *jsonrpc2.Response {
	c.t.Helper()
	c.id++
	b, err := json.Marshal(params)
	if err != nil {
		c.t.Fatal(err)
	}
	n := len(c.sent)
	c.deliver(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q,`+
		`"params":%s}`, c.id, method, b))
	var got *jsonrpc2.Response
	for _, m := range c.sent[n:] {
		if r, ok := m.(*jsonrpc2.Response); ok {
			if got != nil {
				c.t.Fatalf("%s was answered twice", method)
			}
			got = r
		}
	}
	if got == nil {
		c.t.Fatalf("%s was not answered", method)
	}
	return got
}

// command runs a command; its error is returned as text.
func (c *editor) command(name string, args server.WaveArgs, out any,
) string {
	c.t.Helper()
	r := c.request("workspace/executeCommand", map[string]any{
		"command": name, "arguments": []any{args}})
	if r.Error != nil {
		return r.Error.Message
	}
	if out != nil {
		if err := json.Unmarshal(r.Result, out); err != nil {
			c.t.Fatal(err)
		}
	}
	return ""
}

// since returns the messages of a method sent after the first n.
func (c *editor) since(n int, method string) []string {
	var out []string
	for _, m := range c.sent[n:] {
		switch m := m.(type) {
		case *jsonrpc2.Request:
			if m.Method == method {
				out = append(out, string(m.Params))
			}
		case *jsonrpc2.Notification:
			if m.Method == method {
				out = append(out, string(m.Params))
			}
		}
	}
	return out
}

func posOf(src, s string) *server.Position {
	i := strings.Index(src, s)
	line := strings.Count(src[:i], "\n")
	return &server.Position{Line: line,
		Character: i - strings.LastIndex(src[:i], "\n") - 1}
}

func surferOn(s *wcptest.Surfer) map[string]simenv.Listener {
	return map[string]simenv.Listener{
		wcp.DefaultAddr: {Accept: s.Accept}}
}

const waveURI = "file:///work/tb.vhd"

// waveSrc is wavesSrc with a report for a marker.
var waveSrc = strings.Replace(wavesSrc, "    wait for 1 ns;\n",
	"    wait for 1 ns;\n    assert false report \"late\" severity "+
		"warning;\n", 1)

type shownResult struct {
	Testbench, FST string
	Signals        []string
}

// TestShowInWaveform: the editor and the viewer drive each other.
func TestShowInWaveform(t *testing.T) {
	sf := &wcptest.Surfer{}
	c := newEditor(t, clientEnv(project{"tb.vhd": []byte(waveSrc)},
		simenv.Options{Listeners: surferOn(sf)}))

	// By a use of the name: every instance, and no run was made before.
	var res shownResult
	if e := c.command(server.CmdShow, server.WaveArgs{SimArgs: server.
		SimArgs{URI: waveURI, Position: posOf(waveSrc, "r <= d")}},
		&res); e != "" {
		t.Fatal(e)
	}
	if res.Testbench != "tb" || res.FST != ".gohard/traces/tb-0.fst" ||
		!slices.Equal(res.Signals, []string{"tb.u0.r", "tb.u1.r"}) {
		t.Errorf("shown %+v", res)
	}
	if filepath.ToSlash(sf.File) != "/work/.gohard/traces/tb-0.fst" {
		t.Errorf("the viewer has %q open", sf.File)
	}
	if got := strings.Join(sf.Shown(), "|"); got !=
		"tb.u0.r|tb.u1.r|@1000000 warning: late" ||
		sf.Items[sf.Focus] != "tb.u0.r" {
		t.Errorf("the viewer shows %s, focus %d", got, sf.Focus)
	}

	// By a path. The run and the file are up to date.
	sf.Log = nil
	if e := c.command(server.CmdShow, server.WaveArgs{Signal: "tb.b"},
		nil); e != "" {
		t.Error(e)
	}
	if got := strings.Join(sf.Log, " "); got != "remove_items "+
		"add_markers add_variables focus_item" && got !=
		"add_variables remove_items add_markers focus_item" {
		t.Errorf("sent %s", got)
	}

	// The user asks in the viewer; the events come with the answer to
	// the next command.
	ask := func(event, variable string) int {
		n := len(c.sent)
		done := false
		sf.Click = func(string) (string, string) {
			if done {
				return "", ""
			}
			done = true
			return event, variable
		}
		if e := c.command(server.CmdCursor, server.WaveArgs{Signal: "tb.b",
			Time: "1 ns"}, nil); e != "" {
			t.Error(e)
		}
		sf.Click = nil
		return n
	}
	n := ask(wcp.GotoDeclaration, "tb.u1.r")
	p := posOf(waveSrc, "r : std_logic")
	want := fmt.Sprintf(`{"uri":%q,"takeFocus":true,"selection":`+
		`{"start":{"line":%d,"character":%d},"end":{"line":%d,`+
		`"character":%d}}}`, waveURI, p.Line, p.Character, p.Line,
		p.Character+1)
	if got := c.since(n, "window/showDocument"); !slices.Equal(got,
		[]string{want}) {
		t.Errorf("goto_declaration sent %q, want %s", got, want)
	}
	ask(wcp.AddDrivers, "tb.p.x")
	if !slices.Contains(sf.Shown(), "tb.v") {
		t.Errorf("add_drivers: the viewer shows %q", sf.Shown())
	}
	ask(wcp.AddLoads, "tb.a")
	ask(wcp.AddLoads, "tb.v")
	if !slices.Contains(sf.Shown(), "tb.p.y") {
		t.Errorf("add_loads: the viewer shows %q", sf.Shown())
	}
	n = ask(wcp.AddLoads, "tb.p.x")
	if got := c.since(n, "window/showMessage"); len(got) != 1 ||
		!strings.Contains(got[0], "tb.p.x has no loads") {
		t.Errorf("add_loads of an end point: %q", got)
	}
	n = ask(wcp.GotoDeclaration, "tb.gone")
	if got := c.since(n, "window/showMessage"); len(got) != 1 ||
		!strings.Contains(got[0], "has no signal tb.gone") {
		t.Errorf("an unknown variable: %q", got)
	}
	if sf.Cursor != 1000000 {
		t.Errorf("the cursor is at %d fs, want 1 ns", sf.Cursor)
	}

	// A rerun reloads the file and replaces the marker.
	sf.Log = nil
	c.request("workspace/executeCommand", map[string]any{
		"command": server.CmdRun, "arguments": []any{
			server.SimArgs{Testbench: "tb"}}})
	if got := strings.Join(sf.Log, " "); !strings.HasPrefix(got,
		"reload remove_items add_markers") {
		t.Errorf("a rerun sent %q", got)
	}
	marks := 0
	for _, s := range sf.Shown() {
		if s[0] == '@' {
			marks++
		}
	}
	if marks != 1 {
		t.Errorf("%d markers after a rerun: %q", marks, sf.Shown())
	}

	// The run at another seed is another file with the same signals.
	seed := uint64(1)
	was := sf.Shown()
	c.request("workspace/executeCommand", map[string]any{
		"command": server.CmdRun, "arguments": []any{
			server.SimArgs{Testbench: "tb", Seed: &seed}}})
	slices.Sort(was)
	now := sf.Shown()
	slices.Sort(now)
	if filepath.ToSlash(sf.File) != "/work/.gohard/traces/tb-1.fst" ||
		!slices.Equal(was, now) {
		t.Errorf("seed 1: %s shows %q, before %q", sf.File, now, was)
	}
	if bad := c.since(0, "window/showMessage"); len(bad) != 2 {
		t.Errorf("messages %q", bad)
	}
}

// TestRecordedSurfer plays a live session with Surfer 0.7.0 back: the
// server must send the recorded bytes, and act on the clicks in it.
func TestRecordedSurfer(t *testing.T) {
	b, err := os.ReadFile("../wcp/testdata/surfer-editor.txt")
	if err != nil {
		t.Fatal(err)
	}
	// Paths go out as the OS writes them.
	const dir = "/work/.gohard/traces/"
	native, _ := json.Marshal(filepath.FromSlash(dir))
	tr := wcptest.NewTranscript(string(b), dir,
		string(native[1:len(native)-1]))
	p := corpus(t)["hier_generate"]
	delete(p, "hier_generate_width_err.vhd")
	c := newEditor(t, clientEnv(p,
		simenv.Options{Listeners: map[string]simenv.Listener{
			wcp.DefaultAddr: {Accept: tr.Accept}}}))
	sig := "hier_generate_tb.dut.lanes(1).u.a"
	if e := c.command(server.CmdShow, server.WaveArgs{Signal: sig},
		nil); e != "" {
		t.Error(e)
	}
	n := len(c.sent)
	if e := c.command(server.CmdCursor, server.WaveArgs{Signal: sig,
		Time: "25 ns"}, nil); e != "" {
		t.Error(e)
	}
	if got := c.since(n, "window/showDocument"); len(got) != 1 ||
		!strings.Contains(got[0], "/hier_generate_lane.vhd") ||
		!strings.Contains(got[0], `"start":{"line":12,"character":4}`) {
		t.Errorf("Go to declaration sent %q", got)
	}
	seed := uint64(1)
	for _, s := range []*uint64{nil, &seed} {
		c.request("workspace/executeCommand", map[string]any{
			"command": server.CmdRun, "arguments": []any{server.SimArgs{
				Testbench: "hier_generate_tb", Seed: s}}})
	}
	if tr.Err != "" || len(tr.Lines) > 0 {
		t.Errorf("%s\nnot sent: %q", tr.Err, tr.Lines)
	}
}

// TestShowErrors: whatever keeps the viewer away gives one clean error
// and leaves the server working.
func TestShowErrors(t *testing.T) {
	p := project{"tb.vhd": []byte(waveSrc)}
	sig := server.WaveArgs{Signal: "tb.b"}
	exec := map[string]simenv.Program{"/bin/surfer": nil}
	for k := range exec {
		exec[k] = func(_ context.Context, _ env.Command) (env.Result, error) {
			return env.Result{}, nil
		}
	}
	mute := func() simenv.Peer {
		return simenv.PeerFunc(func([]byte) ([]byte, bool) {
			return nil, false
		})
	}
	web := func() simenv.Peer {
		return simenv.PeerFunc(func([]byte) ([]byte, bool) {
			return []byte("HTTP/1.1 400 Bad Request\r\n\r\n\x00"), true
		})
	}
	unreadable := &wcptest.Surfer{Variables: func(string) ([]string,
		bool,
	) {
		return nil, false
	}}
	for _, c := range []struct {
		name string
		o    simenv.Options
		args server.WaveArgs
		want string // "" for success
	}{
		{"nobody", simenv.Options{}, sig,
			"no surfer is on PATH to start; docs/editors.md has the " +
				"setup (the waveform is in .gohard/traces/tb-0.fst)"},
		{"started", simenv.Options{Path: []string{"/bin"},
			Programs: exec, Listeners: map[string]simenv.Listener{
				wcp.DefaultAddr: {Accept: (&wcptest.Surfer{}).Accept,
					After: 3e9}}}, sig, ""},
		{"starts deaf", simenv.Options{Path: []string{"/bin"},
			Programs: exec}, sig, "but it does not listen"},
		{"mute", simenv.Options{Listeners: map[string]simenv.Listener{
			wcp.DefaultAddr: {Accept: mute}}}, sig, "no answer for 15s"},
		{"not a viewer", simenv.Options{
			Listeners: map[string]simenv.Listener{
				wcp.DefaultAddr: {Accept: web}}}, sig,
			"does not speak WCP"},
		{"unreadable", simenv.Options{Listeners: surferOn(unreadable)},
			sig, "no answer for 15s"},
		{"exits", simenv.Options{Listeners: surferOn(
			&wcptest.Surfer{ExitAt: 2})}, sig,
			"viewer ended: it was closed"},
		{"no such signal", simenv.Options{}, server.WaveArgs{
			Signal: "tb.none"}, "no run records that signal"},
		{"no such testbench", simenv.Options{}, server.WaveArgs{
			Signal: "x.y"}, "no testbench x"},
		{"no signal", simenv.Options{}, server.WaveArgs{},
			"no signal and no position"},
		{"not a signal", simenv.Options{}, server.WaveArgs{SimArgs: server.
			SimArgs{URI: waveURI, Position: posOf(waveSrc, "rtl of")}},
			"no run records that signal"},
	} {
		t.Run(c.name, func(t *testing.T) {
			cl := newEditor(t, clientEnv(p, c.o))
			for range 2 {
				got := cl.command(server.CmdShow, c.args, nil)
				if c.want == "" && got != "" || !strings.Contains(got,
					c.want) {
					t.Errorf("got %q, want %q", got, c.want)
				}
			}
			if r := cl.request("textDocument/hover", map[string]any{
				"textDocument": map[string]any{"uri": waveURI},
				"position":     posOf(waveSrc, "r <= d")}); r.Error != nil {
				t.Errorf("hover afterwards: %+v", r.Error)
			}
			if calls := cl.sim.Executor.Calls(); c.name == "started" {
				if len(calls) != 1 || calls[0].Command.Args[0] !=
					"--command-file" {
					t.Fatalf("started %+v", calls)
				}
				b, err := cl.sim.FS.ReadFile(calls[0].Command.Args[1])
				if string(b) != "wcp_server_start\n" || err != nil {
					t.Errorf("command file %q, %v", b, err)
				}
			}
		})
	}
}

// TestShowInterrupted: a request that waits for the viewer can be
// cancelled, keeps its ID taken, and is answered at shutdown and exit.
func TestShowInterrupted(t *testing.T) {
	show := func(id int) string {
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":`+
			`"workspace/executeCommand","params":{"command":%q,`+
			`"arguments":[{"signal":"tb.b"}]}}`, id, server.CmdShow)
	}
	for _, last := range []string{
		`{"jsonrpc":"2.0","id":9,"method":"shutdown"}`,
		`{"jsonrpc":"2.0","method":"exit"}`,
	} {

		mute := func() simenv.Peer {
			return simenv.PeerFunc(func([]byte) ([]byte, bool) {
				return nil, false
			})
		}
		c := newEditor(t, clientEnv(project{"tb.vhd": []byte(waveSrc)},
			simenv.Options{Listeners: map[string]simenv.Listener{
				wcp.DefaultAddr: {Accept: mute}}}))
		n := len(c.sent)
		for _, m := range []string{show(1), show(1), `{"jsonrpc":"2.0",` +
			`"method":"$/cancelRequest","params":{"id":1}}`, show(2),
			last} {
			if err := c.d.Deliver([]byte(m)); err != nil {
				t.Fatal(err)
			}
		}
		var got []string
		for _, m := range c.sent[n:] {
			if r, ok := m.(*jsonrpc2.Response); ok {
				code := int64(0)
				if r.Error != nil {
					code = int64(r.Error.Code)
				}
				got = append(got, fmt.Sprint(r.ID, " ", code))
			}
		}
		want := []string{"1 -32600", "1 -32800", "2 -32800"}
		if strings.Contains(last, "shutdown") {
			want = append(want, "9 0")
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: responses %q, want %q", last, got, want)
		}
	}
}

// TestShowFaults: under seeded faults of the network and the disk every
// command is answered exactly once, within bounded simulated time.
func TestShowFaults(t *testing.T) {
	p := project{"tb.vhd": []byte(waveSrc)}
	ok, bad := 0, 0
	for seed := range uint64(40) {
		sf := &wcptest.Surfer{}
		if seed%4 == 0 {
			sf.ExitAt = int(seed%9) + 1
		}
		c := newEditor(t, clientEnv(p, simenv.Options{Seed: seed,
			Listeners: surferOn(sf), Faults: simenv.Faults{Refuse: 200,
				Drop: 50, Stall: 50, Split: 500}}))
		start := c.sim.Clock.Now()
		for _, s := range []string{"tb.b", "tb.u0.r", "tb.b"} {
			if e := c.command(server.CmdShow, server.WaveArgs{Signal: s},
				nil); e != "" {
				bad++
			} else {
				ok++
			}
		}
		if d := c.sim.Clock.Now().Sub(start); d > 3*server.WaveTimeout {
			t.Errorf("seed %d took %v", seed, d)
		}
	}
	if ok < 20 || bad < 20 {
		t.Errorf("%d commands worked and %d failed", ok, bad)
	}
}

// gate is the client's end of the transport of server.Serve: each
// message goes out once the server has written what it waits for.
type gate struct {
	mu    sync.Mutex
	grown *sync.Cond
	out   bytes.Buffer
	steps []gateStep
	seen  int
	buf   []byte
}

type gateStep struct{ after, send string }

func (g *gate) Write(p []byte) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.grown.Broadcast()
	return g.out.Write(p)
}

func (g *gate) Read(p []byte) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.buf) == 0 {
		if len(g.steps) == 0 {
			return 0, io.EOF
		}
		s := g.steps[0]
		for {
			i := bytes.Index(g.out.Bytes()[g.seen:], []byte(s.after))
			if i >= 0 {
				g.seen += i + len(s.after)
				break
			}
			g.grown.Wait()
		}
		g.steps = g.steps[1:]
		g.buf = jsonrpc2.AppendFrame(nil, []byte(s.send))
	}
	n := copy(p, g.buf)
	g.buf = g.buf[n:]
	return n, nil
}

// TestWaveSessionReplays: a live session with a viewer, recorded,
// replays byte for byte without one (#29).
func TestWaveSessionReplays(t *testing.T) {
	clicks := []string{wcp.GotoDeclaration, wcp.AddDrivers, wcp.AddLoads}
	sf := &wcptest.Surfer{}
	sf.Click = func(cmd string) (string, string) {
		if cmd == "focus_item" && len(clicks) > 0 {
			c := clicks[0]
			clicks = clicks[1:]
			return c, "tb.u0.r"
		}
		return "", ""
	}
	p := project{"tb.vhd": []byte(waveSrc)}
	sim := clientEnv(p, simenv.Options{Listeners: surferOn(sf)})
	e := sim.Env()
	show := func(id int, sig string) string {
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":`+
			`"workspace/executeCommand","params":{"command":%q,`+
			`"arguments":[{"signal":%q}]}}`, id, server.CmdShow, sig)
	}
	g := &gate{steps: []gateStep{
		{"", initialize},
		{`"id":0`, `{"jsonrpc":"2.0","method":"initialized","params":{}}`},
		{"", show(1, "tb.b")},
		// The clicks are answered while the client is silent.
		{"window/showDocument", show(2, "tb.a")},
		{`"id":2,`, show(3, "tb.v")},
		{`"id":3,`, `{"jsonrpc":"2.0","id":4,"method":"shutdown"}`},
		{`"id":4,`, `{"jsonrpc":"2.0","method":"exit"}`},
	}}
	g.grown = sync.NewCond(&g.mu)
	e.Transport = env.Transport{Stdin: g, Stdout: g, Stderr: io.Discard}
	h, err := server.SessionHeader(e, "/work", "test")
	if err != nil {
		t.Fatal(err)
	}
	var lines []json.RawMessage
	waves := 0
	code := server.Serve(t.Context(), e, options(), 1,
		func(a server.Arrival) error {
			if a.Wave != nil {
				waves++
			}
			if l := a.Line(); l != nil {
				lines = append(lines, l)
			}
			return nil
		})
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if waves < 10 || len(clicks) != 0 {
		t.Errorf("%d events of the viewer, clicks left %q", waves,
			clicks)
	}
	if got := sf.Shown(); !slices.Contains(got, "tb.u0.clk") ||
		!slices.Contains(got, "tb.u0.q") {
		t.Errorf("the viewer shows %q", got)
	}
	// The project files are read from the disk again.
	r, err := server.Replay(repro.Session{Header: h, Messages: lines},
		clientEnv(p, simenv.Options{}).Env().FS, options(), "s.jsonl")
	if err != nil || len(r.Diagnostics) > 0 {
		t.Fatalf("replay: %v, %v", err, r.Diagnostics)
	}
	if !bytes.Equal(r.Output, g.out.Bytes()) {
		t.Errorf("the replay wrote\n%s\n\nthe live server\n%s", r.Output,
			g.out.Bytes())
	}
}

// TestValuesMatchValueAt: for every corpus design the values the editor
// shows at a time are trace.ValueAt, and those at a delta
// trace.ValueAtDelta: in the answer of the command, in the inlay hint
// after each declaration and in the hover on it.
func TestValuesMatchValueAt(t *testing.T) {
	hints, hovers, picked := 0, 0, 0
	for name, p := range corpus(t) {
		c := newEditor(t, clientEnv(p, simenv.Options{}))
		a := New(Options{ToolVersion: "test"})
		bs, _ := run(a.Testbenches(snapshotOf(t, p, nil)))
		for _, b := range bs {
			res, _ := run(a.Simulate(snapshotOf(t, p, nil), b.Name, 0))
			if res.Trace == nil || len(res.Waves.Signals) == 0 {
				continue
			}
			r, err := trace.NewReader(res.Trace.Data, func(h string,
			) ([]byte, error) {
				for _, o := range res.Trace.Objects {
					if o.Hash == h {
						return o.Data, nil
					}
				}
				return nil, io.ErrUnexpectedEOF
			})
			if err != nil {
				t.Fatal(err)
			}
			d := r.Decls()
			end := d.Header.End
			type cursor struct {
				at    trace.Time
				delta *uint32
			}
			one := uint32(1)
			for _, cu := range []cursor{{0, nil}, {end / 3, nil},
				{end, nil}, {0, &one}, {end / 2, &one}} {
				value := func(sig string) string {
					v, _, ok, err := r.ValueAt(sig, cu.at)
					if cu.delta != nil {
						v, _, ok, err = r.ValueAtDelta(sig, cu.at,
							*cu.delta)
					}
					i := slices.IndexFunc(d.Signals,
						func(s trace.Signal) bool {
							return s.Path == sig
						})
					if err != nil || !ok || i < 0 {
						t.Fatalf("%s: no value of %s: %v", name, sig, err)
					}
					return d.FormatValue(d.SignalType(i), v)
				}
				args := server.WaveArgs{SimArgs: server.SimArgs{
					Testbench: b.Name}, Delta: cu.delta,
					Time: strconv.FormatInt(int64(cu.at), 10) + " fs"}
				// The first signals by path, and all by the hints below.
				for _, s := range res.Waves.Signals[:min(3,
					len(res.Waves.Signals))] {
					args.Signal = s.Path
					var got struct{ Values []server.WaveValue }
					if e := c.command(server.CmdCursor, args,
						&got); e != "" {
						t.Fatalf("%s/%s: %s", name, b.Name, e)
					}
					if len(got.Values) != 1 || got.Values[0].Value !=
						value(s.Path) {
						t.Errorf("%s: %s at %d: %+v, want %s", name,
							s.Path, cu.at, got.Values, value(s.Path))
					}
					picked++
				}
				type place struct {
					uri string
					end int
				}
				want := map[place][]string{}
				for _, s := range res.Waves.Signals {
					if s.URI == "" {
						continue
					}
					k := place{s.URI, s.Span.End}
					if v := value(s.Path); !slices.Contains(want[k], v) {
						want[k] = append(want[k], v)
					}
				}
				seen := map[string]bool{}
				for k, vs := range want {
					text := string(p[strings.TrimPrefix(k.uri,
						"file:///work/")])
					if text == "" {
						t.Fatalf("%s: no text of %s", name, k.uri)
					}
					l := strings.Count(text[:k.end], "\n")
					ch := k.end - strings.LastIndex(text[:k.end],
						"\n") - 1
					doc := map[string]any{"uri": k.uri}
					label := "= " + strings.Join(vs[:min(3, len(vs))],
						" | ")
					if len(vs) > 3 {
						label += " | …"
					}
					rs := c.request("textDocument/inlayHint",
						map[string]any{"textDocument": doc,
							"range": server.Range{
								Start: server.Position{Line: l},
								End:   server.Position{Line: l + 1}}})
					var hs []struct {
						Position server.Position
						Label    string
					}
					_ = json.Unmarshal(rs.Result, &hs)
					if !slices.ContainsFunc(hs, func(h struct {
						Position server.Position
						Label    string
					},
					) bool {
						return h.Label == label && h.Position ==
							server.Position{Line: l, Character: ch}
					}) {
						t.Errorf("%s: %s:%d at %d: hints %s, want %s",
							name, k.uri, l+1, cu.at, rs.Result, label)
					}
					hints++
					if seen[k.uri] {
						continue // one hover for each file
					}
					seen[k.uri] = true
					rs = c.request("textDocument/hover", map[string]any{
						"textDocument": doc, "position": server.Position{
							Line: l, Character: ch}})
					for _, v := range vs {
						q, _ := json.Marshal("= `" + v + "`")
						if !bytes.Contains(rs.Result,
							q[1:len(q)-1]) {
							t.Errorf("%s: %s:%d: hover %s lacks %s", name,
								k.uri, l+1, rs.Result, v)
						}
					}
					hovers++
				}
			}
		}
	}
	if hints == 0 || hovers == 0 || picked == 0 {
		t.Fatal("nothing was compared")
	}
	t.Logf("%d hints, %d hovers, %d answers", hints, hovers, picked)
}

// chatter is a viewer that never answers and never stops sending events.
type chatter struct {
	clock *simenv.Clock
	sent  bool // the greeting
}

func (c *chatter) Dial(string) (env.NetConn, error) { return c, nil }
func (c *chatter) Send([]byte) error                { return nil }
func (c *chatter) Close() error                     { return nil }

func (c *chatter) Recv() ([]byte, error) {
	c.clock.Advance(time.Millisecond)
	if !c.sent {
		c.sent = true
		return []byte(wcptest.Greeting + "\x00"), nil
	}
	return []byte(`{"type":"event","event":"goto_declaration",` +
		`"variable":"tb.b"}` + "\x00"), nil
}

func (c *chatter) Wake(time.Duration) <-chan time.Time {
	w := make(chan time.Time, 1)
	w <- c.clock.Now()
	return w
}

// TestShowChatter: events are no answer, so a viewer that sends nothing
// else is given up on.
func TestShowChatter(t *testing.T) {
	sim := clientEnv(project{"tb.vhd": []byte(waveSrc)},
		simenv.Options{})
	e := sim.Env()
	e.Net = &chatter{clock: sim.Clock}
	c := &editor{t: t, sim: sim}
	c.d = server.NewDriver(options(), e, 1, func(s server.Send) error {
		c.sent = append(c.sent, s.Msg)
		return nil
	})
	c.deliver(initialize)
	c.deliver(`{"jsonrpc":"2.0","method":"initialized","params":{}}`)
	start := sim.Clock.Now()
	msg := c.command(server.CmdShow, server.WaveArgs{Signal: "tb.b"}, nil)
	if !strings.Contains(msg, "no answer for 15s") {
		t.Errorf("message %q", msg)
	}
	if d := sim.Clock.Now().Sub(start); d > 2*server.WaveTimeout {
		t.Errorf("it took %v", d)
	}
}

// TestShowBusy: an answer that came while the server was busy for longer
// than the timeout still counts.
func TestShowBusy(t *testing.T) {
	c := newEditor(t, clientEnv(project{"tb.vhd": []byte(waveSrc)},
		simenv.Options{Listeners: surferOn(&wcptest.Surfer{})}))
	n := len(c.sent)
	if err := c.d.Deliver([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":9,`+
		`"method":"workspace/executeCommand","params":{"command":%q,`+
		`"arguments":[{"signal":"tb.b"}]}}`, server.CmdShow))); err != nil {
		t.Fatal(err)
	}
	for i := 0; c.d.State.WavePending(); i++ {
		if i > 100 {
			t.Fatal("no end")
		}
		w := c.d.Wake()
		c.sim.Clock.Advance(2 * server.WaveTimeout)
		if i%2 == 0 { // or a wake that is asked for only now
			w = c.d.Wake()
		}
		<-w
		c.d.Woke()
		if err := c.d.Run(); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range c.sent[n:] {
		if r, ok := m.(*jsonrpc2.Response); ok {
			if r.Error != nil {
				t.Error(r.Error.Message)
			}
			return
		}
	}
	t.Error("no answer")
}

// TestCursorFollow: a stop of the debugger moves the cursor in the run
// the editor has, and never runs the testbench.
func TestCursorFollow(t *testing.T) {
	sf := &wcptest.Surfer{}
	c := newEditor(t, clientEnv(project{"tb.vhd": []byte(waveSrc)},
		simenv.Options{Listeners: surferOn(sf)}))
	type result struct{ Testbench, Time string }
	stop := func(seed uint64, at string) (r result) {
		t.Helper()
		delta := uint32(0)
		if e := c.command(server.CmdCursor, server.WaveArgs{
			SimArgs: server.SimArgs{Testbench: "tb", Seed: &seed},
			Time:    at, Delta: &delta, Follow: true}, &r); e != "" {
			t.Fatal(e)
		}
		return r
	}
	if r := stop(0, "1 ns"); r != (result{}) {
		t.Errorf("without a run: %+v", r)
	}
	// Neither does one that removes the cursor and names a signal.
	if e := c.command(server.CmdCursor, server.WaveArgs{Signal: "tb.b",
		Follow: true}, nil); e != "" {
		t.Error(e)
	}
	if _, err := c.sim.Env().FS.Stat(".gohard/traces"); err == nil {
		t.Error("the cursor ran the testbench")
	}
	if e := c.command(server.CmdShow, server.WaveArgs{Signal: "tb.b"},
		nil); e != "" {
		t.Fatal(e)
	}
	if r := stop(0, "1 ns"); r != (result{"tb", "1 ns + 0 delta"}) ||
		sf.Cursor != 1000000 {
		t.Errorf("a stop at 1 ns: %+v, the viewer at %d", r, sf.Cursor)
	}
	if r := stop(5, "2 ns"); r != (result{}) || sf.Cursor != 1000000 {
		t.Errorf("another seed: %+v, the viewer at %d", r, sf.Cursor)
	}
	if e := c.command(server.CmdCursor, server.WaveArgs{SimArgs: server.
		SimArgs{Testbench: "nope"}, Time: "1 ns", Follow: true},
		nil); !strings.Contains(e, "no testbench nope") {
		t.Errorf("an unknown testbench: %q", e)
	}
}
