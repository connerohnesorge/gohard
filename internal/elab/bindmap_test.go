package elab

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// TestBindingProperty: a component with a random port map in its binding
// indication does what an entity does that has the ports of the
// component and a statement with that port map, and the trace has no
// signal for the ports of the component.
func TestBindingProperty(t *testing.T) {
	const ins, outs = 3, 2
	for seed := range uint64(80) {
		r := env.SplitMix64{State: seed}
		pick := func(n int) int { return env.Intn(&r, n) }
		var maps []string
		for i := range ins {
			f := fmt.Sprintf("x%d", i)
			switch pick(6) {
			case 0:
				maps = append(maps, f+" => open")
			case 1: // left out
			case 2:
				maps = append(maps, fmt.Sprintf("%s => %d", f, pick(9)))
			case 3:
				maps = append(maps, fmt.Sprintf("%s => twice(a%d)", f,
					pick(ins)))
			case 4:
				maps = append(maps, fmt.Sprintf("%s => a%d + 1", f,
					pick(ins)))
			default:
				maps = append(maps, fmt.Sprintf("%s => a%d", f,
					pick(ins)))
			}
		}
		for i := range outs { // each port of the component has one source
			f := fmt.Sprintf("y%d", (i+int(seed))%outs)
			switch pick(4) {
			case 0:
				maps = append(maps, fmt.Sprintf("twice(%s) => b%d", f, i))
			default:
				maps = append(maps, fmt.Sprintf("%s => b%d", f, i))
			}
		}
		for i := len(maps) - 1; i > 0; i-- {
			j := pick(i + 1)
			maps[i], maps[j] = maps[j], maps[i]
		}
		pm := strings.Join(maps, ", ")
		const ports = `port (a0, a1, a2 : in integer := 5;
    b0, b1 : out integer)`
		head := `package p is
  function twice (x : integer) return integer;
end;
package body p is
  function twice (x : integer) return integer is
  begin return 2 * (x mod 1000); end;
end;
entity e is port (x0, x1, x2 : in integer := 7;
  y0, y1 : out integer); end;
architecture a of e is begin
  y0 <= (x0 mod 1000) * 100 + x1 mod 1000;
  y1 <= x2 mod 1000 after 1 ns;
end;
use work.p.all;
entity w is ` + ports + `; end;
architecture a of w is begin
  i : entity work.e port map (` + pm + `);
end;
use work.p.all;
entity t is end;
architecture a of t is
  signal s0, s1, s2, r0, r1 : integer := 0;
`
		tail := `
  process begin
`
		for range 6 {
			tail += fmt.Sprintf("    wait for %d ns; s%d <= %d;\n",
				1+pick(2), pick(ins), pick(50))
		}
		for i := range outs {
			tail += fmt.Sprintf("    wait for 2 ns; report "+
				"integer'image(r%d);\n", i)
		}
		tail += "    wait;\n  end process;\nend;\n"
		run := func(design string) (string, string) {
			res := simulate(t, design, "t", runOpts{})
			tr, err := trace.Decode(res.text)
			if err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
			var vals strings.Builder
			for _, c := range tr.Changes {
				path := strings.Replace(tr.Signals[c.Signal].Path,
					"t.u.i.", "t.u.", 1)
				if strings.Contains(path, "<") {
					t.Fatalf("seed %d: hidden signal %s", seed, path)
				}
				if !strings.HasPrefix(path, "t.u.a") &&
					!strings.HasPrefix(path, "t.u.b") {
					fmt.Fprintln(&vals, path, c.Time, c.Delta, c.Value)
				}
			}
			var msgs []string
			for _, d := range res.diags {
				if strings.Contains(d.Message, "glitch on t.u.") {
					continue // also of the ports of w
				}
				msgs = append(msgs, string(d.Code)+" "+d.Message)
			}
			slices.Sort(msgs)
			return strings.Join(msgs, "\n"), vals.String()
		}
		conn := " port map (s0, s1, s2, r0, r1);"
		m1, t1 := run(head + "begin\n  u : entity work.w" + conn + tail)
		m2, t2 := run(head + "  component c is " + ports + `; end component;
  for u : c use entity work.e(a) port map (` + pm + ");\nbegin\n  u : c" +
			conn + tail)
		if m1 != m2 || t1 != t2 {
			t.Fatalf("seed %d: port map (%s):\n%s\n%s\nnot\n%s\n%s", seed,
				pm, m2, t2, m1, t1)
		}
	}
}
