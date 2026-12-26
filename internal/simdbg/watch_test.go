package simdbg_test

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/corpus"
	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/simdbg"
	"github.com/connerohnesorge/gohard/v3/internal/simrun"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

type instant struct {
	at    uint64
	delta uint32
}

// TestWatchEvents checks the signal-event data breakpoints against the
// trace of a plain run: on every corpus design, for three random
// signals, continue stops in exactly the delta cycles the trace has a
// change of the signal in, and reverseContinue from the end stops in
// them in reverse order.
func TestWatchEvents(t *testing.T) {
	const most = 60 // stops per signal
	for i, d := range designs(t) {
		t.Run(d.Name, func(t *testing.T) {
			t.Parallel()
			rng := &env.SplitMix64{State: uint64(i) + 1}
			o, ok := options(t, d, 0)
			if !ok {
				t.Skip("does not simulate")
			}
			plain := simrun.Run(o).Trace
			if plain == nil || len(plain.Signals) == 0 {
				t.Skip("no signal")
			}
			for range 3 {
				path := plain.Signals[env.Intn(rng,
					len(plain.Signals))].Path
				sig, _ := plain.Lookup(path)
				var want []instant
				for _, c := range plain.ChangesOf(sig)[1:] {
					want = append(want, instant{uint64(c.Time),
						c.Delta})
				}
				s := simdbg.Start(o)
				w, err := s.NewWatch(7, path, "", nil)
				if err != nil {
					t.Fatal(err)
				}
				s.SetWatches([]*simdbg.Watch{w})
				run := func(m simdbg.Move) (got []instant) {
					for len(got) < most {
						r := s.Move(m)
						if r.Stop == nil || r.Reason ==
							simdbg.ReasonEntry {
							break
						}
						if r.Reason != simdbg.ReasonData ||
							!r.Stop.Boundary ||
							!slices.Equal(r.Watches, []int{7}) {
							t.Fatalf("%s: %+v", path, r)
						}
						got = append(got, instant{
							uint64(r.Stop.Time), r.Stop.Delta})
					}
					return got
				}
				first := want[:min(len(want), most)]
				if got := run(simdbg.Continue); !slices.Equal(got,
					first) {
					t.Fatalf("%s: stops %v, want %v", path, got, first)
				}
				s.SetWatches(nil)
				if len(want) >= most {
					for !s.Move(simdbg.Continue).Ended {
					}
				}
				s.SetWatches([]*simdbg.Watch{w})
				slices.Reverse(want)
				first = want[:min(len(want), most)]
				if got := run(simdbg.ReverseContinue); !slices.Equal(
					got, first) {
					t.Fatalf("%s: back %v, want %v", path, got, first)
				}
			}
		})
	}
}

// TestDebuggingKeepsTrace is the second property of #74: a run with a
// random mix of line breakpoints, data breakpoints, conditions,
// alarms, steps forward and back of every granularity, reverse
// continues and causality queries records the trace, status,
// diagnostics and files of a run without the debugger.
func TestDebuggingKeepsTrace(t *testing.T) {
	for i, d := range designs(t) {
		t.Run(d.Name, func(t *testing.T) {
			t.Parallel()
			for seed := range uint64(2) {
				rng := &env.SplitMix64{State: uint64(i)*2 + seed + 99}
				o, ok := options(t, d, seed)
				if !ok {
					t.Skip("does not simulate")
				}
				plain := simrun.Run(o)
				if plain.Trace == nil {
					t.Skip("does not simulate")
				}
				s := simdbg.StartBudget(o, 1<<uint(14+env.Intn(rng, 12)))
				mix(t, s, plain.Trace, d.Runs()[0].Paths, rng)
				got, ok := s.Outcome()
				if !ok {
					t.Fatal("the run did not end")
				}
				compareOutcomes(t, seed, plain, got)
				if len(got.Files) != len(plain.Files) {
					t.Fatalf("%d files, want %d", len(got.Files),
						len(plain.Files))
				}
				for i, f := range got.Files {
					if f.Path != plain.Files[i].Path ||
						!bytes.Equal(f.Data, plain.Files[i].Data) {
						t.Fatalf("file %s differs", f.Path)
					}
				}
			}
		})
	}
}

