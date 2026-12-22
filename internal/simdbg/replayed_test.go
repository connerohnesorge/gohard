package simdbg_test

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/replay"
	"github.com/connerohnesorge/gohard/v2/internal/simdbg"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
	"github.com/connerohnesorge/gohard/v2/internal/trace/tracemap"
)

const cnt = `library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
entity cnt is
  port (clk, rst, en : in std_logic;
        d : in std_logic_vector(1 downto 0);
        q : out unsigned(3 downto 0));
end entity;
architecture rtl of cnt is
  signal r : unsigned(3 downto 0);
  signal seen : std_logic_vector(1 downto 0);
begin
  process (clk, rst) begin
    if rst = '1' then
      r <= "0000";
    elsif rising_edge(clk) then
      if en = '1' then
        r <= r + 1;
      end if;
      seen <= d;
    end if;
  end process;
  q <= r;
end architecture;
`

const logicTypes = `type std_logic logic
type std_logic_vector array std_logic
`

// eventTrace is an event-time trace of 200 clocks with random inputs,
// longer than a few checkpoints.
func eventTrace(rng *env.SplitMix64) string {
	var b strings.Builder
	b.WriteString("gohard-trace 1\ntestbench cnt\nend 2000\n" +
		logicTypes + `signal cnt.clk std_logic in
signal cnt.d std_logic_vector in 1 downto 0
signal cnt.en std_logic in
signal cnt.rst std_logic in
0 0 cnt.clk 0 -
0 0 cnt.d 01 -
0 0 cnt.en 1 -
0 0 cnt.rst 1 -
2 0 cnt.rst 0 -
`)
	en := 1
	for i := 1; i < 400; i++ {
		fmt.Fprintf(&b, "%d 0 cnt.clk %d -\n", 5*i, i%2)
		if env.Intn(rng, 3) == 0 {
			en = 1 - en
			fmt.Fprintf(&b, "%d 1 cnt.en %d -\n", 5*i, en)
		}
	}
	return b.String()
}

// sampled has a value for r, which the design drives only from the first
// edge on (Override.UntilDriven), and an input that is not observed.
const sampled = `gohard-trace 2
testbench cnt
end 60
source hardware
input capture a.cap ` +
	"0000000000000000000000000000000000000000000000000000000000000000" +
	`
stream 0 cnt.clk 10 0
` + logicTypes + `signal cnt.d std_logic_vector in 1 downto 0
signal cnt.en std_logic in
signal cnt.r std_logic_vector signal 3 downto 0
signal cnt.rst std_logic in
0 0 cnt.d 01 -
0 0 cnt.en 1 -
0 0 cnt.r 0011 -
0 0 cnt.rst 0 -
10 0 cnt.d 1X -
20 0 cnt.en 0 -
30 0 cnt.d 10 -
40 0 cnt.en 1 -
`

func replayed(t *testing.T, text, mp string) simrun.Options {
	t.Helper()
	r, err := trace.NewReader([]byte(text), nil)
	if err != nil {
		t.Fatal(err)
	}
	o := inline(t, cnt, "cnt")
	o.Replay = &replay.Source{Trace: r, Name: "in.trace",
		Gaps: replay.Hold}
	if mp != "" {
		if o.Replay.Map, err = tracemap.Parse([]byte(mp)); err != nil {
			t.Fatal(err)
		}
	}
	return o
}

// TestReplayedRun: a run driven from a recorded trace (#100) steps back
// to the states it had, keeps its trace, names the replay as what drove
// its inputs, forks, and can be opened after it ended.
func TestReplayedRun(t *testing.T) {
	for name, o := range map[string]simrun.Options{
		"event": replayed(t, eventTrace(&env.SplitMix64{State: 3}), ""),
		"sampled": replayed(t, sampled, "gohard-map 1\n"+
			"init cnt.r cnt.r\n"),
	} {
		t.Run(name, func(t *testing.T) {
			plain := simrun.Run(o)
			if plain.Trace == nil {
				t.Fatal(plain.Diagnostics)
			}
			for walk := range uint64(6) {
				travel(t, o, walk+1, &env.SplitMix64{State: walk}, 1<<15)
			}
			s := simdbg.Start(o)
			en, err := s.Signal("cnt.en", nil)
			if err != nil {
				t.Fatal(err)
			}
			if s.Last().Stop == nil {
				t.Fatal("no end")
			}
			if c, ok := s.Why(en); !ok || !c.Modeled || c.Initial {
				t.Errorf("cause of an input: %+v", c)
			}
			s.Move(simdbg.ReverseContinue)
			s.Move(simdbg.Continue)
			out, ok := s.Outcome()
			if !ok || !bytes.Equal(trace.Encode(out.Trace),
				trace.Encode(plain.Trace)) {
				t.Error("debugging the replay changed its trace")
			}
			p := open(t, plain.Trace, func() (*simdbg.Session, error) {
				return simdbg.Start(o), nil
			})
			p.Last()
			if p.Move(simdbg.StepBack); p.Live() == nil {
				t.Errorf("a step into code: %v", p.LiveErr())
			}

			// An override gives way to a force.
			f := o
			f.Forces = []simrun.Force{{At: 25, Signal: "cnt.en",
				Value: "0"}}
			fork := simrun.Run(f)
			i, _ := fork.Trace.Lookup("cnt.en")
			for _, c := range fork.Trace.Changes {
				if c.Signal == i && c.Time > 25 {
					t.Errorf("forced en changes at %d", c.Time)
				}
			}
			travel(t, f, 9, &env.SplitMix64{State: 9}, 1<<15)
		})
	}
}

// TestPostMortemCut: a step into code refuses a trace that is cut short
// or has lost anything, also when the stop is before what is missing.
func TestPostMortemCut(t *testing.T) {
	o := inline(t, condTB, "tb")
	full := simrun.Run(o).Trace
	n := len(full.Changes)
	for _, c := range []struct {
		name, want string
		edit       func(*trace.Trace)
	}{
		{"whole", "", func(*trace.Trace) {}},
		{"cut", "cut short", func(x *trace.Trace) {
			x.Changes = x.Changes[:n/2]
			x.Header.End = x.Changes[n/2-1].Time
			x.Events = slices.DeleteFunc(x.Events, func(
				e trace.Event,
			) bool {
				return e.Time > x.Header.End
			})
		}},
		{"tail lost", "cut short", func(x *trace.Trace) {
			x.Changes = x.Changes[:n/2]
			x.Events = nil
		}},
		{"change lost", "differs", func(x *trace.Trace) {
			x.Changes = slices.Delete(x.Changes, n/2, n/2+1)
		}},
		{"report lost", "a report", func(x *trace.Trace) {
			x.Events = x.Events[1:]
		}},
	} {
		x := *full
		x.Changes = slices.Clone(full.Changes)
		x.Events = slices.Clone(full.Events)
		c.edit(&x)
		p := open(t, &x, func() (*simdbg.Session, error) {
			return simdbg.Start(o), nil
		})
		p.Entry()
		p.Move(simdbg.Next)
		if c.want == "" {
			if p.Live() == nil {
				t.Errorf("%s: %v", c.name, p.LiveErr())
			}
			continue
		}
		if p.Live() != nil || p.LiveErr() == nil ||
			!strings.Contains(p.LiveErr().Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, p.LiveErr(), c.want)
		}
	}
}
