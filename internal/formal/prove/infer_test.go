package prove_test

import (
	"flag"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/formal/model"
	"github.com/connerohnesorge/gohard/v3/internal/formal/prove"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/infer"
)

var inferred = flag.Int("prove.infer", 16,
	"random designs of TestInferred")

// shapes is a design with what package infer rewrites: state machines
// with an encoding, one of them in a record, a memory and a ROM behind
// a registered address, and a multiply-accumulate.
const shapes = `library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
entity top is
  port (clk, rst, a, b, c : in std_logic;
    v : in unsigned(2 downto 0); q : out unsigned(7 downto 0));
end;
architecture rtl of top is
  type state is (idle, one, two, three, never);
  type rec is record st : state; n : unsigned(1 downto 0); end record;
  type rom_t is array (0 to 7) of unsigned(31 downto 0);
  type ram_t is array (0 to 7) of unsigned(3 downto 0);
  constant table : rom_t := (x"31415926", x"53589793", x"23846264",
    x"33832795", x"02884197", x"16939937", x"51058209", x"74944592");
  signal ram : ram_t := (others => x"0");
  signal s : state%[1]s;
  signal r : rec%[2]s;
  signal ra, wa : unsigned(2 downto 0) := "010";
  signal rom, word : unsigned(31 downto 0);
  signal n : unsigned(2 downto 0) := "000";
  signal acc : unsigned(5 downto 0) := "000000";
  attribute fsm_encoding : string;
  attribute fsm_encoding of s : signal is "%[3]s";
  attribute fsm_encoding of r : signal is "%[4]s";
  default clock is rising_edge(clk);
begin
  rom <= table(to_integer(ra));
  word <= resize(ram(to_integer(wa)), 32);
  q <= resize(n, 8) + resize(acc, 8) + word(3 downto 0) + rom(7 downto 0);
  process (clk) begin
    if rising_edge(clk) then
      ra <= v; wa <= v;
      if a = '1' then ram(to_integer(v)) <= resize(n, 4); end if;
      if %[5]s then
        n <= "000"; s <= idle; r <= (one, "00"); acc <= "000000";
      else
        acc <= acc + v * n;
        case s is
          when idle => if a = '1' then s <= one; end if;
          when one => s <= two;
          when two => if b = '1' then s <= %[6]s; end if;
          when others => s <= idle;
        end case;
        case r.st is
          when one => r.st <= two; r.n <= v(1 downto 0);
          when two => if c = '1' then r.st <= %[7]s; end if;
          when others => r.st <= one;
        end case;
        if n /= 5 then n <= n + 1; end if;
      end if;
    end if;
  end process;
`

func shaped(seed uint64) string {
	r := &random{env.SplitMix64{State: seed}}
	code := func() string { return r.pick("one-hot", "binary", "auto") }
	src := fmt.Sprintf(shapes, r.pick("", " := idle", " := two"),
		r.pick("", ` := (two, "01")`), code(), code(),
		r.pick("rst = '1'", "rst = '1'", "false"),
		r.pick("three", "idle"), r.pick("three", "idle"))
	cond := func() string {
		return r.pick("a = '1'", "b = '1'", "n = 3", "s = one", "s /= two",
			"s /= never", "s = three", "r.st = two", "r.st /= three",
			"r.st /= idle", "r.n = 1", "acc < 30", "word < 6",
			"rose(a)", "stable(s)", "prev(s) = one")
	}
	for i := range 6 {
		src += fmt.Sprintf("  p%d : %s;\n", i, fmt.Sprintf(r.pick(
			"assert always ((%s) -> next (%s))",
			"assert always (%[1]s)",
			"assert always ((%s) -> eventually! (%s))",
			"assert always ((%s) -> next! (%s)) abort rst",
			"assert never {%s; %s}",
			"cover {%s; %s}",
		), cond(), cond()))
	}
	return src + "  rom0 : assert always rom(3 downto 0) /= x\"" +
		r.pick("f", "0", "7") + "\";\nend;\n"
}

