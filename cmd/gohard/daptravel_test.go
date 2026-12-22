package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/env/realenv"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// editor is how one editor talks to `gohard dap`: its initialize
// arguments and how a user sets a data breakpoint in it.
type editor struct {
	name string
	init map[string]any
	// watch sets a data breakpoint on signal of the frame's Signals
	// scope with a condition.
	watch func(d *dapClient, frame int, signal, condition string)
}

// editors are nvim-dap, whose user types commands in the REPL
// (:GoHardDebug does the same), and VS Code, whose user picks "Break on
// Value Change" in the Variables view.
var editors = []editor{
	{"nvim-dap", map[string]any{"clientID": "neovim",
		"clientName": "neovim", "adapterID": "gohard",
		"pathFormat": "path", "linesStartAt1": true,
		"columnsStartAt1": true, "supportsVariableType": true,
		"locale": "en_US"},
		func(d *dapClient, frame int, signal, condition string) {
			d.request("evaluate", map[string]any{"context": "repl",
				"frameId":    frame,
				"expression": "watch " + signal + " " + condition}, nil)
		}},
	{"VS Code", map[string]any{"clientID": "vscode",
		"clientName": "Visual Studio Code", "adapterID": "gohard",
		"pathFormat": "path", "linesStartAt1": true,
		"columnsStartAt1": true, "supportsVariableType": true,
		"supportsVariablePaging": true, "supportsMemoryEvent": true,
		"supportsRunInTerminalRequest": true, "locale": "en"},
		func(d *dapClient, frame int, signal, condition string) {
			d.io.t.Helper()
			var info struct{ DataID, Description string }
			d.request("dataBreakpointInfo", map[string]any{
				"variablesReference": d.scope(frame, "Signals"),
				"name":               signal, "frameId": frame}, &info)
			if info.DataID == "" {
				d.io.t.Fatalf("no data breakpoint on %s: %+v", signal,
					info)
			}
			var bps struct {
				Breakpoints []struct {
					Verified bool
					Message  string
				}
			}
			d.request("setDataBreakpoints", map[string]any{
				"breakpoints": []map[string]any{{
					"dataId": info.DataID, "accessType": "write",
					"condition": condition}}}, &bps)
			if len(bps.Breakpoints) != 1 ||
				!bps.Breakpoints[0].Verified {
				d.io.t.Fatalf("data breakpoint on %s: %+v", signal, bps)
			}
		}},
}

// scope is the variables reference of the frame's scope called name.
func (d *dapClient) scope(frame int, name string) int {
	d.io.t.Helper()
	var sc struct {
		Scopes []struct {
			Name               string
			VariablesReference int
		}
	}
	d.request("scopes", map[string]any{"frameId": frame}, &sc)
	for _, s := range sc.Scopes {
		if s.Name == name {
			return s.VariablesReference
		}
	}
	d.io.t.Fatalf("frame %d has no scope %s", frame, name)
	return 0
}

// open runs an editor's start of a session: initialize, launch, the
// exception filters and configurationDone.
func (e editor) open(t *testing.T, bin, dir string, args map[string]any,
	filters ...string,
) (*dapClient, func()) {
	t.Helper()
	d, done := dialDAP(t, bin, dir)
	var caps struct {
		SupportsStepBack, SupportsDataBreakpoints,
		SupportsSteppingGranularity bool
	}
	d.request("initialize", e.init, &caps)
	if !caps.SupportsStepBack || !caps.SupportsDataBreakpoints ||
		!caps.SupportsSteppingGranularity {
		t.Fatalf("capabilities %+v", caps)
	}
	args["type"], args["request"] = "gohard", "launch"
	args["name"] = "GoHard"
	d.request("launch", args, nil)
	d.event("initialized", nil)
	if filters == nil {
		filters = []string{}
	}
	d.request("setExceptionBreakpoints", map[string]any{
		"filters": filters}, nil)
	d.request("configurationDone", nil, nil)
	return d, done
}

// at checks where a move stopped.
func (d *dapClient) at(st dapStopped, want string) dapStopped {
	d.io.t.Helper()
	if !strings.Contains(st.Description, want) {
		d.io.t.Fatalf("stopped %s, want %s", st.Description, want)
	}
	return st
}

