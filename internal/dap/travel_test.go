package dap_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/dap"
	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
	"github.com/connerohnesorge/gohard/v3/internal/server"
	"github.com/connerohnesorge/gohard/v3/internal/simdbg"
	"github.com/connerohnesorge/gohard/v3/internal/simrun"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

const travelTB = `library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity tb is
end entity tb;

architecture sim of tb is
  signal clk : std_logic := '0';
  signal n   : unsigned(3 downto 0) := "0000";
  signal odd : std_logic;
begin
  clk <= not clk after 5 ns when n < 6 else '0';

  count : process (clk)
    variable seen : natural := 0;
  begin
    if rising_edge(clk) then
      n    <= n + 1;
      seen := seen + 1;
    end if;
  end process count;

  odd <= n(0);

  check : process (n)
  begin
    assert n /= 4 report "n is four" severity error;
  end process check;
end architecture sim;
`

// client drives a Server the way an editor does.
type client struct {
	t   *testing.T
	s   *dap.Server
	seq int
	o   simrun.Options
}

// newClient launches travelTB, or its finished trace, with args.
func newClient(t *testing.T, args map[string]any) *client {
	t.Helper()
	return newClientOf(t, travelTB, args)
}

func newClientOf(t *testing.T, src string, args map[string]any) *client {
	t.Helper()
	cfg := config.Defaults()
	res := sema.Analyze(sema.Input{Files: []sema.Source{{Path: "tb.vhd",
		Text: []byte(src)}}, Config: cfg})
	for _, d := range res.Diagnostics {
		if d.Severity == diag.Error {
			t.Fatalf("%s:%d:%d: %s", d.Path, d.Line, d.Col, d.Message)
		}
	}
	root := filepath.FromSlash(simenv.DefaultDir)
	cfg.Simulation.StopLevel = "failure"
	o := simrun.Options{Result: res, Sim: cfg.Simulation, Testbench: "tb",
		Env: simrun.Env{Root: root,
			FS: simenv.New(simenv.Options{Dir: root}).FS}}
	c := &client{t: t, o: o}
	c.s = dap.New(dap.Options{Launch: func(a dap.LaunchArgs) (
		*dap.Launched, error,
	) {
		l := &dap.Launched{Root: root, Report: &diag.Report{},
			Testbench: "tb", Trace: a.Trace,
			Fork: func(fs []simrun.Force) (dap.Forked, error) {
				if len(fs) != 2 || fs[0].Signal != "tb.n" ||
					fs[0].Value != "0101" || fs[1].Value != "1" {
					return dap.Forked{}, errors.New("bad forces")
				}
				return dap.Forked{Trace: "x.trace", Status: "passed"},
					nil
			}}
		if a.Trace == "" {
			l.Session = simdbg.Start(o)
			return l, nil
		}
		r, err := trace.TraceReader(simrun.Run(o).Trace)
		if err != nil {
			return nil, err
		}
		l.Session, err = simdbg.Open(r, func() (*simdbg.Session, error) {
			return simdbg.Start(o), nil
		})
		return l, err
	}})
	c.ok("initialize", map[string]any{"adapterID": "gohard"})
	c.ok("launch", args)
	return c
}

// ok sends a request that must succeed and returns its body and the
// events after it.
func (c *client) ok(command string, args any) (map[string]any,
	[]map[string]any,
) {
	c.t.Helper()
	c.seq++
	ms := handle(c.t, c.s, c.seq, command, args)
	if len(ms) == 0 || ms[0]["success"] != true {
		c.t.Fatalf("%s %v: %v", command, args, ms)
	}
	body, _ := ms[0]["body"].(map[string]any)
	return body, ms[1:]
}

func (c *client) fails(command string, args any, want string) {
	c.t.Helper()
	c.seq++
	ms := handle(c.t, c.s, c.seq, command, args)
	msg, _ := ms[0]["message"].(string)
	if ms[0]["success"] != false || !strings.Contains(msg, want) {
		c.t.Fatalf("%s %v: %v, want an error with %q", command, args, ms,
			want)
	}
}

