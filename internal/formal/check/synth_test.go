package check_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/formal/check"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/synth"
)

const head = `library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
entity top is
  generic (w : natural := 4);
  port (
    clk, rst, a, b, c : in std_logic;
    d                 : in unsigned(3 downto 0);
    v                 : in std_logic_vector(5 downto 0);
    x, y              : out std_logic;
    q                 : out unsigned(3 downto 0)
  );
end entity;
architecture rtl of top is
`

// ram is a memory that a clock writes.
const ram = `type m_t is array (0 to 15) of unsigned(3 downto 0);
signal m : m_t; begin process (clk) begin if rising_edge(clk) then
m(to_integer(d)) <= not d; end if; end process;
`

// part is a unit below with a port of a narrow subtype.
const part = `library ieee; use ieee.numeric_std.all;
entity part is port (n : in natural range 0 to 7;
	q : out unsigned(3 downto 0)); end entity;
architecture rtl of part is begin q <= to_unsigned(n, 4);
end architecture;
` + below

// below ends the units before the top in a body.
const below = "-- top\n"

// stored has a register s without a reset that goes to bit 0 of the
// words of a memory.
func stored(rest string) string {
	return `type m_t is array (0 to 15) of unsigned(3 downto 0);
		signal m : m_t; signal s : std_logic := '0';
		signal n : unsigned(3 downto 0); begin x <= n(0);
		process (clk) begin if rising_edge(clk) then s <= s xor a;
		if c = '1' then m(to_integer(d)) <= d(3 downto 1) & s; end if;
		end if; end process; ` +
		clocked(`n <= "0000";`, "n <= n + 1;") + rest
}

// clocked is a process with a synchronous reset.
func clocked(reset, rest string) string {
	return "process (clk) begin if rising_edge(clk) then if rst = '1' then " +
		reset + " else " + rest + " end if; end if; end process;\n"
}

// decided returns the findings of synthesis about the architecture body
// with what the proofs say: the codes in short, and the messages.
func decided(t *testing.T, body string, budget int64) string {
	t.Helper()
	return decidedBy(t, body, budget, false)
}

func decidedBy(t *testing.T, body string, budget int64, lenient bool,
) string {
	t.Helper()
	cfg := config.Defaults()
	cfg.Lenient = lenient
	units, top, ok := strings.Cut(body, below)
	if !ok {
		units, top = "", body
	}
	text := []byte(units + head + top + "\nend architecture;\n")
	res := sema.Analyze(sema.Input{Config: cfg, Jobs: env.Sequential{},
		Files: []sema.Source{{Path: "top.vhd", Text: text}}})
	for _, x := range res.Diagnostics {
		if x.Severity == diag.Error {
			t.Fatalf("%d:%d: %s", x.Line, x.Col, x.Message)
		}
	}
	d, ds := synth.Elaborate(res, synth.Options{Top: "top",
		Properties: true, Checks: true})
	if d == nil {
		t.Fatal(ds)
	}
	r, err := check.Run(check.Options{D: d, Top: "top", Config: cfg,
		Text:   func(string) []byte { return text },
		Checks: true, Budget: budget, Limit: 1,
		Sim: simrun.Options{Result: res, Sim: cfg.Simulation,
			Code: simrun.DefaultCode}})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, x := range r.Synth(ds) {
		out = append(out, fmt.Sprintf("%s %s %s", x.Severity,
			strings.TrimPrefix(string(x.Code), "synth/"), x.Message))
	}
	return strings.Join(out, "\n")
}

