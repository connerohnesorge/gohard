package synth_test

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/infer"
	"github.com/connerohnesorge/gohard/v3/internal/synth"
)

// TestNEORV32Report pins what is found in the CPU and in the UP5K system.
// Mapped by Yosys, these are the flip-flops and block RAMs of
// docs/inference.md.
func TestNEORV32Report(t *testing.T) {
	p := neorv32(t)
	p.prev = analyze(t, p)
	const cpu = `exec.state: state machine, 11 states, binary, ` +
		`starts in s_restart
fetch.state: state machine, 3 states, binary, starts in s_restart
fifo: RAM 2x17, 1 write port, 1 read port combinational
fifo: RAM 2x17, 1 write port, 1 read port combinational
regfile: RAM 32x32, 1 write port, 2 read ports read-first`
	const spram = `
spram: RAM 2048x8, 1 write port, 1 read port read-first`
	for _, x := range []struct{ top, generics, sum, lines string }{
		{"neorv32.neorv32_cpu", "", "34 registers (629 bits), " +
			"3 memories, 2 state machines, 6 counters, " +
			"1 shift register", cpu},
		{"neorv32.neorv32_top", strings.ReplaceAll(up5k,
			"IO_CLINT_EN=true", ""), "95 registers (931 bits), " +
			"8 memories, 4 state machines, 12 counters, " +
			"10 shift registers",
			`keeper.state: state machine, 3 states, binary, ` +
				`starts in s_idle
state: state machine, 3 states, binary, starts in s_idle
` + cpu + spram + spram + spram + spram + `
$rom$rom_access: ROM 256x32, 1 read port clocked, with contents`},
	} {
		p.generics = generics(x.generics)
		d, ds := synth.Elaborate(p.prev, p.options(x.top))
		if d == nil {
			t.Fatal(show(ds))
		}
		r, err := infer.Collect(d, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := r.Summary(); got != x.sum {
			t.Errorf("%s: %s, want %s", x.top, got, x.sum)
		}
		var lines []string
		for _, i := range r.Items {
			if i.Kind == "memory" || i.Kind == infer.NoteFSM {
				_, name, _ := strings.Cut(i.Path, "_inst.")
				for strings.Contains(name, "_inst.") {
					_, name, _ = strings.Cut(name, "_inst.")
				}
				if i.Kind == "memory" {
					name = name[strings.LastIndex(name, ".")+1:]
				}
				lines = append(lines, name+": "+i.Text)
			}
		}
		if got := strings.Join(lines, "\n"); got != x.lines {
			t.Errorf("%s:\n%s\nwant:\n%s", x.top, got, x.lines)
		}
	}
}

// TestInferCorpus: running the passes on a design that has them already
// changes neither the notes nor what it computes.
func TestInferCorpus(t *testing.T) {
	for _, name := range corpus(t) {
		if rejects[name] != "" {
			continue
		}
		p := corpusProject(t, name)
		d, ds := synth.Elaborate(analyze(t, p), p.options("top"))
		if d == nil {
			t.Fatal(show(ds))
		}
		text := string(rtl.Encode(d))
		infer.Run(d, infer.Options{})
		if name != "fsm-encoding" && string(rtl.Encode(d)) != text {
			t.Errorf("%s: a second run changes the design", name)
		}
	}
}

// TestInferBudget: a machine past the budget is noted as partial, and
// the design stays valid.
func TestInferBudget(t *testing.T) {
	p := corpusProject(t, "fsm-ok")
	d, ds := synth.Elaborate(analyze(t, p), p.options("top"))
	if d == nil {
		t.Fatal(show(ds))
	}
	m := d.Module(d.Top)
	for _, steps := range []int{1, 10, 100, 1000} {
		for _, f := range infer.Extract(d, m, steps) {
			if f.Partial != (len(f.Edges) == 0) {
				t.Errorf("%d steps: %s has %d edges, partial %v", steps,
					f.Name, len(f.Edges), f.Partial)
			}
		}
	}
	if fs := infer.Extract(d, m, 1); len(fs) == 0 || !fs[0].Partial {
		t.Error("one step is enough")
	}
}

// TestOwnReset: a constant next value under a condition on the state
// itself is a transition, not a reset with another value than the
// declaration.
func TestOwnReset(t *testing.T) {
	p := file(`library ieee;
use ieee.std_logic_1164.all;
entity top is
  port (clk, go : in std_ulogic; q : out std_ulogic);
end entity;
architecture rtl of top is
  type state_t is (a, b, c);
  signal s : state_t := a;
  signal n : natural range 0 to 9 := 3;
begin
  process (clk)
  begin
    if rising_edge(clk) then
      if s = a and go = '1' then
        s <= b;
      elsif s = b then
        s <= c;
      elsif s = c and n = 9 then
        s <= a;
      end if;
      if n = 9 then
        n <= 0;
      else
        n <= n + 1;
      end if;
    end if;
  end process;
  q <= '1' when s = c else '0';
end architecture;
`)
	d, ds := synth.Elaborate(analyze(t, p), p.options("top"))
	if d == nil || len(ds) > 0 {
		t.Fatal(show(ds))
	}
	z := infer.NewDescriber(d, d.Module(d.Top))
	for name, want := range map[string]string{
		"s": "register, 2 bits, rising_edge(clk), enable, starts at a\n" +
			"state machine, 3 states, binary, starts in a",
		"n": "register, 4 bits, rising_edge(clk), starts at 3\n" +
			"counter, 4 bits, steps +1",
	} {
		if got := strings.Join(z.Object(name), "\n"); got != want {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
	fs := infer.Extract(d, d.Module(d.Top), 0)
	if len(fs) != 1 || len(fs[0].Edges) != 5 {
		t.Fatalf("got %+v", fs)
	}
}

// TestPlainCondition: a state that an ordinary synchronous condition
// leaves is no dead end, though that is a reset for the register. A
// signal that is called a reset is none for the machine.
func TestPlainCondition(t *testing.T) {
	const design = `library ieee;
use ieee.std_logic_1164.all;
entity top is
  port (clk, NAME, go : in std_ulogic; q : out std_ulogic);
end entity;
architecture rtl of top is
  type state_t is (a, b, c);
  signal u : state_t INIT;
begin
  process (clk)
  begin
    if rising_edge(clk) then
      if NAME = '1' then
        u <= a;
      elsif u = a and go = '1' then
        u <= b;
      elsif u = b and go = '1' then
        u <= c;
      end if;
    end if;
  end process;
  q <= '1' when u = c else '0';
end architecture;
`
	for _, x := range []struct {
		name, init, want string
		edges            int
	}{
		{"done", ":= a", "", 7},
		{"done", "", "", 7},
		{"rst", "", "synth/dead-end-state", 5},
		{"soft_reset", ":= a", "synth/dead-end-state", 5},
	} {
		p := file(strings.NewReplacer("NAME", x.name, "INIT",
			x.init).Replace(design))
		d, ds := synth.Elaborate(analyze(t, p), p.options("top"))
		if d == nil {
			t.Fatal(show(ds))
		}
		got := ""
		for _, g := range ds {
			got += string(g.Code)
		}
		if got != x.want {
			t.Errorf("%s %s: got %q, want %q", x.name, x.init, got, x.want)
		}
		fs := infer.Extract(d, d.Module(d.Top), 0)
		if len(fs) != 1 || len(fs[0].Edges) != x.edges ||
			fs[0].Reset != 0 {
			t.Errorf("%s: got %+v", x.name, fs)
		}
	}
}

// TestInitialValue: a reset of one bit is part of the logic of the
// register, and still a reset. A value that is loaded again at each
// clock edge is not kept.
func TestInitialValue(t *testing.T) {
	const design = `library ieee;
use ieee.std_logic_1164.all;
entity top is
  port (clk, rst_n, clear, a, b : in std_ulogic; q, r : out std_ulogic);
end entity;
architecture rtl of top is
  signal s : std_ulogic INIT;
  signal t : std_ulogic := '0';
begin
  process (clk, rst_n)
  begin
    if rst_n = '0' then
      t <= '0';
    elsif rising_edge(clk) then
      t <= t xor a;
    end if;
  end process;
  process (clk)
  begin
    if rising_edge(clk) then
      BODY
    end if;
  end process;
  q <= s;
  r <= t;
end architecture;
`
	for _, x := range []struct {
		init, body string
		want       bool
	}{
		{":= '0'", "s <= s xor a;", true},
		{"", "s <= s xor a;", false},
		{":= '0'", "if a = '1' then s <= b; end if;", true},
		{":= '0'", "s <= a xor b;", false},
		{":= '0'", "s <= t;", false},
		{":= '0'", "s <= (s xor a) and rst_n;", false},
		{":= '0'", "if rst_n = '0' then s <= '1'; " +
			"elsif a = '1' then s <= b; end if;", false},
		{":= '0'", "if a = '1' then s <= b; end if; " +
			"if rst_n = '0' then s <= '0'; end if;", false},
		// The reset does not always win.
		{":= '0'", "if rst_n = '0' and b = '1' then s <= '0'; " +
			"else s <= s xor a; end if;", true},
		// This is no reset by its name.
		{":= '0'", "if clear = '1' then s <= '0'; " +
			"else s <= s xor a; end if;", true},
	} {
		p := file(strings.NewReplacer("INIT", x.init, "BODY",
			x.body).Replace(design))
		d, ds := synth.Elaborate(analyze(t, p), p.options("top"))
		if d == nil {
			t.Fatal(show(ds))
		}
		got := len(ds) == 1 && ds[0].Code == diag.SynthInitialValue
		if got != x.want || !got && len(ds) > 0 {
			t.Errorf("%s %s: got %s", x.init, x.body, show(ds))
		}
	}
}

// TestResetMismatch: only a reset that is called one is compared with
// the declaration, not each condition that loads a constant.
func TestResetMismatch(t *testing.T) {
	const design = `library ieee;
use ieee.std_logic_1164.all;
entity top is
  port (clk, NAME : in std_ulogic; q : out std_ulogic_vector(3 downto 0));
end entity;
architecture rtl of top is
  signal n : std_ulogic_vector(3 downto 0) := "0000";
begin
  process (clk)
  begin
    if rising_edge(clk) then
      if NAME = '1' then
        n <= "1000";
      else
        n <= '0' & n(3 downto 1);
      end if;
    end if;
  end process;
  q <= n;
end architecture;
`
	for name, want := range map[string]int{"start": 0, "i_rst": 1,
		"sync_reset_i": 1} {
		p := file(strings.ReplaceAll(design, "NAME", name))
		d, ds := synth.Elaborate(analyze(t, p), p.options("top"))
		if d == nil || len(ds) != want {
			t.Errorf("%s: %s", name, show(ds))
		}
	}
}

// TestEncodedEdges: the transitions of a machine with new codes are
// those of the VHDL, also where the next state is no multiplexer of
// literals and is compared with every old code.
func TestEncodedEdges(t *testing.T) {
	p := file(`library ieee;
use ieee.std_logic_1164.all;
entity top is
  port (clk, go : in std_ulogic; q : out std_ulogic);
end entity;
architecture rtl of top is
  type state_t is (a, b, c, d, e);
  signal s : state_t;
  attribute fsm_encoding : string;
  attribute fsm_encoding of s : signal is "one-hot";
  function step(s : state_t; go : std_ulogic) return state_t is
  begin
    case s is
      when a | b =>
        if go = '1' then return d; else return state_t'succ(s); end if;
      when c => return e;
      when d => return state_t'val(0);
      when e =>
        if go = '1' then return state_t'pred(s); end if;
        return b;
    end case;
  end function;
begin
  s <= step(s, go) when rising_edge(clk);
  q <= '1' when s = c else '0';
end architecture;
`)
	d, ds := synth.Elaborate(analyze(t, p), p.options("top"))
	if d == nil || len(ds) > 0 {
		t.Fatal(show(ds))
	}
	m := d.Module(d.Top)
	fs := infer.Extract(d, m, 0)
	if len(fs) != 1 || fs[0].Encoding != "one-hot" {
		t.Fatalf("got %+v", fs)
	}
	z := infer.NewDescriber(d, m)
	var got []string
	for _, e := range fs[0].Edges {
		x := fs[0].States[e.From].Name + ">" + fs[0].States[e.To].Name
		for _, w := range e.When {
			for _, c := range w {
				x += " " + z.Cond(c)
			}
		}
		got = append(got, x)
	}
	const want = "a>b go = '0'; a>d go = '1'; b>c go = '0'; " +
		"b>d go = '1'; c>e; d>a; e>b go = '0'; e>d go = '1'"
	if s := strings.Join(got, "; "); s != want {
		t.Errorf("got  %s\nwant %s", s, want)
	}
}