// moves sends a request that must stop for reason at a place
// described with want.
func (c *client) moves(command string, args any, reason, want string,
) map[string]any {
	c.t.Helper()
	_, evs := c.ok(command, args)
	if len(evs) == 0 {
		c.t.Fatalf("%s: no event", command)
	}
	last := evs[len(evs)-1]
	body, _ := last["body"].(map[string]any)
	about, _ := body["description"].(string)
	if last["event"] != "stopped" || body["reason"] != reason ||
		!strings.Contains(about, want) {
		c.t.Fatalf("%s %v: %v, want a stop for %s, %q", command, args,
			evs, reason, want)
	}
	return body
}

func (c *client) repl(expr string) string {
	c.t.Helper()
	b, _ := c.ok("evaluate", map[string]any{"expression": expr,
		"context": "repl"})
	s, _ := b["result"].(string)
	return s
}

func (c *client) command(expr, reason, want string) {
	c.t.Helper()
	c.moves("evaluate", map[string]any{"expression": expr,
		"context": "repl"}, reason, want)
}

type obj = map[string]any

// TestCapabilities: the client is told of stepping granularities, data
// breakpoints and the exception filters.
func TestCapabilities(t *testing.T) {
	c := newClient(t, obj{})
	caps, _ := c.ok("initialize", obj{})
	for _, k := range []string{"supportsStepBack",
		"supportsSteppingGranularity", "supportsDataBreakpoints",
		"supportsExceptionInfoRequest"} {
		if caps[k] != true {
			t.Errorf("no %s", k)
		}
	}
	fs, _ := caps["exceptionBreakpointFilters"].([]any)
	if len(fs) != 6 {
		t.Errorf("filters %v", fs)
	}
}

// TestDataBreakpoints: a data breakpoint set on a signal of a scope
// stops at its events, forwards and backwards, with its condition; a
// variable has none.
func TestDataBreakpoints(t *testing.T) {
	c := newClient(t, obj{"stopOnEntry": true})
	c.moves("configurationDone", obj{}, "entry", "at 0 fs")
	c.command("at 5 ns 0", "goto", "at 5 ns, delta 0")
	th, _ := c.ok("threads", nil)
	id := 0
	for _, x := range th["threads"].([]any) {
		if x.(obj)["name"] == "tb.count" {
			id = int(x.(obj)["id"].(float64))
		}
	}
	st, _ := c.ok("stackTrace", obj{"threadId": id})
	fr := st["stackFrames"].([]any)[0].(obj)["id"]
	sc, _ := c.ok("scopes", obj{"frameId": fr})
	refs := []any{}
	for _, x := range sc["scopes"].([]any) {
		refs = append(refs, x.(obj)["variablesReference"])
	}
	info, _ := c.ok("dataBreakpointInfo", obj{
		"variablesReference": refs[0], "name": "seen"})
	if v, ok := info["dataId"]; !ok || v != nil {
		t.Fatalf("info of a variable: %v", info)
	}
	info, _ = c.ok("dataBreakpointInfo", obj{
		"variablesReference": refs[1], "name": "n"})
	n := info["dataId"]
	if n != "signal:tb.n" {
		t.Fatalf("info of n: %v", info)
	}
	info, _ = c.ok("dataBreakpointInfo", obj{"name": "n > 4"})
	when := info["dataId"]
	info, _ = c.ok("dataBreakpointInfo", obj{"name": "nope"})
	if info["dataId"] != nil || info["description"] != "no signal nope" {
		t.Fatalf("info of nope: %v", info)
	}
	set, _ := c.ok("setDataBreakpoints", obj{"breakpoints": []obj{
		{"dataId": n, "accessType": "write", "condition": "= 2"},
		{"dataId": when}, {"dataId": "x"},
		{"dataId": n, "condition": "= 99"},
		{"dataId": n, "accessType": "read"}}})
	bs := set["breakpoints"].([]any)
	for i, want := range []bool{true, true, false, true, false} {
		if bs[i].(obj)["verified"] != want {
			t.Fatalf("breakpoint %d: %v", i, bs[i])
		}
	}
	b := c.moves("continue", obj{"threadId": 1}, "data breakpoint",
		"tb.n = 2, at 15 ns, delta 1, end of the cycle")
	if ids := b["hitBreakpointIds"].([]any); len(ids) != 1 ||
		ids[0] != bs[0].(obj)["id"] || b["threadId"] != float64(id) {
		t.Fatalf("hit %v of %v", b, bs)
	}
	c.moves("continue", obj{}, "data breakpoint", "at 45 ns, delta 1")
	c.moves("reverseContinue", obj{}, "data breakpoint", "at 15 ns")
	c.moves("reverseContinue", obj{}, "entry", "statement 1")
	c.ok("setDataBreakpoints", obj{"breakpoints": []obj{}})
	_, evs := c.ok("continue", obj{})
	if evs[len(evs)-1]["event"] != "terminated" {
		t.Fatalf("after clearing: %v", evs)
	}
	c.fails("reverseContinue", obj{}, "the run has ended")
	for _, x := range []string{"start", "end"} {
		c.fails("evaluate", obj{"expression": x, "context": "repl"},
			"the run has ended")
	}
}