func (d *dapClient) move(command string, st dapStopped, reason,
	want string,
) dapStopped {
	d.io.t.Helper()
	d.request(command, map[string]any{"threadId": st.ThreadID}, nil)
	return d.at(d.stopped(reason), want)
}

func (d *dapClient) repl(expr string) string {
	d.io.t.Helper()
	var r struct{ Result string }
	d.request("evaluate", map[string]any{"expression": expr,
		"context": "repl"}, &r)
	return r.Result
}

// TestDAPTimeTravel is the editor fixture of #74: over the stdio of the
// built binary, clients that send what nvim-dap and VS Code send debug
// the wait_forms, force_ext and assert_fail corpus testbenches with
// data breakpoints, exception breakpoints and reverse steps.
func TestDAPTimeTravel(t *testing.T) {
	bin := buildGohard(t)
	for _, e := range editors {
		t.Run(e.name+"/wait_forms", func(t *testing.T) {
			d, done := e.open(t, bin, copyDesign(t, "wait_forms"),
				map[string]any{"testbench": "wait_forms_tb",
					"stopOnEntry": true})
			st := d.stopped("entry")
			e.watch(d, d.frames(st.ThreadID)[0].ID, "a", "= '1'")
			st = d.move("continue", st, "data breakpoint", "at 10 ns")
			// The process that set the value is shown.
			if f := d.frames(st.ThreadID)[0]; f.Name != "stim" {
				t.Errorf("stopped in %+v, want stim", f)
			}
			st = d.move("continue", st, "data breakpoint", "at 60 ns")
			if v := d.vars(d.frames(st.ThreadID)[0].ID,
				"Signals"); v["a"] != "'1'" || v["b"] != "'0'" ||
				v["c"] != "'1'" {
				t.Errorf("signals at 60 ns: %v", v)
			}
			if got := d.repl("why a"); !strings.Contains(got,
				"since 60 ns, delta 0 (was '0'), set by "+
					"wait_forms_tb.stim at wait_forms_tb.vhd:") {
				t.Errorf("why a: %s", got)
			}
			st = d.move("reverseContinue", st, "data breakpoint",
				"at 10 ns")
			d.request("next", map[string]any{"threadId": st.ThreadID,
				"granularity": "instruction"}, nil)
			st = d.at(d.stopped("step"), "at 10 ns, delta 1")
			if v := d.vars(d.frames(st.ThreadID)[0].ID,
				"Signals"); v["n_on"] != "1" {
				t.Errorf("signals after a delta: %v", v)
			}
			d.request("stepBack", map[string]any{
				"threadId": st.ThreadID, "granularity": "instruction"},
				nil)
			// Back onto the data breakpoint.
			st = d.at(d.stopped("data breakpoint"), "at 10 ns, delta 0")
			d.move("reverseContinue", st, "entry", "statement 1")
			done()
		})
		t.Run(e.name+"/force_ext", func(t *testing.T) {
			d, done := e.open(t, bin, copyDesign(t, "force_ext"),
				map[string]any{"testbench": "force_ext_tb",
					"stopOnEntry": true})
			st := d.stopped("entry")
			e.watch(d, d.frames(st.ThreadID)[0].ID, "y", `= "0110"`)
			st = d.move("continue", st, "data breakpoint", "at 5 ns")
			// The forced value leads to the force, not to comb.
			tb := filepath.Join("..", "..", "testdata", "corpus",
				"force_ext", "force_ext_tb.vhd")
			var why struct {
				Signal, Value, Process string
				Line                   int
				Source                 struct{ Path string }
			}
			d.request("gohard/why", map[string]any{
				"signal": "dut.mid"}, &why)
			line := lineOf(t, tb, "force \"0110\"")
			if why.Value != `"0110"` || why.Process !=
				"force_ext_tb.chk.stim" || why.Line != line ||
				filepath.Base(why.Source.Path) != "force_ext_tb.vhd" {
				t.Errorf("why dut.mid: %+v, want line %d", why, line)
			}
			st = d.move("stepBack", st, "step", "at 5 ns, delta 1")
			st = d.move("stepBack", st, "step", "at 4 ns, delta 2")
			d.move("reverseContinue", st, "entry", "statement 1")
			done()
		})
		t.Run(e.name+"/assert_fail", func(t *testing.T) {
			d, done := e.open(t, bin, copyDesign(t, "assert_fail"),
				map[string]any{"testbench": "assert_fail_tb",
					"stopAtEnd": true}, "warning")
			st := d.at(d.stopped("exception"),
				"warning: assert_fail: sum wrapped to 2, at 20 ns")
			e.watch(d, d.frames(st.ThreadID)[0].ID, "s", "")
			st = d.move("continue", st, "data breakpoint", "at 20 ns")
			st = d.move("continue", st, "exception", "at 30 ns")
			var out string
			d.request("continue", map[string]any{
				"threadId": st.ThreadID}, nil)
			d.event("stopped", &out)
			if !strings.Contains(out, "halted at 30 ns") {
				t.Errorf("output at the end: %s", out)
			}
			st = d.move("reverseContinue", st, "exception",
				"expected 12, got 11, at 30 ns")
			if v := d.vars(d.frames(st.ThreadID)[0].ID,
				"Signals"); v["s"] != `"1011"` {
				t.Errorf("signals at the assertion: %v", v)
			}
			// The step back meets the event of s first.
			st = d.move("stepBack", st, "data breakpoint", "at 20 ns")
			d.move("reverseContinue", st, "exception", "at 20 ns")
			done()
		})
	}
}

