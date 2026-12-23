package check_test

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/formal/check"
	"github.com/connerohnesorge/gohard/v3/internal/formal/prove"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
	"github.com/connerohnesorge/gohard/v3/internal/techmap"
)

// Each state starts at 1 or at a literal and never changes.
const powerUp = `library ieee;
use ieee.std_logic_1164.all;
entity power is
  port (clk, en, a, rst : in std_logic; i, j : in integer range 0 to 3;
        q : out std_logic);
end entity;
architecture rtl of power is
  type state_t is (idle, run, stop);
  type mem_t is array (0 to 3) of std_logic_vector(1 downto 0);
  signal ff, latch : std_logic := '1';
  signal bare : std_logic;
  signal state : state_t := run;
  signal kind : state_t;
  signal set : std_logic := '1';
  signal mem : mem_t := (others => "11");
  signal word : std_logic_vector(1 downto 0);
begin
  process (clk) begin
    if rising_edge(clk) then
      if en = '1' then
        ff <= '1';
        bare <= '1';
        state <= run;
        kind <= idle;
      end if;
      if a = '1' then
        mem(i) <= "11";
      end if;
    end if;
  end process;
  process (clk, rst) begin
    if rst = '1' then set <= '1';
    elsif rising_edge(clk) then set <= set or a; end if;
  end process;
  process (en, a) begin
    if en = '1' then
      latch <= a or not a;
    end if;
  end process;
  word <= mem(j);
  q <= ff and latch and bare and word(0) and word(1);
  -- psl default clock is rising_edge(clk);
  -- psl p_ff : assert always ff = '1';
  -- psl p_latch : assert always latch = '1';
  -- psl p_bare : assert always bare = '1';
  -- psl p_state : assert always state = run;
  -- psl p_kind : assert always kind = idle;
  -- psl p_set : assert always set = '1';
  -- psl off : assume always rst = '0';
  -- psl p_mem : assert always word = "11";
end architecture;
`

// around has designs with power inside, however deep, and one without.
const around = `library ieee;
use ieee.std_logic_1164.all;
entity lone is port (a : in std_logic; q : out std_logic); end entity;
-- It is not in power, though this says so.
architecture rtl of lone is begin q <= a; end architecture;
library ieee;
use ieee.std_logic_1164.all;
entity mid is port (clk, a : in std_logic; q : out std_logic); end entity;
architecture rtl of mid is
  component power is
    port (clk, en, a, rst : in std_logic; i, j : in integer range 0 to 3;
          q : out std_logic);
  end component;
begin
  never : if false generate
    u : power port map (clk, a, a, a, 0, 0, q);
  end generate;
end architecture;
library ieee;
use ieee.std_logic_1164.all;
entity soc is port (clk, a : in std_logic; q : out std_logic); end entity;
architecture rtl of soc is begin
  u : entity work.mid port map (clk, a, q);
end architecture;
architecture two of soc is begin q <= a; end architecture;
configuration cfg of soc is for rtl end for; end configuration;
`

func powerOptions(t *testing.T, f func(*config.Config)) check.Options {
	t.Helper()
	cfg := config.Defaults()
	cfg.PSL.Comments = true
	f(&cfg)
	text, more := []byte(powerUp), []byte(around)
	return lower(t, sema.Input{Config: cfg, Jobs: env.Sequential{},
		Files: []sema.Source{{Path: "around.vhd", Text: more},
			{Path: "power.vhd", Text: text}}}, "power",
		map[string][]byte{"power.vhd": text, "around.vhd": more})
}

