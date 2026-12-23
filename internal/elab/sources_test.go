package elab

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// A portTree is an entity with one port and what drives the port: the
// processes of the entity and its instances. The top is no port but a
// signal.
type portTree struct {
	path, mode, def string
	drivers         []lateValue
	inside          []*portTree
	outside         *portTree
}

// A lateValue is what a driver has from the time at (ns).
type lateValue struct {
	at    int
	value string
}

// driving is the driving value at the time at (LRM 14.7.3.2).
func (p *portTree) driving(at int, resolve func([]string) string) string {
	var vs []string
	for _, d := range p.drivers {
		if at < d.at {
			vs = append(vs, p.def)
		} else {
			vs = append(vs, d.value)
		}
	}
	for _, c := range p.inside {
		if c.mode != "in" {
			vs = append(vs, c.driving(at, resolve))
		}
	}
	if len(vs) == 0 {
		return p.def
	}
	return resolve(vs)
}

// effective is the value that a process reads (LRM 14.7.3.3).
func (p *portTree) effective(at int, resolve func([]string) string,
) string {
	if p.outside == nil || p.mode == "out" || p.mode == "buffer" {
		return p.driving(at, resolve)
	}
	return p.outside.effective(at, resolve)
}

// TestSourcesProperty: in a random tree of instances, with several
// processes, ports or nothing on each net, every signal has the value of
// the standard at every time from the start, and no other in between.
func TestSourcesProperty(t *testing.T) {
	logic := func(vs []string) string {
		out := "'Z'"
		for _, v := range vs {
			switch {
			case v == "'U'" || out == "'U'":
				out = "'U'"
			case out == "'Z'" || out == v:
				out = v
			case v != "'Z'":
				out = "'X'"
			}
		}
		return out
	}
	kinds := []struct {
		typ     string
		value   func(r *env.SplitMix64) string
		resolve func([]string) string
	}{
		{"std_logic", func(r *env.SplitMix64) string {
			return []string{"'U'", "'0'", "'1'", "'Z'", "'Z'", "'X'"}[env.
				Intn(r, 6)]
		}, logic},
		{"total", func(r *env.SplitMix64) string {
			return strconv.Itoa(env.Intn(r, 50))
		}, func(vs []string) string {
			sum := 0
			for _, v := range vs {
				var x int
				_, _ = fmt.Sscan(v, &x)
				sum += x
			}
			return strconv.Itoa(sum)
		}},
		{"count", func(r *env.SplitMix64) string {
			return strconv.Itoa(env.Intn(r, 50))
		}, func(vs []string) string {
			return strconv.Itoa(len(vs))
		}},
	}
	for seed := range uint64(200) {
		r := env.SplitMix64{State: seed}
		pick := func(n int) int { return env.Intn(&r, n) }
		k := kinds[pick(len(kinds))]
		var units strings.Builder
		var all []*portTree
		var body func(p *portTree, name string, depth int) string
		body = func(p *portTree, name string, depth int) string {
			var out strings.Builder
			all = append(all, p)
			if p.mode != "in" {
				for i := range pick(3) {
					d := lateValue{1 + pick(3), k.value(&r)}
					p.drivers = append(p.drivers, d)
					fmt.Fprintf(&out, "  d%d : %s <= %s after %d ns;\n", i,
						name, d.value, d.at)
				}
			}
			if depth == 0 {
				return out.String()
			}
			modes := map[string][]string{"in": {"in"},
				"out": {"in", "out", "buffer"}, "buffer": {"in", "out",
					"buffer"}, "inout": {"in", "out", "buffer", "inout",
					"inout"}}[p.mode]
			for i := range pick(3) {
				c := &portTree{path: fmt.Sprintf("%s.u%d", p.path, i),
					mode: modes[pick(len(modes))], def: k.value(&r),
					outside: p}
				p.inside = append(p.inside, c)
				unit := strings.ReplaceAll(c.path, ".", "_")
				inner := body(c, "p", depth-1)
				fmt.Fprintf(&units, `library ieee;
use ieee.std_logic_1164.all, work.pack.all;
entity %s is port (p : %s %s := %s); end;
architecture a of %[1]s is begin
%[5]send;
`, unit, c.mode, k.typ, c.def, inner)
				fmt.Fprintf(&out, "  u%d : entity work.%s port map (%s);\n",
					i, unit, name)
			}
			return out.String()
		}
		top := &portTree{path: "t", mode: "inout", def: k.value(&r)}
		inner := body(top, "s", 3)
		design := `package pack is
  type ints is array (natural range <>) of integer;
  function add (v : ints) return integer;
  function len (v : ints) return integer;
  subtype total is add integer;
  subtype count is len integer;
end;
package body pack is
  function add (v : ints) return integer is
    variable s : integer := 0;
  begin for i in v'range loop s := s + v(i); end loop; return s; end;
  function len (v : ints) return integer is
  begin return v'length; end;
end;
` + units.String() + `library ieee;
use ieee.std_logic_1164.all, work.pack.all;
entity t is end;
architecture a of t is
  signal s : ` + k.typ + " := " + top.def + `;
begin
` + inner + "end;\n"
		res := simulate(t, design, "t", runOpts{})
		tr, err := trace.Decode(res.text)
		if err != nil {
			t.Fatalf("seed %d: %v\n%s", seed, err, design)
		}
		got := map[string][]string{}
		for _, c := range tr.Changes {
			p := tr.Signals[c.Signal].Path
			v := strconv.FormatInt(c.Value.Int, 10)
			if k.typ == "std_logic" {
				v = fmt.Sprintf("'%c'", c.Value.Logic())
			}
			got[p] = append(got[p], fmt.Sprintf("%d ns: %s",
				c.Time/1_000_000, v))
		}
		for _, p := range all {
			var want []string
			last := ""
			for at := range 4 {
				if v := p.effective(at, k.resolve); v != last {
					want = append(want, fmt.Sprintf("%d ns: %s", at, v))
					last = v
				}
			}
			name := p.path + ".p"
			if p == top {
				name = "t.s"
			}
			if !slices.Equal(got[name], want) {
				t.Fatalf("seed %d: %s has %q, want %q\n%s", seed, name,
					got[name], want, design)
			}
		}
	}
}