// TestDataBreakpointScope: a condition keeps meaning the signals of the
// process it was made in, though the client sends it again when another
// process is stopped, and the condition of a signal those next to it.
func TestDataBreakpointScope(t *testing.T) {
	c := newClientOf(t, `entity leaf is
  generic (step : time);
end entity leaf;

architecture sim of leaf is
  signal q, r : bit;
begin
  run : process
  begin
    wait for step;
    q <= not q;
    r <= q;
    wait for step;
    wait;
  end process run;
end architecture sim;

entity tb is
end entity tb;

architecture sim of tb is
begin
  a : entity work.leaf generic map (10 ns);
  b : entity work.leaf generic map (3 ns);
end architecture sim;
`, obj{"stopOnEntry": true})
	c.moves("configurationDone", obj{}, "entry", "at 0 fs")
	frame := func(name string) (int, any) {
		th, _ := c.ok("threads", nil)
		for _, x := range th["threads"].([]any) {
			if x.(obj)["name"] == name {
				id := int(x.(obj)["id"].(float64))
				st, _ := c.ok("stackTrace", obj{"threadId": id})
				return id, st["stackFrames"].([]any)[0].(obj)["id"]
			}
		}
		t.Fatalf("no thread %s", name)
		return 0, nil
	}
	_, a := frame("tb.a.run")
	info, _ := c.ok("dataBreakpointInfo", obj{"name": "q = '1'",
		"frameId": a})
	when, ok := info["dataId"].(string)
	if !ok {
		t.Fatal(info)
	}
	c.command("at 3 ns", "goto", "at 3 ns, delta 1")
	b, _ := frame("tb.b.run")
	for _, bp := range []obj{{"dataId": when},
		{"dataId": "signal:tb.a.q", "condition": "= '1' and r = '0'"},
		{"dataId": "signal:tb.a.q", "condition": "q = '1'"}} {
		c.moves("gohard/goto", obj{"time": "3 ns"}, "goto", "at 3 ns")
		if st := c.moves("stepBack", obj{"granularity": "process"},
			"step", "at 3 ns"); st["threadId"] != float64(b) {
			t.Fatalf("stopped in %v, want %d", st, b)
		}
		c.ok("setDataBreakpoints", obj{"breakpoints": []obj{bp}})
		c.moves("reverseContinue", obj{}, "entry", "at 0 fs")
		c.moves("continue", obj{}, "data breakpoint",
			"at 10 ns, delta 1")
	}
}