// TestInitialValues: a proof relies on a declared initial value only
// where the configuration says so or the target loads it, and the report
// has the rule.
func TestInitialValues(t *testing.T) {
	ice := config.Target{Name: "ice", Top: "work.Power",
		Part: "ice40-up5k-sg48"}
	board := config.Target{Name: "board", Top: "power",
		Board: "icebreaker"}
	ecp := config.Target{Name: "ecp", Top: "power",
		Part: "LFE5U-25F-6BG256C"}
	xilinx := config.Target{Name: "x", Top: "power", Part: "xc7a35t"}
	bad := config.Target{Name: "bad", Top: "power", Part: "ice40-no"}
	at := func(top string, x config.Target) config.Target {
		x.Top = top
		return x
	}
	const (
		free = ""
		most = "p_ff p_mem p_set p_state"
		all  = "p_ff p_kind p_latch p_mem p_set p_state"
	)
	for _, c := range []struct {
		name, set string
		targets   []config.Target
		proved    string
		rule      string
	}{
		{"no target", "", nil, free, "free (no target is configured)"},
		{"ice40", "", []config.Target{ice}, most,
			"used where they are written, but for latches (iCE40 target ice)"},
		{"boards", "", []config.Target{board, ice}, most,
			"used where they are written, but for latches (iCE40 targets board, ice)"},
		{"ecp5", "", []config.Target{ecp}, free,
			"free (target ecp is not known to load them)"},
		{"another family", "", []config.Target{xilinx}, free,
			"free (target x is not known to load them)"},
		{"no such part", "", []config.Target{bad}, free,
			"free (the part of target bad is not known)"},
		{"one of two", "", []config.Target{ice, ecp}, free,
			"free (target ecp is not known to load them)"},
		{"another design", "", []config.Target{at("lone", ecp), ice},
			most, "used where they are written, but for latches (iCE40 target ice)"},
		{"another design only", "", []config.Target{at("lone", ice)},
			most, "used where they are written, but for latches (iCE40 target ice)"},
		{"no design of either", "", []config.Target{at("lone", ice),
			at("lone", ecp)}, free,
			"free (target ecp is not known to load them)"},
		{"inside another", "", []config.Target{ice, at("soc", ecp)},
			free, "free (target ecp is not known to load them)"},
		{"inside a configuration", "", []config.Target{ice,
			at("work.cfg", ecp)}, free,
			"free (target ecp is not known to load them)"},
		{"inside a component", "", []config.Target{ice, at("mid", bad)},
			free, "free (the part of target bad is not known)"},
		{"inside of which it is not", "", []config.Target{
			at("soc", ice), at("lone", ecp)}, most,
			"used where they are written, but for latches (iCE40 target ice)"},
		{"no such top", "", []config.Target{ice, at("gone", ecp)}, free,
			"free (target ecp is not known to load them)"},
		{"free wins", "free", []config.Target{ice}, free,
			"free (formal.initial_values)"},
		{"declared wins", "declared", []config.Target{ecp}, all,
			"used (formal.initial_values)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := powerOptions(t, func(cfg *config.Config) {
				cfg.Targets = c.targets
				if c.set != "" {
					cfg.Formal.InitialValues = c.set
				}
			})
			r, err := check.Run(o)
			if err != nil {
				t.Fatal(err)
			}
			var proved []string
			for _, n := range []string{"p_bare", "p_ff", "p_kind",
				"p_latch", "p_mem", "p_set", "p_state"} {
				for _, f := range r.Findings {
					if f.Name != n {
						continue
					}
					switch f.Status {
					case prove.Proved:
						proved = append(proved, n)
					case prove.Refuted:
						// No trace has the contents of a memory.
						if m := f.Diagnostic.Message; !f.Confirmed &&
							(n != "p_mem" || !strings.Contains(m,
								"cannot set the first value of mem(0)")) {
							t.Errorf("%s: no simulation shows it: %s", n, m)
						}
					default:
						t.Errorf("%s is %s", n, f.Status)
					}
				}
			}
			if len(r.Findings) != 7 {
				t.Errorf("%d findings", len(r.Findings))
			}
			if got := strings.Join(proved, " "); got != c.proved {
				t.Errorf("proved %q, not %q", got, c.proved)
			}
			if r.Initial != c.rule {
				t.Errorf("rule %q, not %q", r.Initial, c.rule)
			}
		})
	}
}

// TestInitialValuesOfMapper: what an iCE40 proof leaves free is what
// the mapper reports as lost.
func TestInitialValuesOfMapper(t *testing.T) {
	o := powerOptions(t, func(*config.Config) {})
	_, r, err := techmap.Map(o.D, techmap.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.InitLost) != 1 || r.InitLost[0].Name != "latch" {
		t.Errorf("lost: %v", r.InitLost)
	}
}