func mix(t *testing.T, s *simdbg.Session, tr *trace.Trace,
	paths []string, rng *env.SplitMix64,
) {
	t.Helper()
	moves := []simdbg.Move{simdbg.Continue, simdbg.Next, simdbg.StepIn,
		simdbg.StepOut, simdbg.StepBack, simdbg.ReverseContinue}
	set := func() {
		var ws []*simdbg.Watch
		for id := range env.Intn(rng, 3) {
			if len(tr.Signals) == 0 {
				break
			}
			sg := tr.Signals[env.Intn(rng, len(tr.Signals))]
			cond := []string{"", "is_x(" + sg.Path + ")",
				sg.Path + "'event"}[env.Intn(rng, 3)]
			name := sg.Path
			if cond != "" && env.Intn(rng, 2) == 0 {
				name = ""
			}
			w, err := s.NewWatch(id, name, cond, nil)
			if err == nil {
				ws = append(ws, w)
			}
		}
		s.SetWatches(ws)
		s.SetAlarms(simdbg.Alarms{
			Severity: trace.Severity(env.Intn(rng, 5)),
			Glitch:   env.Intn(rng, 2) == 0})
		for _, p := range paths {
			var on []int
			for _, l := range s.Lines(p) {
				if env.Intn(rng, 12) == 0 {
					on = append(on, l)
				}
			}
			s.SetBreakpoints(p, on)
		}
	}
	for i := range 40 {
		if i%10 == 0 {
			set()
		}
		s.Step(moves[env.Intn(rng, len(moves))],
			granularities[env.Intn(rng, len(granularities))])
		if len(tr.Signals) > 0 && env.Intn(rng, 4) == 0 {
			p := tr.Signals[env.Intn(rng, len(tr.Signals))].Path
			if r, err := s.Signal(p, nil); err != nil {
				t.Fatal(err)
			} else if s.Stop() != nil {
				if _, ok := s.Cone(r, 3); !ok {
					t.Fatalf("no cause of %s", p)
				}
			}
		}
	}
	s.SetWatches(nil)
	s.SetAlarms(simdbg.Alarms{})
	for _, p := range paths {
		s.SetBreakpoints(p, nil)
	}
	if _, ok := s.Outcome(); !ok && !s.Move(simdbg.Continue).Ended {
		t.Fatal("the run does not end")
	}
}

// TestEveryChangeHasACause is the source property of #74: on every
// corpus design each change after the initial values leads to a
// process of the model with a source line, forced and released values
// included, and to the statement that assigned it, which that process
// ran; a change of a stand-in model says so.
func TestEveryChangeHasACause(t *testing.T) {
	const most = 40 // statements replayed per design
	for _, d := range append(designs(t), corpus.Design{Name: "ports"}) {
		t.Run(d.Name, func(t *testing.T) {
			t.Parallel()
			o, ok := inline(t, portsTB, "tb"), true
			if d.Name != "ports" {
				o, ok = options(t, d, 0)
			}
			if !ok {
				t.Skip("does not simulate")
			}
			s := simdbg.Start(o)
			all := s.History()
			n := 0
			for _, c := range all {
				if c.Initial {
					continue
				}
				n++
				if c.Process < 0 || c.Statement <= 0 {
					t.Fatalf("%+v has no cause", c)
				}
				p := s.Model().Processes[c.Process]
				if p.Src.Line == 0 || p.Src.TraceFile() == "" {
					t.Fatalf("%+v: process %s has no source", c, p.Path)
				}
			}
			for i, step := 0, max(1, len(all)/most); i < len(all); i +=
				step {
				c := all[i]
				w, ok := s.WhyAt(c.Path, c.Cycle)
				if !ok || w.Cycle != c.Cycle || w.Initial != c.Initial ||
					w.Src.Line == 0 || !w.Initial &&
					w.Path != s.Model().Processes[c.Process].Path {
					t.Fatalf("cause of %+v: %+v", c, w)
				}
				if c.Initial {
					continue
				}
				if s.Model().Processes[c.Process].Modeled != w.Modeled {
					t.Fatalf("modeled %+v", w)
				}
				g := s.Goto(c.Statement)
				if g.Stop == nil || g.Stop.Process != c.Process ||
					g.Stop.Src != w.Src || g.Stop.Cycle > c.Cycle {
					t.Fatalf("statement of %+v: %s, want %+v", c,
						where(g.Stop), w)
				}
			}
			t.Logf("%d changes", n)
		})
	}
}