// TestGranularities: "instruction" steps by delta cycle, "statement"
// by the granularity chosen, and gohard's own names are taken.
func TestGranularities(t *testing.T) {
	c := newClient(t, obj{"granularity": "time", "stopOnEntry": true})
	c.moves("configurationDone", obj{}, "entry", "at 0 fs")
	c.moves("next", obj{}, "step", "at 0 fs, delta 1, end")
	c.moves("next", obj{"granularity": "statement"}, "step",
		"at 5 ns, delta 2, end")
	c.moves("stepBack", obj{"granularity": "instruction"}, "step",
		"at 5 ns, delta 1, end")
	c.moves("stepBack", obj{"granularity": "delta"}, "step",
		"at 5 ns, delta 0, end")
	if got := c.repl("granularity statement"); got !=
		"stepping by statement" {
		t.Fatal(got)
	}
	c.moves("next", obj{"granularity": "line"}, "step", "statement")
	c.moves("stepIn", obj{"granularity": "process"}, "step",
		"statement")
	c.fails("next", obj{"granularity": "page"}, "granularity must be")
	c.fails("evaluate", obj{"expression": "granularity x",
		"context": "repl"}, "granularity must be")
	c.command("back time", "step", "at 0 fs")
	c.command("step delta", "step", "at 5 ns, delta 0")
	c.fails("evaluate", obj{"expression": "step x", "context": "repl"},
		"granularity must be")
}

// TestExceptions: the filters stop at reports of their severity, with
// exceptionInfo, and stopAtEnd keeps the session at the end of the run
// to go back from.
func TestExceptions(t *testing.T) {
	c := newClient(t, obj{"stopAtEnd": true})
	set, _ := c.ok("setExceptionBreakpoints", obj{
		"filters": []string{"error", "glitch", "nope"}})
	bs := set["breakpoints"].([]any)
	if bs[0].(obj)["verified"] != true ||
		bs[2].(obj)["verified"] != false {
		t.Fatalf("filters %v", bs)
	}
	c.moves("configurationDone", obj{}, "exception",
		"error: n is four, at 35 ns, delta 1, statement")
	info, _ := c.ok("exceptionInfo", obj{"threadId": 1})
	if info["exceptionId"] != "error" ||
		info["description"] != "error: n is four" {
		t.Fatalf("exceptionInfo %v", info)
	}
	c.moves("continue", obj{}, "exception",
		"zero-width glitch on tb.clk at 55 ns")
	_, evs := c.ok("continue", obj{})
	text, _ := json.Marshal(evs)
	if !strings.Contains(string(text), "simulated tb") ||
		evs[len(evs)-1]["event"] != "stopped" {
		t.Fatalf("at the end: %s", text)
	}
	c.fails("exceptionInfo", obj{}, "did not stop at a report")
	c.moves("reverseContinue", obj{}, "exception", "at 55 ns")
	c.moves("reverseContinue", obj{}, "exception", "at 35 ns")
	c.ok("setExceptionBreakpoints", obj{"filters": []string{}})
	c.moves("continue", obj{}, "goto", "end of the run")
	_, evs = c.ok("continue", obj{})
	text, _ = json.Marshal(evs)
	if strings.Contains(string(text), "simulated tb") ||
		evs[len(evs)-1]["event"] != "terminated" ||
		!strings.Contains(string(text), `"exitCode":1`) {
		t.Fatalf("the end: %s", text)
	}
}