// rewritten returns the design with the shapes that synthesis builds.
// The design with properties has only notes about them.
func rewritten(t testing.TB, d *rtl.Design) *rtl.Design {
	t.Helper()
	c, err := rtl.Decode(rtl.Encode(d))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range c.Modules {
		m.Notes = slices.DeleteFunc(m.Notes, func(n rtl.Note) bool {
			return n.Kind == infer.NoteFSM // or it keeps the old one
		})
	}
	infer.Run(c, infer.Options{})
	if err := rtl.Validate(c); err != nil {
		t.Fatal(err)
	}
	return c
}

// TestInferred: a design has the same verdicts, in the same step, with
// the hardware that package infer finds in it as without.
func TestInferred(t *testing.T) {
	sources := map[string]*design{}
	for _, c := range []string{"psl_simple", "psl_halt", "psl_vunit",
		"md_resolve"} {
		sources[c] = read(t, c, corpus(t, c)...)
	}
	for i := range *inferred {
		sources[fmt.Sprint("seed ", i)] = read(t, "top",
			text(shaped(uint64(i))))
	}
	count, kinds := map[prove.Status]int{}, map[string]int{}
	for name, x := range sources {
		hard := rewritten(t, x.d)
		for _, m := range hard.Modules {
			for i := range m.Cells {
				if c := &m.Cells[i]; c.Mem != nil {
					for _, p := range c.Mem.Reads {
						if len(p.Clock) > 0 {
							kinds["read"]++
						}
					}
				} else if c.Kind == rtl.Macc {
					kinds["macc"]++
				}
			}
			for _, n := range m.Notes {
				if v, ok := n.Attr("was"); ok && v != "" {
					kinds["code"]++
				}
			}
		}
		for _, keep := range []bool{false, true} {
			o := prove.Options{Budget: 20_000_000, Depth: 12,
				Model: model.Options{KeepInit: keep}}
			was, err := prove.Run(x.d, o)
			if err != nil {
				t.Fatal(name, err)
			}
			now, err := prove.Run(hard, o)
			if err != nil {
				t.Fatal(name, err)
			}
			if len(was.Props) != len(now.Props) {
				t.Fatalf("%s: %d properties and %d", name,
					len(was.Props), len(now.Props))
			}
			by := map[string]prove.Property{} // an encoded design is sorted
			for _, q := range now.Props {
				by[q.Name] = q
			}
			for _, p := range was.Props {
				q := by[p.Name]
				count[p.Status]++
				// The port of a ROM starts with any value, and the word
				// at any address is one of its words.
				if q.Name == "rom0" && !keep &&
					q.Status == prove.Refuted {
					continue
				}
				if p.Status == prove.Unknown || q.Status == prove.Unknown {
					// Both searches of an assertion have the budget: the
					// one for a step, and the one for a run without end.
					switch why := p.Reason + q.Reason; {
					case why == "the search ended",
						strings.HasSuffix(why, "whether what it waits for "+
							"always comes is not known"):
						continue
					}
				}
				same := p.Name == q.Name && p.Status == q.Status
				if p.Trace != nil && q.Trace != nil && p.Loop < 0 {
					same = same && p.Trace.Steps() == q.Trace.Steps()
				}
				if !same {
					t.Errorf("%s: keep %v: %s is %v (%s), and with the "+
						"shapes %v\n%s", name, keep, p.Name, p.Status,
						statuses(was), statuses(now), text0(x))
				}
			}
		}
	}
	t.Log(count, kinds)
	if *inferred >= 16 && (count[prove.Proved] < 30 ||
		count[prove.Refuted] < 30 || kinds["read"] < 10 ||
		kinds["macc"] < 10 || kinds["code"] < 20) {
		t.Error("too little was compared")
	}
}
