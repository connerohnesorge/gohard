package elab

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// TestPortRangeProperty: for random ranges and values, hier reports the
// port map exactly when the range of the source is not within that of the
// reader, and a run of the design that lenient analysis lets through
// stops exactly at the first value that is none of the reader's, with a
// trace that can be written.
func TestPortRangeProperty(t *testing.T) {
	stopped, quiet := 0, 0
	for seed := range uint64(150) {
		r := env.SplitMix64{State: seed}
		rnd := func(lo, hi int) int {
			return lo + env.Intn(&r, hi-lo+1)
		}
		span := func() (string, int, int) {
			lo := rnd(-5, 5)
			hi := rnd(lo, 9)
			if rnd(0, 1) == 0 {
				return fmt.Sprintf("integer range %d to %d", lo, hi), lo,
					hi
			}
			return fmt.Sprintf("integer range %d downto %d", hi, lo), lo,
				hi
		}
		src, slo, shi := span()
		dst, dlo, dhi := span()
		// The driver starts with its first value: none before it.
		vals := make([]int, rnd(1, 6))
		var stmts strings.Builder
		bad := -1
		for i := range vals {
			vals[i] = rnd(slo, shi)
			if bad < 0 && (vals[i] < dlo || vals[i] > dhi) {
				bad = i
			}
			fmt.Fprintf(&stmts, "    s <= %d; wait for 1 ns;\n", vals[i])
		}
		drive := fmt.Sprintf("  process begin\n%s    wait;\n"+
			"  end process;\n", stmts.String())
		mode, top, sub := "in", drive, ""
		n, p := src, dst
		if rnd(0, 1) == 0 { // the port is the source
			mode, top, n, p = "out", "", dst, src
			sub = strings.ReplaceAll(drive, "s <=", "p <=")
		}
		init := fmt.Sprintf(" := %d", vals[0])
		design := fmt.Sprintf(`entity e is port (p : %s %s%s); end;
architecture a of e is begin
%send;
entity t is end;
architecture a of t is
  signal s : %s%s;
begin
  u : entity work.e port map (p => s);
%send;
`, mode, p, map[string]string{"out": init}[mode], sub, n,
			map[string]string{"in": init}[mode], top)

		reported := false
		for _, d := range hier.Build(analyze(t, design),
			hier.Options{}).Diagnostics {
			reported = reported || d.Code == diag.SemaStaticError
		}
		if want := slo < dlo || shi > dhi; reported != want {
			t.Fatalf("seed %d: reported %v, want %v\n%s", seed, reported,
				want, design)
		}
		res := simulate(t, design, "t", runOpts{})
		var got []string
		for _, d := range res.diags {
			if d.Severity == diag.Error {
				got = append(got, string(d.Code)+": "+d.Message)
			}
		}
		if res.text == nil {
			t.Fatalf("seed %d: no trace\n%s", seed, design)
		}
		if bad < 0 {
			quiet++
			if len(got) > 0 {
				t.Fatalf("seed %d: %q\n%s", seed, got, design)
			}
			continue
		}
		stopped++
		at := fmt.Sprintf("at %d ns", bad)
		if bad == 0 {
			at = "at 0 fs"
		}
		if len(got) != 1 || !strings.HasPrefix(got[0], fmt.Sprintf(
			"sim/runtime-error: value %d of ", vals[bad])) ||
			!strings.HasSuffix(got[0], " in t.u "+at) {
			t.Fatalf("seed %d: %q, want value %d %s\n%s", seed, got,
				vals[bad], at, design)
		}
	}
	if stopped < 20 || quiet < 20 {
		t.Errorf("%d runs stopped, %d did not", stopped, quiet)
	}
}

// TestNoRangeChecks: a design whose subtypes are compatible has no check
// in the kernel at all, so it costs nothing.
func TestNoRangeChecks(t *testing.T) {
	const src = `
entity e is port (p : in integer range 0 to 7; q : out natural;
  r : in integer range 0 to 7); end;
architecture a of e is begin q <= p; end;
entity t is end;
architecture a of t is
  type vec is array (0 to 1) of integer range 0 to %s;
  signal s : vec; signal n : integer;
begin
  u : entity work.e port map (p => s(1), q => n, r => s(0) + 1);
end;
`
	for max, want := range map[string]int{"7": 0, "8": 1} {
		d, ds := Elaborate(analyze(t, fmt.Sprintf(src, max)),
			Options{Top: "t"})
		if d == nil || len(ds) > 0 {
			t.Fatal(ds)
		}
		if got := len(d.Model.Ranges); got != want {
			t.Errorf("0 to %s: %d checks, want %d", max, got, want)
		}
	}
}

