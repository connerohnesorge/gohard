package ide

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v3/internal/server"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
	"github.com/connerohnesorge/gohard/v3/internal/wcp/wcptest"
)

const proofText = `library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
entity top is
  port (clk, rst, a : in std_logic; q : out unsigned(3 downto 0));
end;
architecture rtl of top is
  signal n : unsigned(3 downto 0);
  default clock is rising_edge(clk);
begin
  q <= n;
  process (clk) begin
    if rising_edge(clk) then
      if rst = '1' then n <= x"0";
      elsif a = '1' and n < 12 then n <= n + 1;
      end if;
    end if;
  end process;
  low  : assert always n <= 12;
  -- synthesis translate_off
  assert false report "not hardware" severity warning;
  -- synthesis translate_on
  two  : assert always n <= 1;
  late : assert always n <= 11;
  hit  : cover {n = 1; n = 2};
  none : cover {n = 13};
end;
`

func (c *editor) lenses(uri string) []string {
	c.t.Helper()
	r := c.request("textDocument/codeLens", map[string]any{
		"textDocument": map[string]any{"uri": uri}})
	var ls []struct {
		Range   server.Range
		Command struct{ Title, Command string }
	}
	if err := json.Unmarshal(r.Result, &ls); err != nil {
		c.t.Fatal(err)
	}
	var out []string
	for _, l := range ls {
		out = append(out, fmt.Sprintf("%d %s [%s]",
			l.Range.Start.Line+1, l.Command.Title, l.Command.Command))
	}
	return out
}

func (c *editor) prove(cmd string, a server.ProofArgs, out any) string {
	c.t.Helper()
	r := c.request("workspace/executeCommand", map[string]any{
		"command": cmd, "arguments": []any{a}})
	if r.Error != nil {
		return r.Error.Message
	}
	if err := json.Unmarshal(r.Result, out); err != nil {
		c.t.Fatal(err)
	}
	return ""
}

func (c *editor) open(uri, text string) {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0",
		"method": "textDocument/didOpen", "params": map[string]any{
			"textDocument": map[string]any{"uri": uri, "text": text,
				"languageId": "vhdl", "version": 1}}})
	c.deliver(string(b))
}

func (c *editor) formal() []string {
	var out []string
	last := c.since(0, "textDocument/publishDiagnostics")
	if len(last) == 0 {
		return nil
	}
	var p struct {
		Diagnostics []struct {
			Source, Code string
			Severity     int
			Range        server.Range
		}
	}
	if err := json.Unmarshal([]byte(last[len(last)-1]),
		&p); err != nil {
		c.t.Fatal(err)
	}
	for _, d := range p.Diagnostics {
		if d.Source == "gohard-formal" {
			out = append(out, fmt.Sprintf("%d %s %d",
				d.Range.Start.Line+1, d.Code, d.Severity))
		}
	}
	return out
}

func sameAs(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n%s\nwant\n%s", what, strings.Join(got, "\n"),
			strings.Join(want, "\n"))
	}
}

const topURI = "file:///work/top.vhd"