// portsTB has ports with values of their own, over two levels.
const portsTB = `package pack is
  type ints is array (natural range <>) of integer;
  function add (v : ints) return integer;
  subtype total is add integer;
end package pack;
package body pack is
  function add (v : ints) return integer is
    variable s : integer := 0;
  begin
    for i in v'range loop
      s := s + v(i);
    end loop;
    return s;
  end function add;
end package body pack;

use work.pack.all;
entity leaf is
  port (o : out total := 3; io : inout total := 4);
end entity leaf;
architecture a of leaf is
begin
  one : process
  begin
    for i in 1 to 5 loop
      wait for 2 ns;
      o <= i;
      io <= io mod 7;
    end loop;
    wait;
  end process one;
  two : process (o)
  begin
    o <= o / 2;
  end process two;
end architecture a;

use work.pack.all;
entity mid is
  port (o : out total; io : inout total);
end entity mid;
architecture a of mid is
begin
  u : entity work.leaf port map (o, io);
  v : entity work.leaf port map (o, open);
  io <= o after 1 ns;
end architecture a;

use work.pack.all;
entity tb is
end entity tb;
architecture sim of tb is
  signal o, io : total := 100;
begin
  u : entity work.mid port map (o, io);
  stim : process
  begin
    wait for 3 ns;
    o <= 7;
    wait for 3 ns;
    io <= 1;
    o <= 0;
    wait;
  end process stim;
end architecture sim;
`

const condTB = `library ieee;
use ieee.std_logic_1164.all;

entity tb is
end entity tb;

architecture sim of tb is
  type state_t is (idle, run, done);
  type ints_t is array (0 to 2) of integer;
  signal q  : std_logic_vector(3 downto 0) := "0000";
  signal b  : std_logic := 'U'; signal z : std_logic_vector(1 to 0);
  signal n  : integer := 0;
  signal st : state_t := idle;
  signal ok : boolean := false;
  signal t  : time := 0 ns;
  signal r  : real := 0.0;
  signal v  : ints_t := (0, 0, 0);
begin
  process
  begin
    wait for 1 ns;
    q <= "0101"; n <= -3; b <= '1';
    wait for 1 ns;
    q <= "1X01"; st <= run; t <= 10 ns; v <= (1, 2, 3);
    wait for 1 ns;
    q <= "1001"; ok <= true; r <= 1.5; b <= '0';
    wait for 1 ns;
    st <= done; q(3) <= '0';
    wait for 1 ns;
    assert q = "1111" report "q is not all ones" severity warning;
    b <= '1', '0' after 1 ns;
    wait for 5 ns;
    b <= '1';
    wait for 0 ns;
    b <= '0';
    wait;
  end process;
end architecture sim;
`

// stopsAt continues s to the end and returns the times it stops at, in
// ns.
func stopsAt(t *testing.T, s *simdbg.Session, reason string) string {
	t.Helper()
	var out []string
	for {
		r := s.Move(simdbg.Continue)
		if r.Ended {
			return strings.Join(out, " ")
		}
		if r.Reason != reason {
			t.Fatalf("stopped for %s, want %s", r.Reason, reason)
		}
		out = append(out, strconv.FormatUint(uint64(r.Stop.Time)/1e6,
			10))
	}
}