// TestConsole pins the debug console: causes, values, watches, moves,
// forks and errors.
func TestConsole(t *testing.T) {
	c := newClient(t, obj{"stopOnEntry": true})
	c.fails("evaluate", obj{"expression": "why n", "context": "repl"},
		"the run is not stopped")
	c.moves("configurationDone", obj{}, "entry", "at 0 fs")
	if got := c.repl("why n"); got !=
		`tb.n = "0000", its initial value at tb.vhd:10` {
		t.Errorf("why n: %s", got)
	}
	c.command("at 15 ns", "goto", "at 15 ns, delta 2")
	if got := c.repl("why n"); got != `tb.n = "0010" since 15 ns, `+
		`delta 1 (was "0001"), set by tb.count at tb.vhd:19, `+
		"statement "+c.statement("n") {
		t.Errorf("why n: %s", got)
	}
	cone := strings.Split(c.repl("cone odd 2"), "\n")
	if len(cone) < 3 || !strings.HasPrefix(cone[0], "tb.odd = '0'") ||
		!strings.HasPrefix(cone[1], `  tb.n = "0010"`) ||
		!strings.HasPrefix(cone[2], "    tb.") {
		t.Errorf("cone odd 2:\n%s", strings.Join(cone, "\n"))
	}
	body, _ := c.ok("gohard/why", obj{"signal": "odd", "depth": 1})
	src, _ := body["source"].(obj)
	reads, _ := body["reads"].([]any)
	if body["signal"] != "tb.odd" || body["line"] != 24.0 ||
		src["name"] != "tb.vhd" || len(reads) != 1 {
		t.Errorf("gohard/why: %v", body)
	}
	c.fails("gohard/why", obj{"signal": "x"}, "no signal x")
	if got := c.repl("n(1)"); got != "'1'" {
		t.Errorf("n(1): %s", got)
	}
	c.fails("evaluate", obj{"expression": "zz", "context": "hover"},
		"no variable or signal zz")
	if got := c.repl("watch"); got != "no watch" {
		t.Error(got)
	}
	c.fails("evaluate", obj{"expression": "watch n='3'",
		"context": "repl"}, "want a string")
	if got := c.repl("watch n=3"); !strings.HasSuffix(got, "tb.n =3") {
		t.Error(got)
	}
	if got := c.repl("watch when odd = '1' and n > 4"); !strings.
		Contains(got, "odd = '1'") {
		t.Error(got)
	}
	if got := c.repl("watch"); strings.Count(got, "\n") != 1 {
		t.Error(got)
	}
	c.moves("continue", obj{}, "data breakpoint", "at 25 ns, delta 1")
	c.moves("continue", obj{}, "data breakpoint", "at 45 ns, delta 2")
	c.repl("unwatch " + strings.SplitN(c.repl("watch"), ":", 2)[0])
	c.moves("reverseContinue", obj{}, "entry", "")
	c.fails("evaluate", obj{"expression": "unwatch 99",
		"context": "repl"}, "no watch 99")
	c.repl("unwatch")
	c.command("end", "goto", "end of the run")
	c.command("start", "entry", "statement 1")
	c.command("goto 7", "goto", "statement 7")
	c.fails("evaluate", obj{"expression": "goto x", "context": "repl"},
		"number of a statement")
	c.fails("evaluate", obj{"expression": "at noon", "context": "repl"},
		"wants a time")
	c.moves("gohard/goto", obj{"time": "25 ns", "delta": 0}, "goto",
		"at 25 ns, delta 0")
	c.moves("gohard/goto", obj{"statement": 3}, "goto", "statement 3")
	c.fails("gohard/goto", obj{}, "wants a statement or a time")
	if got := c.repl("fork n = 5, odd = '1'"); !strings.Contains(got,
		"x.trace") {
		t.Error(got)
	}
	for expr, want := range map[string]string{
		"fork n": "wants SIGNAL", "fork n = 16": "does not fit",
		"fork n = 1 2": "unexpected", "fork x = 1": "no signal",
		"fork odd = 1": "quoted"} {
		c.fails("evaluate", obj{"expression": expr, "context": "repl"},
			want)
	}
	if got := c.repl("help"); !strings.Contains(got, "cone SIGNAL") {
		t.Error(got)
	}
}

