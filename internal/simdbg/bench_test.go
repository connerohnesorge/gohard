package simdbg_test

import (
	"fmt"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/simdbg"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
)

// stepsBack measures n single steps back, by random granularities from
// random cycles of each session, and reports the median and the 95th percentile.
func stepsBack(b *testing.B, ss []*simdbg.Session, n int) {
	b.Helper()
	rng := &env.SplitMix64{State: 1}
	var took []time.Duration
	for b.Loop() {
		for _, s := range ss {
			s.Last()
			last := s.Cycles()
			for range n {
				st := s.GotoCycle(1 + int64(env.Intn(rng, int(last))))
				if st == nil {
					b.Fatal("no stop")
				}
				g := granularities[env.Intn(rng, len(granularities))]
				t := time.Now()
				s.Step(simdbg.StepBack, g)
				took = append(took, time.Since(t))
			}
		}
	}
	slices.Sort(took)
	ms := func(q int) float64 {
		return float64(took[(len(took)-1)*q/100]) / 1e6
	}
	b.ReportMetric(ms(50), "p50-ms")
	b.ReportMetric(ms(95), "p95-ms")
	b.ReportMetric(ms(100), "max-ms")
	b.ReportMetric(0, "ns/op")
}

// BenchmarkStepBackCorpus: one step back on the corpus; #74 wants a
// p95 of at most 50 ms.
func BenchmarkStepBackCorpus(b *testing.B) {
	var ss []*simdbg.Session
	for _, d := range designs(b) {
		if o, ok := options(b, d, 0); ok {
			s := simdbg.Start(o)
			if s.Entry().Stop != nil {
				ss = append(ss, s)
			}
		}
	}
	stepsBack(b, ss, 20)
}

// counters is a testbench of n 32-bit counters behind ports.
func counters(n int) string {
	return fmt.Sprintf(`library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity cnt is
  port (clk : in std_logic; q : out unsigned(31 downto 0));
end entity cnt;

architecture rtl of cnt is
  signal r : unsigned(31 downto 0) := (others => '0');
begin
  process (clk)
  begin
    if rising_edge(clk) then
      r <= r + 1;
    end if;
  end process;
  q <= r;
end architecture rtl;

library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity tb is
end entity tb;

architecture sim of tb is
  signal clk : std_logic := '0';
begin
  g : for i in 1 to %d generate
    signal q : unsigned(31 downto 0);
  begin
    u : entity work.cnt port map (clk => clk, q => q);
  end generate g;
  process
  begin
    for i in 1 to 40 loop
      wait for 5 ns;
      clk <= not clk;
    end loop;
    wait;
  end process;
end architecture sim;
`, n)
}

// BenchmarkStepBackCounters: one step back in a design of 1000
// counters, over 4,000 signals; #74 wants at most 3 s.
func BenchmarkStepBackCounters(b *testing.B) {
	s := simdbg.Start(inline(b, counters(1000), "tb"))
	stepsBack(b, []*simdbg.Session{s}, 5)
	b.ReportMetric(float64(len(s.Model().Signals)), "signals")
}

// TestCloneSize: CloneSize, which the checkpoint budget counts with,
// is within a factor of two of the heap a checkpoint holds.
func TestCloneSize(t *testing.T) {
	r := simrun.Start(inline(t, counters(50), "tb"))
	r.Step(30)
	heap := func() uint64 {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	const n = 40
	cps := make([]*simrun.Checkpoint, n)
	before := heap()
	for i := range cps {
		cps[i] = r.Checkpoint()
	}
	real := int64(heap()-before) / n
	size := cps[0].Size()
	t.Logf("a checkpoint counts %d bytes and holds %d", size, real)
	if size > 2*real || real > 2*size {
		t.Errorf("a checkpoint counts %d bytes and holds %d", size, real)
	}
	runtime.KeepAlive(cps)
}