// TestConditions pins the condition language: where each data
// breakpoint stops, and the errors.
func TestConditions(t *testing.T) {
	o := inline(t, condTB, "tb")
	for _, c := range []struct{ signal, cond, want string }{
		{"q", "", "1 2 3 4"},
		{"q(3)", "", "2 4"},
		{"tb.q(0)", "", "1"},
		{"q", `= "1001"`, "3"},
		{"q", "= 5", "1"},
		{"q", "/= 5", "2 3 4"},
		{"q", "> 5", "3"},
		{"q", `= x"9"`, "3"},
		{"q", "is_x(q)", "2"},
		{"q", `has(q, "UX")`, "2"},
		{"q", "= 9 and ok", "3"},
		{"b", "= '1'", "1 5 10"},
		{"n", "< 0", "1"},
		{"st", "= RUN", "2"},
		{"t", "= 10 ns", "2"},
		{"r", "> 1.25", "3"},
		{"v", "", "2"},
		{"v(1)", "= 2", "2"},
		{"", "q > 3", "1 3"},
		{"", "st = run", "2"},
		{"", "not (st = idle)", "2"},
		{"", "st = done or n = -3 and q = 5", "1 4"},
		{"", "q = 5 or st = run", "1"},
		{"", "b'event and b = '0'", "3 6 10"},
		{"", "ok", "3"},
		{"", "is_x(b)", ""},
		{"q", "is_x(z)", ""},
	} {
		s := simdbg.Start(o)
		w, err := s.NewWatch(1, c.signal, c.cond, nil)
		if err != nil {
			t.Errorf("%s %s: %v", c.signal, c.cond, err)
			continue
		}
		s.SetWatches([]*simdbg.Watch{w})
		if got := stopsAt(t, s, simdbg.ReasonData); got != c.want {
			t.Errorf("%s: stops at %s ns, want %s", w, got, c.want)
		}
	}
	s := simdbg.Start(o)
	for _, c := range []struct{ signal, cond, want string }{
		{"nope", "", "no signal nope"},
		{"q(4)", "", "no element (4)"},
		{"b(0)", "", "no element (0)"},
		{"q", `= "101"`, "want 4 elements"},
		{"q", `= "1012"`, "want elements of its type"},
		{"b", "= 1", "quoted"},
		{"n", "= 'x'", "want an integer"},
		{"st", "= stop", "idle, run, done"},
		{"t", "= 10 parsecs", "with a unit"},
		{"v", "> 3", "want a string"},
		{"v", "< v", "only = and /="},
		{"q", "=", "unexpected end"},
		{"", "", "want a signal or a condition"},
		{"", "q", "no boolean"},
		{"", "'1' = '1'", "needs a signal"},
		{"", "foo = bar", "no signal foo"},
		{"", "q(4) = '1'", "no element (4)"},
		{"", "(ok", `want ")"`},
		{"", "ok ok", "unexpected ok"},
		{"", "q = n", "different types"},
		{"", "ok ; ok", "unexpected"},
		{"", `q = "01`, "unterminated"},
		{"", "is_x(n)", "want a std_logic"},
		{"", strings.Repeat("(", 5000), "too long"},
	} {
		_, err := s.NewWatch(1, c.signal, c.cond, nil)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q %q: error %v, want %q", c.signal, c.cond, err,
				c.want)
		}
	}
}

// FuzzCondition: no condition panics, whether it parses or not, nor
// its evaluation in every cycle.
func FuzzCondition(f *testing.F) {
	for _, s := range []string{"q = 5", "= '1'", `has(q, "X") or ok`,
		"not (b = '0') and st = run", `q = x"_"`, "- 3 < n", "q(", "''",
		`\a b\ = 1`, `x""`, "'event", "n = -", "q(-1) = '1'"} {
		f.Add("q", s)
		f.Add("", s)
	}
	cfg := inline(f, condTB, "tb")
	s := simdbg.Start(cfg)
	s.Last()
	f.Fuzz(func(_ *testing.T, signal, cond string) {
		w, err := s.NewWatch(1, signal, cond, nil)
		if err != nil {
			return
		}
		s.Last()
		s.SetWatches([]*simdbg.Watch{w})
		for range 20 {
			if s.Move(simdbg.ReverseContinue).Reason ==
				simdbg.ReasonEntry {
				return
			}
		}
	})
}

