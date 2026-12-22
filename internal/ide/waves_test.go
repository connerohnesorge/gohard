package ide

import (
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/server"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// wavesOf runs tb on the project p.
func wavesOf(t *testing.T, p project, tb string) *server.Waves {
	t.Helper()
	a := New(Options{ToolVersion: "test"})
	res, _ := run(a.Simulate(snapshotOf(t, p, nil), tb, 0))
	if !res.Ran || res.Waves == nil {
		t.Fatalf("%s gave no waves: %+v", tb, res.Report)
	}
	return res.Waves
}

const wavesSrc = `library ieee;
use ieee.std_logic_1164.all;
entity cell is
  port (clk, d : in std_logic; q : out std_logic);
end;
architecture rtl of cell is
  signal r : std_logic := '0';
begin
  reg: process (clk)
  begin
    if rising_edge(clk) then
      r <= d;
    end if;
  end process;
  q <= not r;
end;
library ieee;
use ieee.std_logic_1164.all;
entity tb is end;
architecture sim of tb is
  type pair is record
    x, y : std_logic;
  end record;
  signal clk, a, b : std_logic := '0';
  signal p : pair := ('0', '0');
  signal v : std_logic_vector(1 downto 0) := "00";
begin
  u0: entity work.cell port map (clk => clk, d => a, q => b);
  u1: entity work.cell port map (clk => clk, d => p.y, q => v(1));
  p.x <= b and v(0);
  stim: process
  begin
    a <= '1';
    p.y <= '1' when v'delayed(1 ns) = "10" else '0';
    wait for 1 ns;
    clk <= '1';
    wait;
  end process;
end;
`

func TestWaves(t *testing.T) {
	w := wavesOf(t, project{"tb.vhd": []byte(wavesSrc)}, "tb")
	for _, c := range []struct{ sig, drivers, loads string }{
		// Through the ports: b is driven inside u0.
		{"tb.b", "tb.u0.q tb.u0.r", "tb.p.x"},
		{"tb.u0.q", "tb.u0.r", "tb.b tb.p.x"},
		{"tb.u0.r", "tb.u0.clk tb.u0.d", "tb.u0.q"},
		{"tb.a", "tb.v", "tb.u0.d tb.u0.r"},
		// One process reads clk in each instance.
		{"tb.clk", "tb.v", "tb.u0.clk tb.u0.r tb.u1.clk tb.u1.r"},
		// The fields of a record are signals of their own.
		{"tb.p.x", "tb.b tb.v", ""},
		{"tb.p.y", "tb.v", "tb.u1.d tb.u1.r"},
		{"tb.u1.d", "tb.p.y tb.v", "tb.u1.r"},
		// Element 1 is driven in u1, element 0 by nobody.
		{"tb.v", "tb.u1.q tb.u1.r", "tb.a tb.clk tb.p.x tb.p.y"},
	} {
		i, ok := w.Find(c.sig)
		if !ok {
			t.Errorf("%s is not recorded", c.sig)
			continue
		}
		if got := strings.Join(w.DriversOf(i), " "); got != c.drivers {
			t.Errorf("drivers of %s: %q, want %q", c.sig, got, c.drivers)
		}
		if got := strings.Join(w.LoadsOf(i), " "); got != c.loads {
			t.Errorf("loads of %s: %q, want %q", c.sig, got, c.loads)
		}
	}
	at := func(s string) server.Span {
		i := strings.Index(wavesSrc, s)
		return server.Span{Start: i, End: i}
	}
	uri := w.Signals[0].URI
	for s, want := range map[string]string{
		"r : std_logic": "tb.u0.r tb.u1.r", "p : pair": "tb.p.x tb.p.y",
		"entity tb": ""} {
		var got []string
		for _, i := range w.Declared(uri, at(s)) {
			got = append(got, w.Signals[i].Path)
		}
		if strings.Join(got, " ") != want {
			t.Errorf("declared at %q: %q, want %q", s, got, want)
		}
	}
	if _, ok := w.Find("TB.U0.R"); !ok {
		t.Error("the case of a path matters")
	}
	if _, ok := w.Find("tb.none"); ok {
		t.Error("found a signal that is not there")
	}
}

// TestWavesCorpus: on every corpus test bench the waves are those of the
// trace, and the connectivity agrees with what the run did: a process
// that changed a signal is among its drivers, and Drivers and Drives,
// Loads and Reads are each other's inverse on a process's own names.
func TestWavesCorpus(t *testing.T) {
	if simrun.DefaultCode == nil {
		t.Skip("needs the sequential interpreter")
	}
	changes := 0
	for name, p := range corpus(t) {
		a := New(Options{ToolVersion: "test"})
		snap := snapshotOf(t, p, nil)
		bs, _ := run(a.Testbenches(snap))
		for _, b := range bs {
			res, _ := run(a.Simulate(snap, b.Name, 0))
			if res.Trace == nil {
				continue
			}
			w := res.Waves
			r, err := trace.NewReader(res.Trace.Data,
				func(h string) ([]byte, error) {
					for _, o := range res.Trace.Objects {
						if o.Hash == h {
							return o.Data, nil
						}
					}
					return nil, nil
				})
			if err != nil {
				t.Fatal(err)
			}
			d := r.Decls()
			if len(w.Signals) != len(d.Signals) {
				t.Fatalf("%s: %d waves of %d signals", name,
					len(w.Signals), len(d.Signals))
			}
			for i, s := range w.Signals {
				if s.Path != d.Signals[i].Path {
					t.Fatalf("%s: wave %d is %s, not %s", name, i,
						s.Path, d.Signals[i].Path)
				}
			}
			for pi, q := range w.Processes {
				for _, s := range q.Drives {
					if !slices.Contains(w.Signals[s].Drivers, pi) {
						t.Errorf("%s: %s drives %s, but is no driver",
							name, q.Path, w.Signals[s].Path)
					}
				}
				for _, s := range q.Reads {
					if !slices.Contains(w.Signals[s].Loads, pi) {
						t.Errorf("%s: %s reads %s, but is no load",
							name, q.Path, w.Signals[s].Path)
					}
				}
			}
			missing := map[string]bool{}
			for e, err := range r.Entries() {
				if err != nil {
					t.Fatal(err)
				}
				if e.IsEvent || e.Change.Process == 0 {
					continue
				}
				changes++
				by := d.Processes[e.Change.Process-1].Path
				s := w.Signals[e.Change.Signal]
				if !slices.Contains(w.ProcessNames(s.Drivers), by) {
					missing[by+" changes "+s.Path] = true
				}
			}
			for m := range missing {
				t.Errorf("%s: %s, but is no driver of it", name, m)
			}
		}
	}
	if changes == 0 {
		t.Fatal("no corpus trace has a change")
	}
	t.Logf("%d changes", changes)
}