// TestDAPFork is the fork fixture of #74: a fork forces a signal from
// the current stop on and writes its own trace; the run's trace and
// session stay as they are, the traces first differ in the delta after
// the stop, `gohard check --sim --repro` of the fork's repro file
// writes the same fork trace again, and the fork can be debugged.
func TestDAPFork(t *testing.T) {
	bin := buildGohard(t)
	dir := copyDesign(t, "wait_forms")
	check := func(args ...string) {
		t.Helper()
		cmd := exec.Command(bin, append([]string{"check"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil &&
			cmd.ProcessState.ExitCode() != 1 {
			t.Fatalf("check %v: %v\n%s", args, err, out)
		}
	}
	read := func(name string) (*trace.Trace, []byte) {
		t.Helper()
		name = filepath.Join(dir, ".gohard", "traces", name)
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		r, err := trace.Open(realFS(t), name)
		if err != nil {
			t.Fatal(err)
		}
		tr, err := r.Trace()
		if err != nil {
			t.Fatal(err)
		}
		return tr, b
	}
	check("--sim", "--tb", "wait_forms_tb")
	base, before := read("wait_forms_tb-0.trace")

	d, done := editors[0].open(t, bin, dir, map[string]any{
		"testbench": "wait_forms_tb", "stopOnEntry": true})
	d.stopped("entry")
	d.repl("at 30 ns 0")
	d.event("continued", nil)
	d.at(d.stopped("goto"), "at 30 ns, delta 0")
	got := d.repl("fork b = '0'")
	if !strings.Contains(got, "traces/wait_forms_tb-0.fork-1.trace") {
		t.Fatalf("fork: %s", got)
	}
	if v := d.repl("wait_forms_tb.b"); v != "'1'" {
		t.Errorf("the fork changed the session: b = %s", v)
	}
	// A fork whose trace is gone keeps its number: its repro file is not
	// written over.
	gone := filepath.Join(dir, ".gohard", "traces",
		"wait_forms_tb-0.fork-1.trace")
	kept, err := os.ReadFile(gone)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if got = d.repl("fork x = '1', a = 'X'"); !strings.Contains(got,
		"fork-2.trace") {
		t.Fatalf("second fork: %s", got)
	}
	if err := os.WriteFile(gone, kept, 0o644); err != nil {
		t.Fatal(err)
	}
	d.repl("end")
	d.event("continued", nil)
	d.stopped("goto")
	if m := d.call("evaluate", map[string]any{"context": "repl",
		"expression": "fork b = '1'"}); !strings.Contains(
		str(m, "message"), "the run ends before the fork's forces") {
		t.Fatalf("a fork from the end: %s", m)
	}
	if _, err := os.Stat(filepath.Join(dir, ".gohard", "traces",
		"wait_forms_tb-0.fork-3.trace")); err == nil {
		t.Error("a fork with no force made wrote a trace")
	}
	done()

	fork, first := read("wait_forms_tb-0.fork-1.trace")
	if _, after := read("wait_forms_tb-0.trace"); string(after) !=
		string(before) {
		t.Error("the fork changed the run's trace")
	}
	const traces = ".gohard/traces/wait_forms_tb-0"
	if out := traceDiff(t, bin, dir, 1, traces+".trace",
		traces+".fork-1.trace"); !strings.Contains(out,
		"the first difference:\n30 ns delta 1: wait_forms_tb.b\n  a: ") {
		t.Errorf("trace diff of the run and its fork:\n%s", out)
	}
	i := 0
	for ; i < min(len(base.Changes), len(fork.Changes)); i++ {
		x, y := base.Changes[i], fork.Changes[i]
		if x.Time != y.Time || x.Delta != y.Delta ||
			x.Signal != y.Signal || !x.Value.Equal(y.Value) {
			break
		}
	}
	if i == len(fork.Changes) || fork.Changes[i].Time != 30_000_000 ||
		fork.Changes[i].Delta != 1 || fork.Signals[fork.Changes[i].
		Signal].Path != "wait_forms_tb.b" {
		t.Fatalf("the traces first differ at change %d: %+v", i,
			fork.Changes[i])
	}

	repro := ".gohard/traces/wait_forms_tb-0.fork-1.repro.json"
	b, err := os.ReadFile(filepath.Join(dir, repro))
	if err != nil {
		t.Fatal(err)
	}
	var h struct {
		Fork   int
		Forces []map[string]any
	}
	if err := json.Unmarshal(b, &h); err != nil || h.Fork != 1 ||
		len(h.Forces) != 1 || h.Forces[0]["signal"] !=
		"wait_forms_tb.b" || h.Forces[0]["value"] != "0" ||
		h.Forces[0]["time"] != "30 ns" {
		t.Fatalf("repro header %+v, %v", h, err)
	}
	if err := os.Remove(filepath.Join(dir, ".gohard", "traces",
		"wait_forms_tb-0.fork-1.trace")); err != nil {
		t.Fatal(err)
	}
	check("--sim", "--repro", repro)
	if _, again := read("wait_forms_tb-0.fork-1.trace"); string(again) !=
		string(first) {
		t.Error("replaying the repro file gives another trace")
	}
	if _, after := read("wait_forms_tb-0.trace"); string(after) !=
		string(before) {
		t.Error("replaying the fork changed the run's trace")
	}

	d, done = editors[1].open(t, bin, dir, map[string]any{
		"repro": repro, "stopOnEntry": true})
	d.stopped("entry")
	d.repl("at 30 ns")
	d.event("continued", nil)
	d.at(d.stopped("goto"), "at 30 ns")
	if got := d.repl("why b"); !strings.Contains(got, "b = '0' since "+
		"30 ns, delta 1 (was '1'), set by no known process") {
		t.Errorf("why b in the fork: %s", got)
	}
	done()
}

// TestDAPPostMortem opens the trace a run left in the same adapter: at
// its end, back to a data breakpoint, and into the code.
func TestDAPPostMortem(t *testing.T) {
	bin := buildGohard(t)
	dir := copyDesign(t, "assert_fail")
	cmd := exec.Command(bin, "check", "--sim", "--seed", "3")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); cmd.ProcessState == nil ||
		cmd.ProcessState.ExitCode() != 1 {
		t.Fatalf("check: %v\n%s", err, out)
	}
	for _, e := range editors {
		d, done := e.open(t, bin, dir, map[string]any{
			"trace": ".gohard/traces/assert_fail_tb-3.trace"}, "warning")
		st := d.at(d.stopped("goto"), "end of the trace; "+
			"error: assert_fail: expected 12, got 11, at 30 ns")
		st = d.move("reverseContinue", st, "exception", "at 20 ns")
		f := d.frames(st.ThreadID)[0]
		if f.Name != "check" || filepath.Base(f.Source.Path) !=
			"assert_fail_tb.vhd" {
			t.Errorf("%s: frame %+v", e.name, f)
		}
		if v := d.vars(f.ID, "Signals"); v["s"] != `"0010"` {
			t.Errorf("%s: signals %v", e.name, v)
		}
		st = d.move("stepBack", st, "step", "statement")
		if f := d.frames(st.ThreadID)[0]; f.Line == 0 {
			t.Errorf("%s: in code: %+v", e.name, f)
		}
		done()
	}
}

func realFS(t *testing.T) env.FS {
	t.Helper()
	return realenv.New(realenv.Options{}).FS
}

// traceDiff runs `gohard trace diff`, which must exit with code, and
// returns its output.
func traceDiff(t *testing.T, bin, dir string, code int, args ...string,
) string {
	t.Helper()
	cmd := exec.Command(bin, append([]string{"trace", "diff"}, args...)...)
	cmd.Dir = dir
	out, _ := cmd.CombinedOutput()
	if got := cmd.ProcessState.ExitCode(); got != code {
		t.Fatalf("trace diff %v: exit %d, want %d\n%s", args, got, code,
			out)
	}
	return string(out)
}

// TestDAPReplayedRun: a run whose signals a trace replays (#100) opens
// by its repro file and by its trace, travels, and forks; the fork's
// repro file, which has the replay and the forces, gives it again.
func TestDAPReplayedRun(t *testing.T) {
	bin := buildGohard(t)
	dir := copyDesign(t, "wait_forms")
	check := func(args ...string) {
		t.Helper()
		cmd := exec.Command(bin, append([]string{"check", "--sim"},
			args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil &&
			cmd.ProcessState.ExitCode() != 1 {
			t.Fatalf("check %v: %v\n%s", args, err, out)
		}
	}
	const traces = ".gohard/traces/"
	check("--tb", "wait_forms_tb")
	check("--tb", "wait_forms", "--replay", traces+"wait_forms_tb-0.trace")
	const run = traces + "wait_forms-0.replay"
	was, err := os.ReadFile(filepath.Join(dir, run+".trace"))
	if err != nil {
		t.Fatal(err)
	}

	// The run would replace the trace it replays, also behind a link.
	err = os.Symlink(run+".trace", filepath.Join(dir, "link.trace"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "check", "--sim", "--tb", "wait_forms",
		"--replay", "link.trace")
	cmd.Dir = dir
	if out, _ := cmd.CombinedOutput(); !strings.Contains(string(out),
		"the trace of the new run would replace it") {
		t.Errorf("a replay of a link to its own trace:\n%s", out)
	}

	d, done := editors[0].open(t, bin, dir, map[string]any{
		"repro": run + ".repro.json", "stopOnEntry": true})
	d.stopped("entry")
	d.repl("at 110 ns 0")
	d.event("continued", nil)
	st := d.at(d.stopped("goto"), "at 110 ns, delta 0")
	d.move("stepBack", st, "step", "at ")
	d.repl("at 110 ns 0")
	d.event("continued", nil)
	d.at(d.stopped("goto"), "at 110 ns, delta 0")
	if got := d.repl("fork x = '0'"); !strings.Contains(got,
		"wait_forms-0.replay.fork-1.trace") {
		t.Fatalf("fork: %s", got)
	}
	done()

	out := traceDiff(t, bin, dir, 1, run+".trace", run+".fork-1.trace")
	if !strings.Contains(out, "110 ns delta 1: wait_forms.x\n") {
		t.Errorf("the replayed run and its fork:\n%s", out)
	}
	fork := filepath.Join(dir, run+".fork-1.trace")
	if err := os.Rename(fork, filepath.Join(dir, "first.trace")); err !=
		nil {
		t.Fatal(err)
	}
	check("--repro", run+".fork-1.repro.json")
	traceDiff(t, bin, dir, 0, "--strict", "first.trace",
		run+".fork-1.trace")
	if now, err := os.ReadFile(filepath.Join(dir, run+".trace")); err !=
		nil || string(now) != string(was) {
		t.Errorf("the fork changed the replayed run's trace (%v)", err)
	}

	// The finished trace of the fork, and a step into its code.
	d, done = editors[1].open(t, bin, dir, map[string]any{
		"trace": run + ".fork-1.trace"})
	st = d.at(d.stopped("goto"), "end of the trace, at 112 ns")
	d.move("stepBack", st, "step", "statement")
	done()
}

// TestDAPCounterexample: the runs that a proof in the editor found open
// at the violation or hit, and step back into the code (#96): the repro
// file next to the trace gives the same run.
func TestDAPCounterexample(t *testing.T) {
	bin := buildGohard(t)
	dir := t.TempDir()
	src, err := os.ReadFile("../../testdata/lsp/counterexample/refuted/" +
		"in/arb.vhd")
	if err != nil {
		t.Fatal(err)
	}
	// fair fails in the run of late too, before it.
	text := strings.Replace(string(src), "end architecture rtl;",
		"  late : assert always (req = \"11\" -> next[3] (g = \"00\"));\n"+
			"end architecture rtl;", 1)
	if err := os.WriteFile(filepath.Join(dir, "arb.vhd"), []byte(text),
		0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "lsp", "prove", "--at", "arb.vhd:5:1")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("prove: %v\n%s", err, out)
	}
	for i, p := range []string{"fair", "late", "soon", "first"} {
		d, done := editors[i%2].open(t, bin, dir, map[string]any{
			"trace": ".gohard/traces/arb-" + p + ".replay.trace"})
		st := d.at(d.stopped("goto"), "end of the trace")
		st = d.move("stepBack", st, "step", "statement")
		if f := d.frames(st.ThreadID)[0]; filepath.Base(
			f.Source.Path) != "arb.vhd" || f.Line == 0 {
			t.Errorf("%s: in code: %+v", p, f)
		}
		done()
	}
}

// TestDAPTraceCursor: a stop in a finished trace names the seed of its
// repro file or of the launch for the editor's waveform cursor (#76),
// and a trace whose run is not known has none.
func TestDAPTraceCursor(t *testing.T) {
	bin := buildGohard(t)
	dir := copyDesign(t, "assert_fail")
	const big = "9007199254740993" // no float64
	for _, seed := range []string{"3", big} {
		cmd := exec.Command(bin, "check", "--sim", "--seed", seed)
		cmd.Dir = dir
		_ = cmd.Run() // the testbench fails
	}
	const run = ".gohard/traces/assert_fail_tb-"
	b, err := os.ReadFile(filepath.Join(dir, run+"3.trace"))
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"alone.trace": string(b),
		"capture.trace": "gohard-trace 2\ntestbench assert_fail_tb\n" +
			"end 20\nsource hardware\ninput capture a.cap " +
			strings.Repeat("0", 64) + "\nstream 0 clk 10 0\n" +
			"type std_logic logic\nsignal top.d std_logic in\n" +
			"0 0 top.d 0 -\n10 0 top.d 1 -\n",
	} {
		err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name, trace string
		seed        any
		want        string
	}{
		{"with its repro file", run + "3.trace", nil, "3"},
		{"alone", "alone.trace", nil, ""},
		{"a random seed", "alone.trace", "random", ""},
		{"with a seed", "alone.trace", 3, "3"},
		{"with a seed in text", "alone.trace", "3", "3"},
		{"a capture", "capture.trace", 3, ""},
		{"a seed no editor can read", run + big + ".trace", nil, ""},
	} {
		d, done := editors[0].open(t, bin, dir, map[string]any{
			"trace": c.trace, "seed": c.seed}, "warning")
		var s struct {
			Cursor struct {
				Testbench string          `json:"testbench"`
				Seed      json.RawMessage `json:"seed"`
			} `json:"gohardCursor"`
		}
		err := json.Unmarshal(d.event("stopped", nil)["body"], &s)
		if err != nil {
			t.Fatal(err)
		}
		if string(s.Cursor.Seed) != c.want || c.want != "" &&
			s.Cursor.Testbench != "assert_fail_tb" {
			t.Errorf("%s: the cursor is %+v, want seed %q", c.name,
				s.Cursor, c.want)
		}
		done()
	}
}