// TestAlarms: an assertion stops at the assert statement, where its
// process's variables can be read, forwards and backwards; a report
// below the severity does not; a glitch stops at the end of its time
// step.
func TestAlarms(t *testing.T) {
	s := simdbg.Start(inline(t, condTB, "tb"))
	s.SetAlarms(simdbg.Alarms{Severity: trace.Warning})
	r := s.Move(simdbg.Continue)
	if r.Reason != simdbg.ReasonException || r.Stop.Boundary ||
		r.Text != "warning: q is not all ones" ||
		r.Stop.Time != 5_000_000 || r.Stop.Src.Line != 30 {
		t.Fatalf("assert: %+v at %s %+v", r, where(r.Stop), r.Stop.Src)
	}
	at := where(r.Stop)
	if r = s.Move(simdbg.Continue); !r.Ended {
		t.Fatalf("after the assert: %+v", r)
	}
	if r = s.Move(simdbg.ReverseContinue); where(r.Stop) != at ||
		r.Reason != simdbg.ReasonException {
		t.Fatalf("back at %s, want %s", where(r.Stop), at)
	}
	s.SetAlarms(simdbg.Alarms{Severity: trace.Error, Glitch: true})
	r = s.Move(simdbg.Continue)
	if r.Stop == nil || !r.Stop.Boundary || r.Stop.Time != 10_000_000 ||
		r.Stop.Delta != 2 || !strings.Contains(r.Text, "tb.b") {
		t.Fatalf("glitch: %+v at %s", r, where(r.Stop))
	}
	at = where(r.Stop)
	s.Move(simdbg.Continue)
	if r = s.Move(simdbg.ReverseContinue); where(r.Stop) != at {
		t.Fatalf("back at %s, want %s", where(r.Stop), at)
	}
}

// TestRaceAlarm: the race alarm stops race_order where the traces of
// two seeds first differ, and stops nowhere in a race-free design.
func TestRaceAlarm(t *testing.T) {
	o, ok := options(t, design(t, "race_order"), 1)
	if !ok {
		t.Fatal("race_order does not simulate")
	}
	s := simdbg.Start(o)
	s.SetAlarms(simdbg.Alarms{Race: true})
	r := s.Move(simdbg.Continue)
	if r.Stop == nil || r.Reason != simdbg.ReasonException ||
		!strings.Contains(r.Text, "race") {
		t.Fatalf("race: %+v", r)
	}
	a, b := simrun.Run(o), o
	b.Seed = 0
	c := simrun.Run(b)
	n := 0
	for a.Trace.Changes[n].Value.Equal(c.Trace.Changes[n].Value) &&
		a.Trace.Changes[n].Signal == c.Trace.Changes[n].Signal &&
		a.Trace.Changes[n].Time == c.Trace.Changes[n].Time &&
		a.Trace.Changes[n].Process == c.Trace.Changes[n].Process {
		n++
	}
	if at := min(a.Trace.Changes[n].Time,
		c.Trace.Changes[n].Time); r.Stop.Time > at {
		t.Errorf("stopped at %d, the traces differ at %d", r.Stop.Time,
			at)
	}
	if o, ok = options(t, design(t, "wait_forms"), 1); !ok {
		t.Fatal("wait_forms does not simulate")
	}
	s = simdbg.Start(o)
	s.SetAlarms(simdbg.Alarms{Race: true})
	if r := s.Move(simdbg.Continue); !r.Ended {
		t.Fatalf("a race in wait_forms: %+v", r)
	}
}

// TestForkSession: a session of a fork (simrun.Options.Forces) steps
// back over the force like over any change, with the states a run
// forward has, and what the force set has no process as its cause.
func TestForkSession(t *testing.T) {
	o := inline(t, condTB, "tb")
	s := simdbg.Start(o)
	if s.GotoTime(2_000_000, 0).Stop == nil {
		t.Fatal("no stop")
	}
	f, err := s.Force("q", `x"3"`, nil)
	if err != nil || f.Value != "0011" || f.At != 2_000_000 ||
		f.Delta != 0 || f.Signal != "tb.q" {
		t.Fatalf("force %+v, %v", f, err)
	}
	o.Forces = []simrun.Force{f}
	s = simdbg.Start(o)
	w, err := s.NewWatch(1, "q", "= 3", nil)
	if err != nil {
		t.Fatal(err)
	}
	s.SetWatches([]*simdbg.Watch{w})
	r := s.Move(simdbg.Continue)
	if r.Stop == nil || r.Stop.Time != 2_000_000 || r.Stop.Delta != 1 {
		t.Fatalf("the force: %s", where(r.Stop))
	}
	q, _ := s.Signal("q", nil)
	if c, ok := s.Cone(q, 2); !ok || c.Process != -1 || c.Initial ||
		c.Before != `"0101"` {
		t.Fatalf("cause %+v", c)
	}
	for walk := range uint64(4) {
		travel(t, o, walk+1, &env.SplitMix64{State: walk}, 1<<18)
	}
}
