package synth_test

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v3/internal/synth"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// withProperties returns the IR of p's entity top with its properties.
func (p project) withProperties(tb testing.TB) *rtl.Design {
	tb.Helper()
	o := p.options("top")
	o.Properties = true
	d, ds := synth.Elaborate(analyze(tb, p), o)
	ds = slices.DeleteFunc(ds, func(x diag.Diagnostic) bool {
		return x.Code == diag.SynthInitialValue // the text relies on some
	})
	if d == nil || len(ds) > 0 {
		tb.Fatalf("diagnostics\n%s", show(ds))
	}
	if err := rtl.Validate(d); err != nil {
		tb.Fatalf("%v\n%s", err, rtl.Encode(d))
	}
	return d
}

// failures replays a run on the IR and returns, by message, the times
// at which each property fails or is covered. A property that is x is
// an error.
func failures(t testing.TB, tr *trace.Trace, d *rtl.Design,
) map[string][]trace.Time {
	t.Helper()
	p, err := cycle.Compile(d, d.Top, cycle.Options{})
	if err != nil {
		t.Fatal(err)
	}
	m := p.Module()
	out := map[string][]trace.Time{}
	first := true
	err = rtltest.ReplaySteps(tr, "synth_tb.dut", p, &rtl.Agreement{},
		func(at trace.Time, x *cycle.Machine) {
			if first {
				samples(m, x)
				first = false
			}
			for _, id := range p.Properties() {
				c := m.Cell(id)
				msg, _ := c.Attr(rtl.AttrMessage)
				en, a := x.Property(id)
				if en == rtl.X || a == rtl.X {
					t.Errorf("%s is x at %d", msg, at)
				}
				bad := rtl.Zero
				if c.Kind == rtl.Cover {
					bad = rtl.One
				}
				if en == rtl.One && a == bad {
					out[msg] = append(out[msg], at)
				}
			}
		})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// samples gives the registers with rtl.AttrSample their first value.
func samples(m *rtl.Module, x *cycle.Machine) {
	for i := range m.Cells {
		c := &m.Cells[i]
		if c.Kind != rtl.Dff {
			continue
		}
		if _, ok := m.Net(c.Y).Attr(rtl.AttrSample); ok {
			x.SetState(c.Y, x.Probe(c.Reg.D))
		}
	}
	if err := x.Settle(); err != nil {
		panic(err)
	}
}

// events returns the times of the failures and hits of a run by
// message.
func events(tr *trace.Trace) map[string][]trace.Time {
	out := map[string][]trace.Time{}
	for _, e := range tr.Events {
		if e.Severity >= trace.Error || e.Kind == trace.CoverHit {
			out[e.Message] = append(out[e.Message], e.Time)
		}
	}
	return out
}

const propertyTop = `library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
entity top is
  port (clk, rst, a, b, c : in std_logic;
    v : in unsigned(2 downto 0); q : out unsigned(2 downto 0));
end;
architecture rtl of top is
  signal n : unsigned(2 downto 0) := "000";
  signal go : boolean := false;
  default clock is rising_edge(clk);
begin
  q <= n;
  process (clk, rst)
    variable last : std_logic := '0';
  begin
    if rst = '1' then
      n <= "000";
    elsif rising_edge(clk) then
      go <= a = '1' and last = '0';
      last := a;
      if b = '1' then
        n <= n + 1;
        assert n /= 5 or c = '0' report "in if";
      elsif c = '1' then
        assert last = '0' report "after variable";
        assert false report "a note" severity note;
      end if;
      for i in v'range loop
        assert v(i) = '0' or n(i) = '0' or a = '1' report "in loop";
      end loop;
    end if;
  end process;
  assert not (a = '1' and b = '1' and c = '1') report "concurrent";
  process (all) begin
    if v = 7 then
      report "seven" severity error;
    end if;
  end process;
%s
end;
`

func props(ps ...string) string {
	var b strings.Builder
	for i, p := range ps {
		fmt.Fprintf(&b, "  p%d : %s report \"p%d %s\";\n", i, p, i,
			strings.ReplaceAll(p, `"`, "'"))
	}
	return fmt.Sprintf(propertyTop, b.String())
}

// sampled are properties that say something about earlier ticks.
var sampled = []string{
	"assert always a = '1' -> next b = '1'",
	"assert always {a; b} |=> {c}",
	"assert always {a; b[*0 to 2]; c} |-> (n /= 2)",
	"assert never {a; b; c}",
	"assert always (a -> next[2] (b or c))",
	"assert always (rose(a) -> next (go or rst = '1'))",
	"assert always (prev(n) = n or b = '1' or rst = '1')",
	"assert always (a -> next[2] (prev(v, 2) /= v))",
	"assert always (a -> next[3] (prev(v, 3) /= 1 or b = '1'))",
	"assert always stable(v)",
	"assert always (not fell(b))",
	"assert always onehot0(v)",
	"assert always (a -> onehot(v))",
	"assert always (a -> (b until c))",
	"assert always (a -> (b until_ c))",
	"assert always (a -> (b before c))",
	"assert always ((a -> next_event(b)(c)) abort rst)",
	"assert always (a -> next_event(b)[2](c)) @falling_edge(clk)",
	"assert always {a; b} |-> {c} @(clk'event and clk = '1')",
	"assert next[3] a",
	"assert a",
	"cover {a; b; c}",
	"cover {a; not a; a[+]; b}",
	"cover {n = 6; n = 7}",
	"cover {rose(a) and stable(b)}",
}

// TestPropertiesAgree: assertions fail, and directives fail or are hit
// for the first time, when they do in a simulation.
func TestPropertiesAgree(t *testing.T) {
	p := file(props(sampled...))
	d := p.withProperties(t)
	for _, n := range d.Module(d.Top).Notes {
		if n.Kind == rtl.NoteUnchecked {
			t.Errorf("%s is unchecked: %v", n.Subject, n.Attrs)
		}
	}
	seen := map[string]bool{}
	for seed := range uint64(12) {
		tr := record(t, p, d, 2*seed, 8+20*int(seed%3))
		got, want := failures(t, tr, d), events(tr)
		compare(t, seed, got, want, seen)
	}
	for m := range events0(d) {
		if !seen[m] {
			t.Errorf("%s is never seen", m)
		}
	}
}

func events0(d *rtl.Design) map[string]bool {
	out := map[string]bool{}
	for _, c := range d.Module(d.Top).Cells {
		if m, _ := c.Attr(rtl.AttrMessage); c.Kind.Property() {
			out[m] = true
		}
	}
	return out
}

func compare(t *testing.T, seed uint64, got,
	want map[string][]trace.Time, seen map[string]bool,
) {
	t.Helper()
	var ms []string
	for m := range got {
		ms = append(ms, m)
	}
	for m := range want {
		ms = append(ms, m)
	}
	slices.Sort(ms)
	for _, m := range slices.Compact(ms) {
		g, w := slices.Compact(got[m]), slices.Compact(want[m])
		seen[m] = true
		if len(w) == 0 || len(g) == 0 || g[0] != w[0] {
			t.Errorf("#%d %s: %v, but the simulation has %v", seed, m,
				g, w)
		}
		if strings.HasPrefix(m, "p") {
			continue
		}
		for _, at := range w {
			if !slices.Contains(g, at) {
				t.Errorf("#%d %s holds at %d", seed, m, at)
			}
		}
	}
}

// TestUnchecked: what cannot be a property is noted with the reason,
// and changes nothing else.
func TestUnchecked(t *testing.T) {
	for _, c := range []struct{ name, body, want string }{
		{"meta", "assert a /= 'U' report \"x\";", "U, X, Z, W"},
		{"is_x", "assert not is_x(a) report \"x\";", "U, X, Z, W"},
		{"unknown", "p : assert always not isunknown(v);", "U, X, Z, W"},
		{"unclocked", "p : assert always (a -> b) @(a = '1');",
			"not the edge"},
		{"list", "process (a) begin assert a = b; end process;",
			"does not run whenever"},
		{"once", "process begin assert a = b; wait; end process;", ""},
		{"note", "p : assert always a report \"x\" severity warning;",
			"severity is warning"},
		{"fairness", "p : fairness a;", "fairness"},
		{"assume", "p : assume always not isunknown(v);",
			"without which"},
		{"nested", "p : assert always prev(prev(a)) = '1';", "another"},
		{"function", "process (all)\n" +
			"function f(x : std_logic) return boolean is\n" +
			"begin assert x = '0'; return x = '1'; end;\n" +
			"begin assert f(a) report \"y\"; end process;",
			"in a function"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := "library ieee; use ieee.std_logic_1164.all;\n" +
				"entity top is port (clk, a, b : in std_logic;" +
				" v : in std_logic_vector(1 downto 0)); end;\n" +
				"architecture rtl of top is\n" +
				"  default clock is rising_edge(clk);\nbegin\n" +
				c.body + "\nend;\n"
			p := file(src)
			o := p.options("top")
			o.Properties = true
			r := analyze(t, p)
			d, ds := synth.Elaborate(r, o)
			o.Properties = false
			if _, was := synth.Elaborate(r, o); show(was) != show(ds) {
				t.Fatalf("diagnostics\n%sbut without properties\n%s",
					show(ds), show(was))
			}
			if d == nil {
				if c.want != "" {
					t.Fatalf("no design\n%s", show(ds))
				}
				return
			}
			why := ""
			for _, n := range d.Module(d.Top).Notes {
				x, _ := n.Attr(rtl.AttrSafety)
				why += x + "\n"
			}
			if c.want == "" || !strings.Contains(why, c.want) {
				t.Errorf("unchecked because %q, want %q", why, c.want)
			}
		})
	}
}

// TestPropertiesInferred: a design with properties has the cells of the
// VHDL. The shapes that synthesis finds are notes there and rewrite
// nothing, so no proof depends on them.
func TestPropertiesInferred(t *testing.T) {
	notes := 0
	for _, name := range corpus(t) {
		p := corpusProject(t, name)
		o := p.options("top")
		o.Properties = true
		r := analyze(t, p)
		plain, _ := synth.Elaborate(r, synth.Plain(o))
		d, _ := synth.Elaborate(r, o)
		if (plain == nil) != (d == nil) {
			t.Errorf("%s: only one is hardware", name)
		}
		if plain == nil || d == nil {
			continue
		}
		for _, m := range d.Modules {
			notes += len(m.Notes)
			m.Notes = nil
		}
		for _, m := range plain.Modules {
			m.Notes = nil
		}
		if a, b := rtl.Encode(plain), rtl.Encode(d); !bytes.Equal(a, b) {
			t.Errorf("%s: without the shapes\n%s\nwith\n%s", name, a, b)
		}
	}
	if notes < 20 {
		t.Errorf("%d notes", notes)
	}
}