// TestPostMortem: a finished trace opens at its end, moves and
// explains without a run, verifies no line breakpoint, and a step by
// statement goes on in a simulation, which verifies them.
func TestPostMortem(t *testing.T) {
	c := newClient(t, obj{"trace": "tb-0.trace"})
	set, _ := c.ok("setBreakpoints", obj{"source": obj{
		"path": "tb.vhd"}, "breakpoints": []obj{{"line": 19}}})
	b := set["breakpoints"].([]any)[0].(obj)
	if b["verified"] != false {
		t.Fatalf("breakpoint in a trace: %v", b)
	}
	c.moves("configurationDone", obj{}, "goto", "end of the trace")
	c.repl("watch n = 3")
	c.moves("reverseContinue", obj{}, "data breakpoint", "at 25 ns")
	if got := c.repl("why n"); got != `tb.n = "0011" since 25 ns, `+
		`delta 1 (was "0010"), set by tb.count at tb.vhd:15` {
		t.Errorf("why n: %s", got)
	}
	th, _ := c.ok("threads", nil)
	if len(th["threads"].([]any)) == 0 {
		t.Fatal("no threads")
	}
	c.moves("stepBack", obj{"granularity": "delta"}, "step",
		"at 25 ns, delta 0")
	_, evs := c.ok("stepBack", obj{})
	text, _ := json.Marshal(evs)
	if len(evs) != 2 || evs[0]["event"] != "breakpoint" ||
		!strings.Contains(string(text), `"verified":true`) {
		t.Fatalf("step into code: %s", text)
	}
	c.moves("reverseContinue", obj{}, "breakpoint", "at 25 ns, delta 0")
	c.moves("reverseContinue", obj{}, "breakpoint", "at 15 ns, delta 0")
	c.moves("continue", obj{}, "breakpoint", "at 25 ns, delta 0")
	c.moves("continue", obj{}, "data breakpoint", "at 25 ns, delta 1")
}

// statement is the count of the statement that set signal.
func (c *client) statement(signal string) string {
	b, _ := c.ok("gohard/why", obj{"signal": signal})
	n, _ := json.Marshal(b["statement"])
	return string(n)
}

// TestNeovimCommands: :GoHardDebug completes the commands help lists.
func TestNeovimCommands(t *testing.T) {
	lua, err := os.ReadFile("../../editors/nvim/lua/gohard/dap.lua")
	if err != nil {
		t.Fatal(err)
	}
	_, list, _ := strings.Cut(string(lua), "M.commands = {")
	list, _, _ = strings.Cut(list, "}")
	var got, want []string
	for f := range strings.SplitSeq(list, ",") {
		if f = strings.Trim(f, " \n'"); f != "" {
			got = append(got, f)
		}
	}
	c := newClient(t, obj{"stopOnEntry": true})
	c.moves("configurationDone", obj{}, "entry", "")
	for l := range strings.Lines(c.repl("help")) {
		if l[0] >= 'a' && l[0] <= 'z' {
			want = append(want, strings.Fields(l)[0])
		}
	}
	if len(want) < 10 || !slices.Equal(got, want) {
		t.Errorf("Neovim has %v, help lists %v", got, want)
	}
}

// TestStopCursor: a stopped event has its place as the argument of the
// language server's gohard.setWaveformCursor.
func TestStopCursor(t *testing.T) {
	c := newClient(t, obj{"stopOnEntry": true})
	c.moves("configurationDone", obj{}, "entry", "at 0 fs")
	body := c.moves("evaluate", obj{"expression": "at 15 ns 2",
		"context": "repl"}, "goto", "at 15 ns, delta 2")
	b, err := json.Marshal(body["gohardCursor"])
	if err != nil {
		t.Fatal(err)
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	var a server.WaveArgs
	if err := d.Decode(&a); err != nil {
		t.Fatal(err)
	}
	if a.Testbench != "tb" || a.Seed == nil || a.Time != "15 ns" ||
		a.Delta == nil || *a.Delta != 2 || !a.Follow {
		t.Errorf("the cursor is %s", b)
	}
}