// TestDecided has for each check what must be proved, and next to it
// what looks alike and must not be. want has parts of the findings in
// their order, "" for none.
func TestDecided(t *testing.T) {
	for _, c := range []struct{ name, body, want string }{
		// Loops.
		{"loop that the select opens", `signal p, r : std_logic; begin
			p <= a when b = '1' else r; r <= c when b = '0' else p;
			x <= p; y <= r;`, "hint comb-loop … never closes"},
		{"loop that holds a value", `signal p : std_logic; begin
			p <= p and a; x <= p;`, "error comb-loop"},
		{"loop with one value or two", `signal p : std_logic; begin
			p <= (p and a) or (p and not a); x <= p;`, "error comb-loop"},
		{"ring oscillator", `signal p : std_logic; begin
			p <= not p when a = '1' else b; x <= p;`, "error comb-loop"},
		{"loop that a state opens", `signal p, r : std_logic;
			signal n : unsigned(1 downto 0); begin
			p <= a when n /= 3 else r; r <= p xor c; x <= r;` +
			clocked("n <= \"00\";", `if n = 2 then n <= "00";
			else n <= n + 1; end if;`),
			"hint comb-loop … never closes"},
		{"loop that a state closes", `signal p, r : std_logic;
			signal n : unsigned(1 downto 0); begin
			p <= a when n /= 3 else r; r <= p xor c; x <= r;` +
			clocked("n <= \"00\";", "n <= n + 1;"), "error comb-loop"},
		{"two loops, one of them real", `signal p, r : std_logic; begin
			p <= a when b = '1' else (p and c); r <= r or a;
			x <= p; y <= r;`, "error comb-loop\nerror comb-loop"},
		// Sensitivity lists.
		{"list of a value that never matters", `signal n : unsigned(1 downto 0);
			begin process (a, n) begin
			if n = 3 then x <= b; else x <= a; end if; end process;` +
			clocked("n <= \"00\";", `if n = 2 then n <= "00";
			else n <= n + 1; end if;`), ""},
		{"list of a value that matters late", `signal n : unsigned(1 downto 0);
			begin process (a, n) begin
			if n = 3 then x <= b; else x <= a; end if; end process;` +
			clocked("n <= \"00\";", "if c = '1' then n <= n + 1; end if;"),
			"warning sensitivity-list … omits b … no signal in the list"},
		{"list without a constant register", `signal s : std_logic;
			begin process (a) begin x <= a xor s; end process;` +
			clocked("s <= '0';", "s <= s and a;"),
			"warning sensitivity-list … omits s"},
		{"list without the enable of a latch", `begin process (d) begin
			if a = '1' then q <= d; end if; end process;`,
			"warning sensitivity-list … omits a\nlatch"},
		{"list without the reset of a register", `begin process (clk) begin
			if rst = '1' then x <= '0'; elsif rising_edge(clk) then
			x <= a; end if; end process;`,
			"warning sensitivity-list … omits rst"},
		{"list of a slice", `begin process (d(0)) begin
			x <= d(0) and d(1); end process;`,
			"warning sensitivity-list … omits d"},
		{"list of all that is read", `begin process (d(1 downto 0)) begin
			x <= d(0) and d(1); end process;`, ""},
		{"list without a memory", ram + `process (d) begin
			q <= m(to_integer(d)); end process;`,
			"warning sensitivity-list … omits m"},
		{"list without the address of a memory", ram + `process (m) begin
			q <= m(to_integer(d)); end process;`,
			"warning sensitivity-list … omits d"},
		{"list of a memory and its address", ram + `process (m, d) begin
			q <= m(to_integer(d)); end process;`, ""},
		// Values.
		{"index that is tested wrong", `begin
			x <= '1' when d <= 6 and v(to_integer(d(2 downto 0))) = '1'
			else '0';`, "error range-check"},
		{"index that is tested right", `begin
			x <= '1' when d(2 downto 0) <= 5
			and v(to_integer(d(2 downto 0))) = '1' else '0';`, ""},
		{"index that is tested too late", `begin
			x <= '1' when v(to_integer(d(2 downto 0))) = '1'
			and d(2 downto 0) <= 5 else '0';`, "error range-check"},
		{"counter that stops", `signal n : natural range 0 to 9; begin
			q <= to_unsigned(n, 4);` + clocked("n <= 0;",
			"if n < 9 then n <= n + 1; end if;"), ""},
		{"counter that does not", `signal n : natural range 0 to 9; begin
			q <= to_unsigned(n, 4);` + clocked("n <= 0;",
			"if n < 10 then n <= n + 1; end if;"),
			"error range-check … outside 0 to 9 … stops with"},
		{"value between two statements", `begin process (d)
			variable n : natural range 0 to 15; begin
			n := to_integer(d); n := n + 1; n := n - 1;
			q <= to_unsigned(n, 4); end process;`,
			"error range-check … outside 0 to 15"},
		{"qualified expression", `subtype s is integer range 0 to 7; begin
			q <= to_unsigned(s'(to_integer(d)), 4);`,
			"error range-check … outside 0 to 7 … stops with"},
		{"qualified expression that fits", `subtype s is integer
			range 0 to 7; begin
			q <= to_unsigned(s'(to_integer(d(2 downto 0))), 4);`, ""},
		{"conversion", `type t is range 0 to 7; begin
			q <= to_unsigned(integer(t(to_integer(d))), 4);`,
			"error range-check … outside 0 to 7 … stops with"},
		{"part of an enumeration", `type e is (i, j, k, l);
			subtype s is e range j to k; signal n : e; begin
			n <= e'val(to_integer(d(1 downto 0))); process (all)
			variable v : s; begin v := n; q <= to_unsigned(e'pos(v), 4);
			end process;`, "error range-check"},
		{"part of an enumeration that fits", `type e is (i, j, k, l);
			subtype s is e range j to l; signal n : e; begin
			n <= e'val(to_integer(d(1 downto 0))); process (all)
			variable v : s; begin v := j; if n /= i then v := n; end if;
			q <= to_unsigned(e'pos(v), 4); end process;`, ""},
		{"division", `begin process (d) begin q <= "0000";
			if d /= 0 then q <= to_unsigned(12 / to_integer(d), 4);
			end if; end process;`, ""},
		{"number that a function of ieee takes", `begin
			q <= shift_left(d, to_integer(d) - 1);`,
			"error range-check … outside 0 to 2147483647 … stops with"},
		{"number that it takes only if it fits", `begin
			q <= shift_left(d, to_integer(d) - 1) when d > 0 else d;`, ""},
		{"negative number of an unsigned", `begin
			q <= to_unsigned(to_integer(d) - 3, 4);`,
			"error range-check … value -"},
		{"number of a wide vector", `signal f : unsigned(69 downto 0);
			begin f <= (others => a); process (all) begin
			q <= d; if to_integer(f) = 5 then q <= not d; end if;
			end process;`, "error range-check … outside 0 to 2147483647"},
		{"number of a wide vector that fits",
			`signal f : signed(69 downto 0); begin
			f <= (69 downto 9 => a, others => b); process (all) begin
			q <= d; if to_integer(f) = -5 then q <= not d; end if;
			end process;`, ""},
		{"division of vectors", `begin q <= d / (d and "0111");`,
			"error range-check … a divisor may be 0 … by zero"},
		{"division of vectors by what is not 0",
			`begin q <= d mod (d or "0001");`, ""},
		{"value of a port", part + `begin u : entity work.part
			port map (to_integer(d), q);`,
			"error range-check … outside 0 to 7 … in top.u.n.actual"},
		{"value of a port that fits", part + `begin u : entity work.part
			port map (to_integer(d) mod 8, q);`, ""},
		{"value of a block's port", `begin u : block
			port (n : in natural range 0 to 7;
			q : out unsigned(3 downto 0));
			port map (to_integer(d), q); begin
			q <= to_unsigned(n, 4); end block;`,
			"error range-check … outside 0 to 7"},
		{"value of a block's port that fits", `begin u : block
			port (n : in natural range 0 to 7;
			q : out unsigned(3 downto 0));
			port map (to_integer(d) mod 8, q); begin
			q <= to_unsigned(n, 4); end block;`, ""},
		// Conversions.
		{"resize that keeps the number", `begin
			q <= resize(resize(d(3 downto 1), 5), w);`, ""},
		{"resize that does not", `begin
			q <= resize(d & a, w);`, "hint truncation … from 5 to 4"},
		// State machines.
		{"machine that comes back late", `type s_t is (i, r, e);
			signal s : s_t; signal n : unsigned(2 downto 0); begin
			x <= '1' when s = e else '0';` +
			clocked("s <= i; n <= \"000\";", `n <= n + 1; case s is
			when i => if a = '1' then s <= r; end if;
			when r => if b = '1' then s <= e; else s <= i; end if;
			when e => if n = 7 then s <= i; end if; end case;`), ""},
		{"machine that does not", `type s_t is (i, r, e);
			signal s : s_t; signal n : unsigned(2 downto 0); begin
			x <= '1' when s = e else '0';` +
			clocked("s <= i; n <= \"000\";", `n(1 downto 0) <=
			n(1 downto 0) + 1; case s is
			when i => if a = '1' then s <= r; end if;
			when r => if b = '1' then s <= e; else s <= i; end if;
			when e => if n = 7 then s <= i; end if; end case;`),
			"hint dead-end-state … e of s is never left; it is proved"},
		{"machine that starts once", `type s_t is (boot, i, r);
			signal s : s_t; begin x <= '1' when s = r else '0';` +
			clocked("s <= boot;", `case s is when boot => s <= i;
			when i => if a = '1' then s <= r; end if;
			when r => s <= i; end case;`), ""},
		{"loop through a memory", `type m_t is array (0 to 15) of
			unsigned(3 downto 0); signal m : m_t;
			signal z : unsigned(3 downto 0); begin
			process (clk) begin if rising_edge(clk) then
			m(to_integer(d)) <= d; end if; end process;
			z <= m(to_integer(z)) xor d; q <= z;`,
			"error comb-loop … not proved: a combinational loop goes " +
				"through a memory"},
		// The reset is in the other gates of these.
		{"machine whose reset is one of its choices",
			`type s_t is (i, r, e); signal s : s_t; begin
			x <= '1' when s = e else '0';` +
				clocked("s <= i;", `case s is
			when i => if a = '1' then s <= r; end if;
			when r => if b = '1' then s <= i; end if;
			when e => if c = '1' then s <= i; end if; end case;`),
			"hint unreachable-state … e of s is never reached; it is " +
				"proved, after a reset by rst"},
		{"machine that only such a reset gets out of",
			`type s_t is (i, r, e); signal s : s_t; begin
			x <= '1' when s = e else '0';` +
				clocked("s <= i;", `case s is
			when i => if a = '1' then s <= r; end if;
			when r => if b = '1' then s <= e; else s <= i; end if;
			when e => if a = '1' then s <= e; end if; end case;`),
			"hint dead-end-state … e of s is never left; it is proved"},
		{"machine that an input called first starts",
			`type s_t is (i, r, e); signal s : s_t; signal n : std_logic;
			signal first : std_logic; begin first <= a;
			x <= '1' when s = e else '0'; process (clk) begin
			if rising_edge(clk) then if first = '1' then s <= i;
			else case s is when i => s <= r; when r => s <= e;
			when e => null; end case; end if; end if; end process;`,
			""},
		// Initial values.
		{"register that an input loads", `signal s : std_logic := '0';
			begin x <= s; process (clk) begin if rising_edge(clk) then
			s <= a; y <= s; if rst = '1' then y <= '0'; end if; end if;
			end process;`, ""},
		{"register that keeps its value", `signal s : std_logic := '0';
			signal n : unsigned(3 downto 0); begin q <= n;
			x <= s; process (clk) begin if rising_edge(clk) then
			if a = '1' then s <= b; end if; end if;
			end process;` + clocked("n <= \"0000\";", "n <= n + 1;"),
			"warning initial-value … an output depends"},
		{"register that another one hides", `signal s : std_logic := '0';
			signal n : unsigned(3 downto 0);
			begin q <= n when s = '1' else "0000"; process (clk) begin
			if rising_edge(clk) then
			if a = '1' and n(0) = '0' then s <= b; end if; end if;
			end process;` + clocked("n <= \"0000\";",
			"n <= n(2 downto 0) & (n(0) or a);"), ""},
		{"register without any reset that is found",
			`signal s, m : std_logic := '0'; signal i_rst : std_logic;
			begin i_rst <= rst and c;
			x <= s and m; process (clk) begin if rising_edge(clk) then
			if a = '1' then s <= b; m <= '1'; end if;
			if i_rst = '1' then m <= '0'; end if; end if;
			end process;`, "hint initial-value … no reset was found"},
		{"register that a cleared bit hides",
			`signal s, m : std_logic := '0';
			begin x <= s and m; process (clk) begin if rising_edge(clk) then
			if a = '1' then s <= b; m <= '1'; end if;
			if rst = '1' then m <= '0'; end if; end if;
			end process;`, ""},
		{"register behind another one", `signal s : std_logic := '0';
			signal n : unsigned(3 downto 0); begin q <= n;
			process (clk) begin if rising_edge(clk) then
			s <= not s; if rst = '1' then n <= "0000";
			elsif s = '1' then n <= n + 1; end if; end if;
			end process;`, "warning initial-value"},
		{"register that a memory hides",
			stored(`q <= m(to_integer(d)) and "1110";`), ""},
		{"register that a memory shows",
			stored("q <= m(to_integer(d));"), "warning initial-value"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := decided(t, c.body, 5_000_000)
			lines := strings.Split(got, "\n")
			want := strings.Split(c.want, "\n")
			ok := len(lines) == len(want)
			for i := 0; ok && i < len(want); i++ {
				rest := lines[i]
				for part := range strings.SplitSeq(want[i], " … ") {
					_, after, found := strings.Cut(rest, part)
					ok, rest = ok && found, after
				}
				ok = ok && (want[i] != "" || lines[i] == "") &&
					(strings.Contains(want[i], "no reset") ||
						strings.Contains(want[i], "not proved") ||
						!strings.Contains(lines[i], "not proved"))
			}
			if !ok {
				t.Errorf("got\n%s\nwant\n%s", got, c.want)
			}
			// Without a budget nothing is known, and it says so.
			for l := range strings.SplitSeq(decided(t, c.body, 1), "\n") {
				if strings.Contains(l, "it is proved") {
					t.Errorf("without a budget: %s", l)
				}
			}
		})
	}
}