// TestProofLenses: the lens of a design proves it, and those of its
// properties say what came out and open the runs, until the text
// changes.
func TestProofLenses(t *testing.T) {
	sim := clientEnv(project{"top.vhd": []byte(proofText)}, simenv.Options{})
	c := newEditor(t, sim)
	c.open(topURI, proofText)
	before := []string{
		"4 ▶ Prove properties of top [gohard.proveProperties]"}
	sameAs(t, "before", c.lenses(topURI), before)
	var rep server.ProofReport
	if e := c.prove(server.CmdProve, server.ProofArgs{Unit: "Top"},
		&rep); e != "" {
		t.Fatal(e)
	}
	if rep.InitialValues != "free (no target is configured)" {
		t.Errorf("initial values %q", rep.InitialValues)
	}
	if rep.Unit != "top" || len(rep.Properties) != 5 {
		t.Errorf("report %+v", rep)
	}
	const open = " [gohard.openCounterexample]"
	const debug = " ▶ Debug this run [gohard.debugCounterexample]"
	sameAs(t, "after", c.lenses(topURI), append(before,
		"19 ✓ proved []",
		"23 ✗ refuted: open counterexample"+open, "23"+debug,
		"24 ✗ refuted: open counterexample"+open, "24"+debug,
		"25 ✓ covered: open witness"+open, "25"+debug,
		"26 unreachable (proved) []"))
	sameAs(t, "diagnostics", c.formal(), []string{"19 formal/proved 4",
		"23 formal/refuted 1", "24 formal/refuted 1",
		"26 formal/cover-unreachable 2"})
	for _, f := range []string{"proofs/top-low.proof",
		"proofs/top-none.proof", "traces/top-two.trace",
		"traces/top-two.replay.trace", "traces/top-hit.trace",
		"traces/top-two.replay.repro.json"} {
		if _, err := sim.FS.ReadFile("/work/.gohard/" + f); err != nil {
			t.Error(err)
		}
	}
	// The result is there, so nothing is proved again.
	var w struct{ FST string }
	if e := c.prove(server.CmdCounterexample, server.ProofArgs{
		URI: topURI, Position: posOf(proofText, "late :")},
		&w); e != "" || w.FST != ".gohard/traces/top-late.replay.fst" {
		t.Errorf("open: %q, %q", w.FST, e)
	}
	for _, x := range []struct {
		a    server.ProofArgs
		want string
	}{
		{server.ProofArgs{Unit: "top", Property: "low"},
			"low has no run to open"},
		{server.ProofArgs{Unit: "top", Property: "nix"},
			"no such property"},
		{server.ProofArgs{Unit: "nix"}, "no design with properties nix"},
		{server.ProofArgs{URI: "file:///x"}, "no design with properties"},
	} {
		if e := c.prove(server.CmdCounterexample, x.a,
			nil); !strings.Contains(e, x.want) {
			t.Errorf("%+v: %q, want %q", x.a, e, x.want)
		}
	}
	c.deliver(`{"jsonrpc":"2.0","method":"textDocument/didChange",` +
		`"params":{"textDocument":{"uri":"` + topURI + `","version":2},` +
		`"contentChanges":[{"text":` +
		string(mustJSON(strings.ReplaceAll(proofText, "n < 12",
			"n < 11"))) + `}]}}`)
	sameAs(t, "after an edit", c.lenses(topURI), before)
	sameAs(t, "diagnostics after an edit", c.formal(), nil)
	c.deliver(`{"jsonrpc":"2.0","method":"textDocument/didChange",` +
		`"params":{"textDocument":{"uri":"` + topURI + `","version":3},` +
		`"contentChanges":[{"text":"entity top is"}]}}`)
	for _, l := range c.lenses(topURI) {
		if strings.Contains(l, "rove") {
			t.Errorf("a broken text has the lens %s", l)
		}
	}
}

// TestCounterexampleCursor: a Surfer that takes commands shows the run
// with its cursor at the violation or hit.
func TestCounterexampleCursor(t *testing.T) {
	sf := &wcptest.Surfer{}
	sim := clientEnv(project{"top.vhd": []byte(proofText)},
		simenv.Options{Listeners: surferOn(sf)})
	c := newEditor(t, sim)
	for _, p := range []string{"two", "late", "hit", "two"} {
		var got struct {
			Testbench, FST string
			Signals        []string
		}
		if e := c.prove(server.CmdCounterexample, server.ProofArgs{
			Unit: "top", Property: p}, &got); e != "" {
			t.Fatal(e)
		}
		file := ".gohard/traces/top-" + p + ".replay"
		if got.Testbench != "top" || got.FST != file+".fst" ||
			!strings.HasSuffix(sf.File, filepath.FromSlash(file+".fst")) {
			t.Errorf("%s: %+v, the viewer has %s", p, got, sf.File)
		}
		want := []string{"top.a", "top.clk", "top.n", "top.q", "top.rst"}
		slices.Sort(got.Signals)
		sameAs(t, "signals", got.Signals, want)
		r, err := trace.Open(sim.Env().FS, "/work/"+file+".trace")
		if err != nil {
			t.Fatal(err)
		}
		at := int64(-1)
		tr, err := r.Trace()
		if err != nil {
			t.Fatal(err)
		}
		line := strings.Count(proofText[:strings.Index(proofText,
			"  "+p)], "\n") + 1
		for _, e := range tr.Events {
			if e.Line == line {
				at = int64(e.Time)
			}
		}
		if at <= 0 || sf.Cursor != at {
			t.Errorf("%s: the cursor is at %d, not %d", p, sf.Cursor, at)
		}
	}
}