// TestResolvedRange: the result of a resolution function belongs to the
// subtype of the signal (LRM 14.7.3.4), and a port of mode out whose
// value the net has not is in the trace with the value it drives.
func TestResolvedRange(t *testing.T) {
	const src = `
package p is
  type iv is array (natural range <>) of integer;
  function big (v : iv) return integer;
end;
package body p is
  function big (v : iv) return integer is
    variable r : integer := integer'low;
  begin
    for i in v'range loop
      if v(i) > r then r := v(i); end if;
    end loop;
    return r;
  end;
end;
entity e is port (p : out integer range 0 to 7); end;
architecture a of e is begin p <= 5 after 1 ns; end;
use work.p.all;
entity t is end;
architecture a of t is
  subtype rs is big integer range 0 to %s;
  signal s : rs;
begin
  u : entity work.e port map (p => s);
  s <= 12 after 2 ns;
end;
`
	res := simulate(t, fmt.Sprintf(src, "15"), "t", runOpts{})
	res.clean(t)
	tr, err := trace.Decode(res.text)
	if err != nil {
		t.Fatal(err)
	}
	last := map[string]int64{}
	for _, c := range tr.Changes {
		last[tr.Signals[c.Signal].Path] = c.Value.Int
	}
	if last["t.s"] != 12 || last["t.u.p"] != 5 {
		t.Errorf("last values %v", last)
	}
	res = simulate(t, strings.Replace(fmt.Sprintf(src, "15"),
		"return r;", "return r + 4;", 1), "t", runOpts{})
	if len(res.diags) != 1 || res.diags[0].Message !=
		"value 16 of function big is out of range 0 to 15 of signal t.s "+
			"in t at 2 ns" {
		t.Errorf("%v", res.diags)
	}
}

// TestForceRange: a forced value belongs to the subtype of the signal.
func TestForceRange(t *testing.T) {
	const src = `
entity t is end;
architecture a of t is
  signal s : integer range 0 to 7;
  signal n : integer := 7;
begin
  process begin
    s <= force n; wait for 1 ns; n <= 8; wait for 1 ns;
    s <= force n; wait;
  end process;
end;
`
	res := simulate(t, src, "t", runOpts{})
	if len(res.diags) != 1 || !strings.Contains(res.diags[0].Message,
		"value 8 is out of range 0 to 7") || res.text == nil {
		t.Errorf("%v", res.diags)
	}
}

// TestFormalConversion: a port that its formal converts drives the
// converted value; what the process for it cannot do is reported.
func TestFormalConversion(t *testing.T) {
	const src = `
package p is
  type iv is array (0 to 1) of integer;
  function twice (x : integer) return integer;
  function image (x : iv) return bit_vector;
end;
package body p is
  function twice (x : integer) return integer is
  begin return 2 * x; end;
  function image (x : iv) return bit_vector is
  begin
    if x(0) < x(1) then return "01"; end if;
    return "10";
  end;
end;
use work.p.all;
entity e is port (r : out real := 1.0; i : buffer integer := 1;
  v : out iv := (3, 2); io : inout real); end;
architecture a of e is begin
  r <= 2.5 after 1 ns; i <= i + 3 after 1 ns when i < 6;
  v <= (4, 5) after 1 ns;
end;
use work.p.all;
entity t is end;
architecture a of t is
  signal n : integer; signal m : iv;
  signal b : bit_vector(3 downto 0);
begin u : entity work.e port map (%s); end;
`
	res := simulate(t, fmt.Sprintf(src, "integer(r) => n, "+
		"twice(i) => m(1), image(v) => b(2 downto 1), io => open"), "t",
		runOpts{})
	res.clean(t)
	tr, err := trace.Decode(res.text)
	if err != nil {
		t.Fatal(err)
	}
	last := map[string]string{}
	for _, c := range tr.Changes {
		last[tr.Signals[c.Signal].Path] = fmt.Sprint(c.Value)
	}
	for path, want := range map[string]trace.Value{
		"t.n": trace.Int(3), "t.u.r": trace.Float(2.5),
		"t.u.i": trace.Int(7),
		"t.m": {Elems: []trace.Value{trace.Int(math.MinInt32),
			trace.Int(14)}},
		"t.b": {Elems: []trace.Value{trace.Int(0), trace.Int(0),
			trace.Int(1), trace.Int(0)}},
	} {
		if last[path] != fmt.Sprint(want) {
			t.Errorf("%s: %s, want %v", path, last[path], want)
		}
	}
	for _, assoc := range []string{
		"integer(io) => m(1)", "twice(v(0)) => m(1), " +
			"twice(v(1)) => m(0)",
	} {
		d, ds := Elaborate(analyze(t, fmt.Sprintf(src, assoc)),
			Options{Top: "t"})
		if !slices.ContainsFunc(ds, func(g diag.Diagnostic) bool {
			return g.Code == diag.UnsupportedConstruct ||
				g.Code == diag.SemaError
		}) {
			t.Errorf("%s: %v %v", assoc, d, ds)
		}
	}
}