// TestPorts: a value that goes through a port map and is none of the
// other side stops a simulation, after a type conversion or where lenient
// analysis allows the ranges.
func TestPorts(t *testing.T) {
	const out = `library ieee; use ieee.numeric_std.all;
		entity part is port (d : in unsigned(3 downto 0);
		n : out natural range 0 to 7); end entity;
		architecture rtl of part is begin
		n <= to_integer(d(2 downto 0)); end architecture;
		` + below
	const two = `library ieee; use ieee.numeric_std.all;
		entity part is port (m, n : in natural range 0 to 7;
		q : out unsigned(3 downto 0)); end entity;
		architecture rtl of part is begin
		q <= to_unsigned(m, 4) xor to_unsigned(n, 4); end architecture;
		` + below
	const wide = `signal n : natural range 0 to 15; begin
		n <= to_integer(d); `
	const narrow = `subtype few is natural range 0 to 7;
		signal n : natural range 0 to 15; begin n <= to_integer(d); `
	for _, c := range []struct {
		body, want string
		lenient    bool
	}{
		{part + wide + `u : entity work.part port map (n, q);`,
			"error range-check … outside 0 to 7: … stops with: " +
				"value … out of range 0 to 7 of port n in top.u", true},
		{out + `signal n : natural range 0 to 5; begin
			q <= to_unsigned(n, 4);
			u : entity work.part port map (d, n);`,
			"error range-check … outside 0 to 5: … of its actual n in top.u",
			true},
		// Only the second port fails.
		{two + `signal m, n : natural range 0 to 15; begin
			n <= to_integer(d); m <= to_integer(d) / 2;
			u : entity work.part port map (m, n, q);`,
			"error range-check … of port n in top.u", true},
		{part + narrow + `u : entity work.part
			port map (few(n), q);`,
			"error range-check … outside 0 to 7: … in top.u", false},
		{part + narrow + `u : entity work.part
			port map (few(n), q);`,
			"error range-check … outside 0 to 7: … in top.u", true},
		{part + `signal n : natural range 0 to 15; begin
			n <= to_integer(d) / 2; u : entity work.part
			port map (n, q);`, "", true},
	} {
		got := decidedBy(t, c.body, 5_000_000, c.lenient)
		rest, ok := got, c.want != "" || got == ""
		for part := range strings.SplitSeq(c.want, " … ") {
			_, after, found := strings.Cut(rest, part)
			ok, rest = ok && found, after
		}
		if !ok || strings.Contains(got, "\n") {
			t.Errorf("got\n%s\nwant %s", got, c.want)
		}
	}
}

// TestDecidedAfterReset: a proof that rests on a reset names it, and an
// input that only clears the state machine is none.
func TestDecidedAfterReset(t *testing.T) {
	const machine = `type s_t is (i, r, e); signal s : s_t;
		signal n : unsigned(3 downto 0); begin q <= n;
		x <= '1' when s = r else '0'; y <= '1' when s = e else '0';
		process (clk) begin if rising_edge(clk) then
		if RESET = '1' then s <= i; else case s is
		when i => if a = '1' then s <= r; end if;
		when r => if b = '1' then s <= i; end if;
		when e => if a = '1' then s <= i; end if; end case;
		end if; end if; end process;
		process (clk) begin if rising_edge(clk) then if RESET = '1' then
		n <= "0000"; else n <= n + 1; end if; end if; end process;`
	for reset, want := range map[string]string{
		"rst": "e of s is never reached; it is proved, after a reset by rst",
		"c":   "",
	} {
		got := decided(t, strings.ReplaceAll(machine, "RESET", reset),
			5_000_000)
		if want != "" && !strings.Contains(got, want) ||
			want == "" && strings.Contains(got, "is proved") {
			t.Errorf("%s: got\n%s\nwant %q", reset, got, want)
		}
	}
}