// TestDebugCounterexample: the editor gets a launch configuration of
// the debugger for the run.
func TestDebugCounterexample(t *testing.T) {
	c := newEditor(t, clientEnv(project{"top.vhd": []byte(proofText)},
		simenv.Options{}))
	var got server.DebugLaunch
	if e := c.prove(server.CmdDebug, server.ProofArgs{Unit: "top",
		Property: "late"}, &got); e != "" {
		t.Fatal(e)
	}
	if want := (server.DebugLaunch{Type: "gohard", Request: "launch",
		Name: "GoHard: late of top", Cwd: filepath.FromSlash("/work"),
		Trace: ".gohard/traces/top-late.replay.trace"}); got != want {
		t.Errorf("got %+v", got)
	}
	if e := c.prove(server.CmdDebug, server.ProofArgs{Unit: "top",
		Property: "low"}, nil); !strings.Contains(e, "no run to open") {
		t.Errorf("a proved property: %q", e)
	}
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// TestProveOnSave: off by default; when on it searches a few steps and
// says nothing of what it did not decide.
func TestProveOnSave(t *testing.T) {
	const save = `{"jsonrpc":"2.0","method":"textDocument/didSave",` +
		`"params":{"textDocument":{"uri":"` + topURI + `"}}}`
	for _, on := range []bool{false, true} {
		p := project{"top.vhd": []byte(proofText)}
		if on {
			p["gohard.yaml"] = []byte("formal:\n  on_save: true\n" +
				"  on_save_depth: 6\n")
		}
		c := newEditor(t, clientEnv(p, simenv.Options{}))
		c.open(topURI, proofText)
		c.deliver(save)
		n := 0
		for _, l := range c.lenses(topURI) {
			if strings.Contains(l, "refuted") {
				n++
			}
		}
		if on != (n > 0) {
			t.Errorf("on_save %v: %d refuted properties", on, n)
		}
		for _, d := range c.formal() {
			if strings.Contains(d, "unknown") {
				t.Errorf("on_save reports %s", d)
			}
		}
		logs := len(c.since(0, "window/logMessage"))
		c.deliver(save)
		if len(c.since(0, "window/logMessage")) != logs {
			t.Error("the same text is proved again")
		}
	}
}

// TestProofAssumptions: nothing is proved while it is not known whether
// the assumptions let a run go on for ever.
func TestProofAssumptions(t *testing.T) {
	const text = `library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
entity top is
  port (clk, a : in std_logic; y : out std_logic);
end;
architecture rtl of top is
  signal n : unsigned(31 downto 0) := x"00000000";
  default clock is rising_edge(clk);
begin
  process (clk) begin if rising_edge(clk) then n <= n + 1; end if;
  end process;
  y <= n(31) and a;
  m : assume always n /= x"ffffffff" or a = '1';
  p : assert always y = '0' or a = '1';
end;
`
	p := project{"top.vhd": []byte(text), "gohard.yaml": []byte(
		"formal:\n  on_save: true\n  on_save_depth: 3\n")}
	c := newEditor(t, clientEnv(p, simenv.Options{}))
	c.open(topURI, text)
	c.deliver(`{"jsonrpc":"2.0","method":"textDocument/didSave",` +
		`"params":{"textDocument":{"uri":"` + topURI + `"}}}`)
	logs := strings.Join(c.since(0, "window/logMessage"), "\n")
	if !strings.Contains(logs, "proved top: 1 unknown") {
		t.Error(logs)
	}
}
